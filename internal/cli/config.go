package cli

// config.json, where the CLI remembers sign-ins and choices, and "pouch
// config", which asks for those choices. Choosing where a command's boxes
// are ("pouch use", --on) is in place.go.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/huh/v2"
	"github.com/slashtechno/pouch/internal/client"
	"github.com/slashtechno/pouch/internal/paths"
	"github.com/slashtechno/pouch/internal/server"
	"github.com/spf13/cobra"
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

	// What "pouch config" chose about copying settings into boxes (see
	// copysettings.go). Both are empty until someone chooses otherwise,
	// which means: copy everything, into every new box.
	SkipSettings           []string `json:"skip_settings,omitempty"`
	SkipSettingsInNewBoxes bool     `json:"skip_settings_in_new_boxes,omitempty"`

	// How big boxes on this computer are, and what kind: values for the names
	// in boxSettings, and for POUCH_VM.
	BoxSettings map[string]string `json:"box_settings,omitempty"`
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

// boxSettings are what "pouch config" asks about boxes on this computer.
// They are the settings a server has, under the same names. There they are
// environment variables, and one that is set wins here too.
var boxSettings = []struct{ name, question, usual string }{
	{"POUCH_BOX_CPUS", "CPUs for each box", "2"},
	{"POUCH_BOX_MEMORY_GB", "Most memory a box may use, in GB", "2"},
	{"POUCH_BOX_DISK_GB", "Most disk a new box may use, in GB", "20"},
}

// useBoxSettings puts what was chosen where the server's code looks for it.
func (cfg config) useBoxSettings() {
	for name, value := range cfg.BoxSettings {
		if os.Getenv(name) == "" {
			os.Setenv(name, value)
		}
	}
}

// configCommand is "pouch config". The answers are kept in config.json.
func configCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "config",
		Short: "Choose what is copied into boxes, and how big boxes are",
		Long: "Asks which settings pouch copy-settings copies (your git name and email,\n" +
			"and those of each coding agent), and whether pouch new copies them into\n" +
			"every new box. Then it asks what boxes on this computer should be, and\n" +
			"how big they may get.",
		Args:    argCount(0, 0),
		GroupID: "boxes",
		RunE: func(cmd *cobra.Command, args []string) error {
			names := settingNames()
			if !interactive() {
				return fmt.Errorf("this asks questions, so it needs a terminal. The answers are kept in %s: "+
					"skip_settings, a list of any of %q; skip_settings_in_new_boxes, true or false; "+
					"and box_settings, such as {\"POUCH_BOX_CPUS\": \"4\"}", configPath(), names)
			}
			cfg, err := readConfig()
			if err != nil {
				return err
			}
			var options []huh.Option[string]
			for _, name := range names {
				options = append(options, huh.NewOption(name, name).Selected(!slices.Contains(cfg.SkipSettings, name)))
			}
			var chosen []string
			intoNew := !cfg.SkipSettingsInNewBoxes

			kind := cmp.Or(cfg.BoxSettings["POUCH_VM"], "podman")
			aboutBoxes := []huh.Field{huh.NewSelect[string]().Title("What should boxes be?").
				Description("Boxes you already have keep their kind. Delete them before you change this.").
				Options(
					huh.NewOption("Containers, which take less memory and need Docker", "podman"),
					huh.NewOption("Virtual machines, which are kept apart better", "msb"),
				).Value(&kind)}
			sizes := make([]string, len(boxSettings))
			for i, setting := range boxSettings {
				sizes[i] = cfg.BoxSettings[setting.name]
				aboutBoxes = append(aboutBoxes, huh.NewInput().Title(setting.question).
					Placeholder(setting.usual).Value(&sizes[i]).
					Validate(func(value string) error {
						// Check this answer alone, whatever the others are.
						for _, s := range boxSettings {
							os.Unsetenv(s.name)
						}
						os.Setenv(setting.name, value)
						return server.CheckBoxSettings()
					}))
			}

			err = huh.NewForm(
				huh.NewGroup(
					huh.NewMultiSelect[string]().Title("What should be copied into boxes?").
						Description("Space ticks and unticks, Enter goes on.").
						Options(options...).Value(&chosen).
						Height(len(options)+2), // the title and description count too
					huh.NewConfirm().Title("Copy it into every new box?").
						Description("Either way, pouch copy-settings <box> copies it when you ask.").
						Affirmative("Yes").Negative("No").Value(&intoNew),
				),
				huh.NewGroup(aboutBoxes...).Title("Boxes on this computer").
					Description("A server has its own settings. Leave a size empty for the usual one."),
			).Run()
			if err != nil {
				return err
			}
			// Read again: pouch login or pouch use in another terminal
			// may have changed the file while the questions were open.
			if cfg, err = readConfig(); err != nil {
				return err
			}
			cfg.SkipSettingsInNewBoxes = !intoNew
			cfg.SkipSettings = slices.DeleteFunc(names, func(name string) bool {
				return slices.Contains(chosen, name)
			})
			cfg.BoxSettings = map[string]string{}
			for i, setting := range boxSettings {
				if sizes[i] != "" {
					cfg.BoxSettings[setting.name] = sizes[i]
				}
			}
			// Containers are what boxes are anyway, unless there are virtual
			// machines already. Not saving it keeps those working.
			if kind != "podman" {
				cfg.BoxSettings["POUCH_VM"] = kind
			}
			if err := saveConfig(cfg); err != nil {
				return err
			}
			done("Saved your choices. CPUs and memory apply when a box next starts")
			return nil
		},
	}
}
