package cli

// Which boxes a command works on, and where the CLI keeps its files.
//
// Boxes are in one of several places: on this computer, with no server at
// all (see internal/server/local.go), or on a pouch server this computer
// has signed in to. "pouch use" chooses the place for commands from then
// on, and --on chooses it for one command.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/slashtechno/pouch/internal/client"
	"github.com/slashtechno/pouch/internal/paths"
	"github.com/slashtechno/pouch/internal/server"
	"github.com/slashtechno/pouch/internal/vm"
)

// "pouch status" prints these paths.
func configPath() string    { return filepath.Join(paths.Config(), "config.json") }
func sshConfigPath() string { return filepath.Join(paths.Config(), "ssh_config") }
func sshKeyPath() string    { return filepath.Join(paths.Data(), "id_ed25519") }
func localLogPath() string  { return filepath.Join(paths.State(), "pouch.log") }

// config is the content of config.json.
type config struct {
	// Use is the address of the server commands work on, or empty for the
	// boxes on this computer.
	Use     string   `json:"use"`
	Servers []signIn `json:"servers"`
}

// signIn is this computer's sign-in to one server, made by "pouch login".
type signIn struct {
	Server string `json:"server"`
	User   string `json:"user"`
	// Token is what proves to the server who this computer is signed in
	// as. It is as good as a password, so the file is readable only by you.
	Token string `json:"token"`
}

// readConfig returns an empty config when there is no file yet.
func readConfig() (config, error) {
	var cfg config
	data, err := os.ReadFile(configPath())
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	// Refusing a damaged file matters: carrying on with an empty config
	// would write it back and lose every sign-in.
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("the file %s is damaged (%v); fix it, or delete it and sign in again", configPath(), err)
	}
	return cfg, nil
}

func saveConfig(cfg config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(configPath(), append(data, '\n'))
}

// signInFor finds the sign-in for a server, written the way a person
// types it: pouch.example.dev or a full address.
func (cfg config) signInFor(typed string) (signIn, error) {
	address, err := serverURL(strings.ToLower(typed))
	if err != nil {
		return signIn{}, err
	}
	for _, s := range cfg.Servers {
		if s.Server == address {
			return s, nil
		}
	}
	return signIn{}, fmt.Errorf("this computer is not signed in to %s; sign in with: pouch login %s", hostOf(address), hostOf(address))
}

// without returns the sign-ins other than the one for address.
func (cfg config) without(address string) []signIn {
	var rest []signIn
	for _, s := range cfg.Servers {
		if s.Server != address {
			rest = append(rest, s)
		}
	}
	return rest
}

func (s signIn) client() *client.Client {
	return &client.Client{Server: s.Server, Token: s.Token}
}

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

// writeFile writes a file only you can read, making its folder if needed.
// The content goes to a temporary file that is then renamed into place, so
// another pouch command reading at the same moment sees the old file or
// the new one, never half of one. (CreateTemp makes files readable only
// by you.)
func writeFile(path string, content []byte) error {
	// Most calls rewrite a file that is already right, such as the SSH
	// settings on every "pouch ssh".
	if existing, err := os.ReadFile(path); err == nil && string(existing) == string(content) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".writing-*")
	if err != nil {
		return err
	}
	_, err = temporary.Write(content)
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temporary.Name(), path)
	}
	if err != nil {
		os.Remove(temporary.Name())
	}
	return err
}

// whereBoxesAre finishes the sentence "your boxes are …". It is called
// after connect has succeeded, so place cannot fail here.
func whereBoxesAre() string {
	s, onServer, _ := place()
	if !onServer {
		return "on this computer"
	}
	return "on " + hostOf(s.Server)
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

// localStop ends the server that connectLocal started, if it started one.
var localStop func()

// stopLocal is called when a command is over, or hands over to ssh.
func stopLocal() {
	if localStop != nil {
		localStop()
		localStop = nil
	}
}

// connectLocal runs the server's code inside this command, for the boxes
// on this computer.
func connectLocal() (*client.Client, error) {
	// What a server would print goes to a file instead of the terminal.
	if err := os.MkdirAll(paths.State(), 0o700); err != nil {
		return nil, err
	}
	logFile, err := os.OpenFile(localLogPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	log.SetOutput(logFile)

	address, token, stop, err := server.StartLocal()
	if errors.Is(err, vm.ErrNotInstalled) {
		return nil, fmt.Errorf("%w\n\nOr, to use boxes on a pouch server instead of this computer: pouch login <address>", err)
	}
	if err != nil {
		return nil, err
	}
	localStop = stop
	return &client.Client{Server: address, Token: token}, nil
}
