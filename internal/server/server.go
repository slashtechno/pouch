// Package server is the pouch server: the HTTP API, sign-in, the proxy in
// front of apps, the SSH tunnel, and the lifecycle of boxes.
package server

import (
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
	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
	"github.com/slashtechno/pouch/internal/vm"
)

type Server struct {
	cfg   Config
	url   *url.URL // cfg.URL, parsed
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
	// streams counts the copies, backups and restores in progress.
	streams sync.WaitGroup
	// stopping is set when the server is shutting down.
	stopping     atomic.Bool
	appTransport *http.Transport
	// firstInvite is the notice a new server prints until someone signs in.
	firstInvite string

	// testDial replaces the connection into a box, in tests only.
	testDial func(ctx context.Context, boxName string, port int) (net.Conn, error)

	// localToken is the one token accepted in local mode. See local.go.
	localToken string

	// Wrong passwords, counted per user name (see checkPassword).
	wrongPasswords   map[string]int
	lockedUntil      map[string]time.Time
	wrongPasswordsMu sync.Mutex

	// The box image is built in the background on first start.
	imageArchive []byte // the image folder, packed
	imageTag     string
	imageMu      sync.Mutex
	imageReady   bool
	imageErr     error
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
	db, err := store.Open(filepath.Join(cfg.DataDir, "pouch.db"))
	if err != nil {
		return nil, fmt.Errorf("opening the database: %w", err)
	}

	var machines vm.VM
	switch cfg.VM {
	case "msb":
		machines, err = vm.NewMsb(filepath.Join(cfg.DataDir, "vm"))
	case "fake":
		machines = vm.NewFake()
	default:
		err = fmt.Errorf("POUCH_VM must be msb or fake, got %q", cfg.VM)
	}
	if err != nil {
		return nil, err
	}

	sshKey, err := loadOrCreateSSHKey(filepath.Join(cfg.DataDir, "server_ssh_key"))
	if err != nil {
		return nil, fmt.Errorf("preparing the server's SSH key: %w", err)
	}

	imageArchive, err := image.Archive()
	if err != nil {
		return nil, fmt.Errorf("packing the box image files: %w", err)
	}
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, err
	}

	s := &Server{
		cfg:         cfg,
		url:         u,
		store:       db,
		vm:          machines,
		sshKey:      sshKey,
		sshClients:  map[int64]*ssh.Client{},
		tunnels:     map[io.Closer]int64{},
		crossOrigin: http.NewCrossOriginProtection(),

		wrongPasswords: map[string]int{},
		lockedUntil:    map[string]time.Time{},

		imageArchive: imageArchive,
		imageTag:     image.Tag(imageArchive),
	}
	// The admin named in the settings exists from the start.
	if _, err := firstAdmin(db, cfg.Admin); err != nil {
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

	go s.prepareBoxes(ctx)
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
// server's own, which is inside it when POUCH_APP_DOMAIN is a parent of
// the server's hostname.
func (s *Server) appLabel(host string) (label string, ok bool) {
	label, ok = strings.CutSuffix(host, "."+s.cfg.AppDomain)
	return label, ok && label != "" && host != s.url.Hostname()
}

// finishRequests stops taking new requests and gives those in progress,
// such as a box being copied, some time to end.
func (s *Server) finishRequests(httpServer *http.Server, upTo time.Duration) {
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

// prepareBoxes starts every box that should be running, then builds the
// box image if it is missing or anything in the image folder has changed. Boxes do not
// restart on their own after the server's machine or container restarts,
// so this is what brings them back. They come first because existing
// boxes do not need the image.
func (s *Server) prepareBoxes(ctx context.Context) {
	s.startWantedBoxes(ctx)

	err := s.buildImage(ctx)
	s.imageMu.Lock()
	s.imageReady = err == nil
	s.imageErr = err
	s.imageMu.Unlock()
	if err != nil {
		log.Printf("could not build the box image: %v", err)
		log.Printf("existing boxes still work; fix the problem and restart the server to retry")
		return
	}
	// Said again because the build's output has pushed the first one far
	// up the log.
	s.printFirstInvite()
}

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
		if err := s.startBox(ctx, b); err != nil {
			log.Printf("could not start box %s: %v", b.Name, err)
			continue
		}
		log.Printf("started box %s", b.Name)
	}
}

func (s *Server) buildImage(ctx context.Context) error {
	// One build at a time, even when two commands ask at once.
	unlock := s.lock(builderLock)
	defer unlock()

	ready, err := s.vm.HasImage(ctx, s.imageTag)
	if err != nil {
		return err
	}
	if ready {
		return nil
	}
	log.Printf("building the box image; this takes a few minutes")
	started := time.Now()
	if err := s.vm.BuildImage(ctx, s.imageTag, s.imageArchive, prefixWriter{"  image | "}); err != nil {
		return err
	}
	log.Printf("box image ready after %s", time.Since(started).Round(time.Second))
	return nil
}

// status reports the server's version and whether it can make boxes yet.
func (s *Server) status(ctx context.Context) api.Status {
	if s.cfg.Local {
		// Nothing builds in the background in local mode. The image is
		// built when the first box asks for it (see newBox).
		if ready, _ := s.vm.HasImage(ctx, s.imageTag); ready {
			return api.Status{Version: Version, Image: api.ImageReady}
		}
		return api.Status{Version: Version, Image: api.ImageMissing}
	}
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	status := api.Status{Version: Version, Image: api.ImageBuilding}
	if s.imageReady {
		status.Image = api.ImageReady
	}
	if s.imageErr != nil {
		status.Image = api.ImageFailed
		status.ImageError = s.imageErr.Error()
	}
	return status
}

// prefixWriter writes each line it is given to the log with a prefix, so
// the setup script's output is easy to tell apart.
type prefixWriter struct{ prefix string }

func (p prefixWriter) Write(data []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			fmt.Fprintln(log.Writer(), p.prefix+line)
		}
	}
	return len(data), nil
}

// builderLock is the name buildImage locks. No box can have it, because
// box names have no dots.
const builderLock = "image.build"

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

// lock makes work on one named thing take turns: a box, one owner's new
// boxes (lockOwner) or the image build. Call the returned function when
// done. To lock a box, use lockBox, which also reads it again.
//
// The lock is a file rather than something in memory because, in local
// mode, each pouch command is a separate program: an editor opening three
// SSH connections at once must not start a stopped box three times.
func (s *Server) lock(name string) (unlock func()) {
	dir := filepath.Join(s.cfg.DataDir, "locks")
	os.MkdirAll(dir, 0o700)
	file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		log.Printf("could not take the lock %s: %v", name, err)
		return func() {}
	}
	// Flock waits until no other program, or other part of this one, holds
	// the lock. Closing the file gives it up.
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		log.Printf("could not take the lock %s: %v", name, err)
	}
	return func() { file.Close() }
}
