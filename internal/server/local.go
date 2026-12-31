package server

// Local mode: boxes on your own computer, with no server left running.
//
// Every pouch command still talks to the HTTP API. In local mode the
// command simply runs the server inside itself, on a private address, for
// as long as the command takes. That keeps one way of doing things: the
// code that makes a box is the same whether the server is on a Raspberry
// Pi or inside "pouch new".
//
// What the CLI does not offer in local mode is everything that needs a
// server to stay up: web addresses for apps, and other people. So there
// are no accounts either. The command that started the server holds the
// only token.

import (
	"cmp"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/slashtechno/pouch/internal/paths"
	"github.com/slashtechno/pouch/internal/store"
)

// LocalDataDir is the folder that holds the boxes on this computer. It is
// never the folder a server uses, so running both on one computer does not
// mix them.
func LocalDataDir() string {
	return filepath.Join(paths.Data(), "boxes")
}

// LocalVM returns what boxes on this computer are, as a value for POUCH_VM, and
// whether there are any. Boxes that are here decide; chosen is for when there are
// none. Unlike StartLocal, it needs no Docker.
func LocalVM(chosen string) (kind string, hasBoxes bool) {
	// No database, or one that cannot be read, counts as no boxes. The next
	// command that needs the database says what is wrong with it.
	kind, _ = store.MadeWith(filepath.Join(LocalDataDir(), "pouch.db"))
	return cmp.Or(kind, chosen, "podman"), kind != ""
}

// StartLocal starts a server inside the current program and returns its
// address and the token that works on it.
//
// Call stop before the program exits. It waits for work in progress, so
// that pressing Ctrl-C half-way through making a box still lets the
// server tidy the half-made box away.
func StartLocal() (address, token string, stop func(), err error) {
	// Port 0 asks for any free port. Only this computer can connect.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", nil, err
	}
	// A server's settings (POUCH_URL and the rest) do not apply here. Only
	// the ones about what a box is and how big are read.
	cfg := Config{
		Local:     true,
		URL:       "http://" + listener.Addr().String(),
		AppDomain: "localhost",
		DataDir:   LocalDataDir(),
		VM:        os.Getenv("POUCH_VM"), // only counts while there are no boxes
		Admin:     "admin",
	}
	if err := boxSettingsFromEnv(&cfg); err != nil {
		listener.Close()
		return "", "", nil, err
	}
	s, err := New(cfg)
	if err != nil {
		listener.Close()
		return "", "", nil, err
	}
	// Other programs on this computer can reach the address, so requests
	// still need a token. It is made up fresh each time and never saved.
	s.localToken = "pouch_local_" + randomHex()

	httpServer := &http.Server{Handler: s}
	go httpServer.Serve(listener)
	stop = func() {
		// Long enough to start a box again that was stopped for a backup or
		// a copy. A second Ctrl-C quits at once.
		s.finishRequests(httpServer, 5*time.Minute)
		s.store.Close()
	}
	return cfg.URL, s.localToken, stop, nil
}
