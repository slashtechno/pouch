// Package server is the pouch server: the HTTP API, sign-in, the proxy in
// front of apps, the SSH tunnel, and the lifecycle of boxes.
package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/slashtechno/pouch/image"
	"github.com/slashtechno/pouch/internal/store"
	"github.com/slashtechno/pouch/internal/vm"
)

type Server struct {
	cfg   Config
	url   *url.URL          // cfg.URL, parsed
	urls  map[string]string // every address of this server, by hostname
	store *store.Store
	vm    vm.VM
	mux   *http.ServeMux // pouch's own pages and API
	// Refuses form posts that another website tricks a signed-in browser
	// into sending.
	crossOrigin *http.CrossOriginProtection

	sshKey      ssh.Signer // the server's key, accepted by every box
	sshClients  map[int64]*ssh.Client
	sshClientMu sync.Mutex
	// keysMu makes rewrites of a box's allowed keys take turns, so an
	// older list can never land on top of a newer one.
	keysMu sync.Mutex
	// tunnels are the SSH connections people have open into boxes, each
	// with the id of the user it belongs to (see streams.go).
	tunnels   map[io.Closer]int64
	tunnelsMu sync.Mutex
	// appsMu makes changes to which app is at which address take turns.
	appsMu sync.Mutex
	// streams counts the new boxes, copies, backups and restores in progress.
	streams sync.WaitGroup
	// stopping is set when the server is shutting down.
	stopping     atomic.Bool
	appTransport *http.Transport

	// testDial replaces the connection into a box, in tests only.
	testDial func(ctx context.Context, boxName string, port int) (net.Conn, error)

	// localToken is the one token accepted in local mode. See local.go.
	localToken string

	// Wrong passwords, counted per user name (see checkPassword).
	wrongPasswords   map[string]int
	lockedUntil      map[string]time.Time
	wrongPasswordsMu sync.Mutex

	// The box image. See image.go.
	imageArchive []byte // the image folder, packed
	imageTag     string
	// A build outlives the request that started it, so it has its own
	// context, which ends when the server stops.
	buildCtx    context.Context
	cancelBuild context.CancelFunc
}

