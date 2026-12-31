package cli

// Which boxes a command works on.
//
// Boxes are in one of several places: on this computer, with no server at
// all (see internal/server/local.go), or on a pouch server this computer
// has signed in to. "pouch use" chooses the place for commands from then
// on, and --on chooses it for one command.

import (
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"

	"github.com/slashtechno/pouch/internal/client"
	"github.com/slashtechno/pouch/internal/paths"
	"github.com/slashtechno/pouch/internal/server"
	"github.com/slashtechno/pouch/internal/vm"
)

// localPlace is how "this computer" is written for "pouch use" and --on.
const localPlace = "local"

// on is the --on flag: the place for one command, whatever "pouch use"
// says.
var on string

// place works out where this command's boxes are: --on, then POUCH_ON in
// the environment, then what "pouch use" chose. onServer is false when
// they are on this computer.
func place() (s signIn, onServer bool, err error) {
	cfg, err := readConfig()
	if err != nil {
		return signIn{}, false, err
	}
	typed := on
	fromEnv := false
	if typed == "" {
		typed = os.Getenv("POUCH_ON")
		fromEnv = typed != ""
	}
	if typed == "" {
		typed = cfg.Use
	}
	if typed == "" || strings.ToLower(typed) == localPlace {
		return signIn{}, false, nil
	}
	s, err = cfg.signInFor(typed)
	if err != nil {
		if fromEnv {
			// Say where the name came from: nobody typed it on this command.
			err = fmt.Errorf("POUCH_ON is set to %s in this shell, but %w", typed, err)
		}
		return signIn{}, false, err
	}
	return s, true, nil
}

// inUse is the server connect chose, or empty when the boxes are on this
// computer.
var inUse signIn

// whereBoxesAre finishes the sentence "your boxes are …".
func whereBoxesAre() string {
	if inUse.Server == "" {
		return "on this computer"
	}
	return "on " + hostOf(inUse.Server)
}

// hostOf shortens https://pouch.example.dev to pouch.example.dev.
func hostOf(address string) string {
	if parsed, err := url.Parse(address); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	return address
}

// connect returns a client for the place in use: a server, or the boxes
// on this computer.
func connect() (*client.Client, error) {
	s, onServer, err := place()
	if err != nil {
		return nil, err
	}
	if onServer {
		inUse = s
		return s.client(), nil
	}
	return connectLocal()
}

// connectServer is connect for commands that only make sense with a
// server: web addresses and other people.
func connectServer() (*client.Client, error) {
	s, onServer, err := place()
	if err != nil {
		return nil, err
	}
	if !onServer {
		return nil, errors.New("this needs a pouch server, and your boxes are on this computer. " +
			"Sign in to a server with: pouch login <address>")
	}
	return s.client(), nil
}

// The server that connectLocal started, if it started one: how to reach
// it and how to end it.
var (
	localClient *client.Client
	localStop   func()
)

// stopLocal is called when a command is over, or hands over to ssh.
func stopLocal() {
	if localStop != nil {
		localStop()
		localClient, localStop = nil, nil
	}
}

// connectLocal runs the server's code inside this command, for the boxes
// on this computer.
func connectLocal() (*client.Client, error) {
	// A command that connects twice gets the same server both times.
	if localClient != nil {
		return localClient, nil
	}
	// What a server would print goes to a file instead of the terminal.
	if err := os.MkdirAll(paths.State(), 0o700); err != nil {
		return nil, err
	}
	logFile, err := os.OpenFile(localLogPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	log.SetOutput(logFile)

	cfg, err := readConfig()
	if err != nil {
		return nil, err
	}
	cfg.useBoxSettings()
	if err := server.CheckBoxSettings(); err != nil {
		return nil, fmt.Errorf("%w; change it with pouch config, or in your shell if it is set there", err)
	}
	address, token, stop, err := server.StartLocal()
	if errors.Is(err, vm.ErrNoDocker) || errors.Is(err, vm.ErrNotInstalled) || errors.Is(err, vm.ErrNoKVM) {
		return nil, fmt.Errorf("%w\n\nOr, to use boxes on a pouch server instead of this computer: pouch login <address>", err)
	}
	if err != nil {
		return nil, err
	}
	localClient, localStop = &client.Client{Server: address, Token: token}, stop
	return localClient, nil
}
