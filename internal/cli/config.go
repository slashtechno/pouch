package cli

// config.json, where the CLI remembers sign-ins and choices, and the
// config command that asks for the choices. Choosing where a command's
// boxes are ("pouch use", --on) is in place.go.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"

	"github.com/slashtechno/pouch/internal/client"
	"github.com/slashtechno/pouch/internal/paths"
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

	// What "pouch config" chose about copying coding agents' settings
	// into boxes (see copysettings.go). Both are empty until someone
	// chooses otherwise, which means: copy everything, into every new box.
	SkipSettings           []string `json:"skip_settings,omitempty"`
	SkipSettingsInNewBoxes bool     `json:"skip_settings_in_new_boxes,omitempty"`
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

// configCommand is "pouch config": the choices about copying settings
// that are remembered, in config.json.
func configCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "config",
		Short: "Choose which coding agent settings go into boxes",
		Long: "Shows the settings and skills that coding agents keep on this computer\n" +
			"as a checklist of what to copy into boxes, and asks whether pouch new\n" +
			"copies them into new boxes. The answers are remembered.",
		Args:    argCount(0, 0),
		GroupID: "boxes",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !interactive() {
				return fmt.Errorf("this asks questions, so it needs a terminal; the answers are skip_settings and skip_settings_in_new_boxes in %s", configPath())
			}
			cfg, err := readConfig()
			if err != nil {
				return err
			}
			// Everything on this computer is offered, skipped or not.
			found, err := findSettings(nil)
			if err != nil {
				return err
			}
			offered := found.all()
			if found.gitName != "" || found.gitEmail != "" {
				offered = append(offered, gitIdentity)
			}
			var options []huh.Option[string]
			for _, name := range offered {
				label := "~/" + name
				if name == gitIdentity {
					label = "your git name and email, for boxes that have none"
				}
				options = append(options, huh.NewOption(label, name).Selected(!slices.Contains(cfg.SkipSettings, name)))
			}
			var chosen []string
			intoNew := !cfg.SkipSettingsInNewBoxes
			questions := []huh.Field{
				huh.NewConfirm().Title("Copy your coding agents' settings into every new box?").
					Description("Either way, pouch copy-settings <box> copies them when you ask.").
					Affirmative("Yes").Negative("No").Value(&intoNew),
			}
			if len(options) > 0 {
				questions = append(questions, huh.NewMultiSelect[string]().Title("Which ones?").
					Description("Space ticks and unticks, Enter saves.").
					Options(options...).Value(&chosen))
			}
			if err := huh.NewForm(huh.NewGroup(questions...)).Run(); err != nil {
				return err
			}
			// Read again: pouch login or pouch use in another terminal
			// may have changed the file while the questions were open.
			if cfg, err = readConfig(); err != nil {
				return err
			}
			cfg.SkipSettingsInNewBoxes = !intoNew
			// What was not offered, because it is not on this computer
			// right now, stays as it was.
			var skip []string
			for _, name := range cfg.SkipSettings {
				if !slices.Contains(offered, name) {
					skip = append(skip, name)
				}
			}
			for _, name := range offered {
				if !slices.Contains(chosen, name) {
					skip = append(skip, name)
				}
			}
			cfg.SkipSettings = skip
			if err := saveConfig(cfg); err != nil {
				return err
			}
			done("Saved your choices")
			return nil
		},
	}
}