// New opens the database and gets everything ready to serve.
func New(cfg Config) (*Server, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	// The folder holds password hashes and keys. Make sure a folder that
	// already existed is private too.
	if err := os.Chmod(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	s := &Server{
		cfg:         cfg,
		sshClients:  map[int64]*ssh.Client{},
		tunnels:     map[io.Closer]int64{},
		crossOrigin: http.NewCrossOriginProtection(),

		wrongPasswords: map[string]int{},
		lockedUntil:    map[string]time.Time{},
	}
	// Without a server, several commands may start at the same moment. Only
	// one at a time may create the database and the rest.
	unlock, err := s.lock(context.Background(), "start.up")
	if err != nil {
		return nil, err
	}
	defer unlock()

	if s.url, err = url.Parse(cfg.URL); err != nil {
		return nil, err
	}
	s.urls = map[string]string{s.url.Hostname(): cfg.URL}
	for _, address := range cfg.OtherURLs {
		other, err := url.Parse(address)
		if err != nil {
			return nil, err
		}
		s.urls[other.Hostname()] = address
	}
	if s.store, err = store.Open(filepath.Join(cfg.DataDir, "pouch.db")); err != nil {
		return nil, fmt.Errorf("opening the database: %w", err)
	}
	// Boxes of the other kind would look as if their disks were gone, and
	// deleting them would leave those disks behind.
	other, err := s.store.OtherMadeWith(cfg.VM)
	if err != nil {
		return nil, err
	}
	if cfg.Local {
		s.cfg.VM = cmp.Or(other, cfg.VM, "podman") // as LocalVM says
	} else if other != "" {
		return nil, fmt.Errorf("some boxes here were made with POUCH_VM=%s and cannot run with POUCH_VM=%s; change it back (\"Virtual machines\" in docs/running-a-server.md says how), delete them with pouch rm, and then switch", other, cfg.VM)
	}
	switch s.cfg.VM {
	case "msb":
		s.vm, err = vm.NewMsb(filepath.Join(cfg.DataDir, "vm"))
	case "podman":
		if cfg.Local {
			s.vm, err = vm.NewPodmanInDocker(context.Background())
		} else {
			s.vm, err = vm.NewPodman()
		}
	case "fake":
		s.vm = vm.NewFake()
	default:
		err = fmt.Errorf("POUCH_VM must be msb, podman or fake, got %q", s.cfg.VM)
	}
	if err != nil {
		return nil, err
	}
	if s.sshKey, err = loadOrCreateSSHKey(filepath.Join(cfg.DataDir, "server_ssh_key")); err != nil {
		return nil, fmt.Errorf("preparing the server's SSH key: %w", err)
	}
	if s.imageArchive, err = image.Archive(); err != nil {
		return nil, fmt.Errorf("packing the box image files: %w", err)
	}
	s.imageTag = image.Tag(s.imageArchive)
	s.buildCtx, s.cancelBuild = context.WithCancel(context.Background())
	// The admin named in the settings exists from the start.
	if _, err := firstAdmin(s.store, cfg.Admin); err != nil {
		return nil, err
	}
	s.appTransport = s.newAppTransport()
	s.mux = http.NewServeMux()
	s.registerAPI()
	s.registerPages()
	return s, nil
}

// Run serves until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("could not listen on %q (POUCH_ADDR, which should look like 0.0.0.0:7680): %w", s.cfg.Addr, err)
	}
	log.Printf("pouch is listening on %s, reachable at %s", s.cfg.Addr, s.cfg.URL)
	// Backups that were on their way in or out when the server last stopped.
	os.RemoveAll(s.transfersDir())
	if err := s.printFirstInvite(); err != nil {
		return err
	}

	go s.startWantedBoxes(ctx)
	go s.tidyEvery(ctx, time.Hour)

	httpServer := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	// When told to stop, give requests in progress, such as a box being
	// made, half a minute to finish before going on.
	requestsDone := make(chan struct{})
	go func() {
		<-ctx.Done()
		s.finishRequests(httpServer, 30*time.Second)
		close(requestsDone)
	}()
	if err := httpServer.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("the server stopped unexpectedly: %w", err)
	}
	// Serve returns the moment Shutdown begins. Wait here until Shutdown
	// has finished letting requests end.
	<-requestsDone
	// From here on nothing may start a box (see startBox): a backup that
	// is still finishing must not bring its box back up behind our back.
	s.stopping.Store(true)
	// Boxes are stopped with the server, so their disks are closed
	// cleanly. In a container they would be killed with it otherwise.
	// The next start brings back the ones that were running.
	s.stopAllBoxes()
	log.Printf("pouch has stopped")
	return s.store.Close()
}

func (s *Server) stopAllBoxes() {
	running, err := s.vm.Running(context.Background())
	if err != nil {
		log.Printf("could not ask for box status: %v", err)
		return
	}
	for name, isRunning := range running {
		if !isRunning {
			continue
		}
		// Each box gets its own time, so one slow box does not use up
		// the others'.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := s.vm.Stop(ctx, name)
		cancel()
		if err != nil {
			log.Printf("could not stop box %s: %v", name, err)
			continue
		}
		log.Printf("stopped box %s", name)
	}
}

// ServeHTTP is the first thing every request meets. A hostname that
// belongs to an exposed app goes to that app's box. Everything else is
// pouch itself.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := hostOnly(r.Host)
	// The server's own addresses always come first.
	if s.urls[host] != "" {
		s.crossOrigin.Handler(s.mux).ServeHTTP(w, r)
		return
	}
	if a, err := s.store.AppByHostname(host); err == nil {
		s.serveApp(w, r, a)
		return
	}
	if _, ok := s.appLabel(host); ok {
		// An app's address with no app behind it, not pouch's own pages.
		s.renderMessage(w, http.StatusNotFound, "There is no app at this address", "It may have been removed, or the address may be mistyped.")
		return
	}
	s.crossOrigin.Handler(s.mux).ServeHTTP(w, r)
}

// appHostname is the address of a name under the app domain: with the
// usual settings, "shop" gives shop.pouch.example.dev.
func (s *Server) appHostname(name string) string {
	return name + "." + s.cfg.AppDomain
}

// appLabel is the opposite of appHostname: the name that gives this
// hostname. ok is false for a hostname outside the app domain, and for the
// server's own, which are inside it when POUCH_APP_DOMAIN is a parent of
// them.
func (s *Server) appLabel(host string) (label string, ok bool) {
	label, ok = strings.CutSuffix(host, "."+s.cfg.AppDomain)
	return label, ok && label != "" && s.urls[host] == ""
}

// urlFor is the server's address that this request came to, so that a
// visitor stays on the one they can reach. For any other hostname it is the
// main address: the Host header is whatever the visitor says it is.
func (s *Server) urlFor(r *http.Request) string {
	return cmp.Or(s.urls[hostOnly(r.Host)], s.cfg.URL)
}

// finishRequests stops taking new requests and gives those in progress,
// such as a box being copied, some time to end.
func (s *Server) finishRequests(httpServer *http.Server, upTo time.Duration) {
	// An image build would not end for anything less.
	s.cancelBuild()
	ctx, cancel := context.WithTimeout(context.Background(), upTo)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		httpServer.Close() // time is up: end what is still open
	}
	// Shutdown does not wait for WebSockets, so wait for those that are
	// doing work. SSH connections are not: they end with their boxes.
	streamsDone := make(chan struct{})
	go func() {
		s.streams.Wait()
		close(streamsDone)
	}()
	select {
	case <-streamsDone:
	case <-ctx.Done():
	}
}

// hostOnly drops the port from a Host header and lowercases the rest.
func hostOnly(hostport string) string {
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		hostport = host
	}
	return strings.ToLower(hostport)
}

// appURL is the address of an app, using the same scheme and port as the
// server's own URL because they sit behind the same front door.
func (s *Server) appURL(hostname string) string {
	if port := s.url.Port(); port != "" {
		hostname = net.JoinHostPort(hostname, port)
	}
	return s.url.Scheme + "://" + hostname
}

// startWantedBoxes starts every box that should be running. Boxes do not
// restart on their own after the server's machine or container restarts,
// so this is what brings them back.
func (s *Server) startWantedBoxes(ctx context.Context) {
	boxes, err := s.store.ListBoxes(0) // 0: everyone's
	if err != nil {
		log.Printf("could not list boxes: %v", err)
		return
	}
	running, err := s.vm.Running(ctx)
	if err != nil {
		log.Printf("could not ask for box status: %v", err)
		return
	}
	for _, b := range boxes {
		if !b.WantRunning || running[b.Name] {
			continue
		}
		if _, exists := running[b.Name]; !exists {
			log.Printf("box %s is in the database but has no disk; delete it with: pouch rm %s", b.Name, b.Name)
			continue
		}
		// wake looks again whether the box should run: starting the boxes
		// before it took a while.
		started, err := s.wake(ctx, b)
		if err != nil {
			log.Printf("did not start box %s: %v", b.Name, err)
		} else if started {
			log.Printf("started box %s", b.Name)
		}
	}
}

// tidyEvery removes expired codes and sessions now and then.
func (s *Server) tidyEvery(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := s.store.DeleteExpired(); err != nil {
			log.Printf("could not remove expired codes and sessions: %v", err)
		}
		s.forgetWrongPasswords()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// lock makes work on one named thing take turns: a box, the image build,
// or start-up. It waits until ctx ends. Call the returned function when
// done. To lock a box, use lockBox, which also reads it again.
//
// The lock is a file rather than something in memory because, in local
// mode, each pouch command is a separate program: an editor opening three
// SSH connections at once must not start a stopped box three times.
func (s *Server) lock(ctx context.Context, name string) (unlock func(), err error) {
	dir := filepath.Join(s.cfg.DataDir, "locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		// Flock fails with EWOULDBLOCK while another program, or another
		// part of this one, holds the lock. It could also wait by itself,
		// but nothing could interrupt it then.
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { file.Close() }, nil // closing gives the lock up
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			file.Close()
			return nil, fmt.Errorf("could not take the lock %s: %w", name, err)
		}
		select {
		case <-ctx.Done():
			file.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
