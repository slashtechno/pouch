package cli

// Copying your coding agents' settings and skills, and your git name and
// email, into a box: the copy-settings command, the copy "pouch new"
// makes, and the config command, which chooses what is copied.

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"
)

// agentSettings says which of one coding agent's files go into a box.
// Paths are relative to the home folder, here and in the box.
type agentSettings struct {
	name  string // what "pouch config" calls it
	paths []string
	// instructions is the file the agent reads at the start of every
	// session. A box keeps its own note for agents there, so the copy is
	// your text followed by that note.
	instructions string
}

// The lists name what to take, because sign-ins, conversations and
// history live in these same folders. Files that are mostly about one
// computer stay behind too: Codex's config.toml lists the projects and
// programs on this one, and Pi's models.json and mcp.json hold keys.
//
// A new agent with an instructions file also needs a line in
// image/dev-tools.sh.
var copiedSettings = []agentSettings{
	{
		name: "Claude Code",
		paths: []string{
			".claude/settings.json", ".claude/keybindings.json",
			".claude/skills", ".claude/agents", ".claude/commands",
			".claude/rules", ".claude/output-styles",
		},
		instructions: ".claude/CLAUDE.md",
	},
	{
		name:         "Codex",
		paths:        []string{".codex/prompts", ".codex/skills"},
		instructions: ".codex/AGENTS.md",
	},
	{
		name: "Pi",
		paths: []string{
			".pi/agent/settings.json", ".pi/agent/keybindings.json",
			".pi/agent/skills", ".pi/agent/prompts",
			".pi/agent/extensions", ".pi/agent/themes",
		},
		instructions: ".pi/agent/AGENTS.md",
	},
	{ // The skills folder that Codex, Pi, OpenCode, Amp and Gemini share.
		name:  "Shared skills",
		paths: []string{".agents/skills"},
	},
}

// gitIdentity is what "pouch config" calls your git name and email.
const gitIdentity = "Git name and email"

// boxNote is the note every box keeps for coding agents (see
// image/files/AGENTS.md).
const boxNote = "/etc/pouch/AGENTS.md"

func copySettingsCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "copy-settings <box>",
		Short: "Copy your git name and coding agent settings into a box",
		Long: "Copies your git name and email, and the settings, skills and instructions\n" +
			"that Claude Code, Codex and Pi keep on this computer. What the box had is\n" +
			"replaced, except a git name or email it already has. Sign-ins and\n" +
			"history are never copied.\n\n" +
			"pouch new does this for a new box, and pouch config chooses what is\n" +
			"copied.",
		Example: "  pouch copy-settings shop",
		Args:    argCount(1, 1),
		GroupID: "boxes",
		PreRunE: findBox,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := readConfig()
			if err != nil {
				return err
			}
			found, err := findSettings(cfg.SkipSettings)
			if err != nil {
				return err
			}
			if found.nothing() {
				if len(cfg.SkipSettings) > 0 {
					return errors.New("there is nothing to copy; choose what is copied with: pouch config")
				}
				return errors.New("found no git name or email, and no settings for Claude Code, Codex or Pi, on this computer")
			}
			if err := copySettings(cmd.Context(), args[0], found); err != nil {
				return err
			}
			for _, name := range found.all() {
				fmt.Println("  ~/" + name)
			}
			if found.gitName != "" || found.gitEmail != "" {
				fmt.Println("  your git name and email, if the box had none")
			}
			done("Copied these settings into %s", args[0])
			return nil
		},
	}
}

// configCommand is "pouch config". The answers are kept in config.json.
func configCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "config",
		Short: "Choose which of your settings are copied into boxes",
		Long: "Asks which settings pouch copy-settings copies (your git name and email,\n" +
			"and those of each coding agent), and whether pouch new copies them into\n" +
			"every new box.",
		Args:    argCount(0, 0),
		GroupID: "boxes",
		RunE: func(cmd *cobra.Command, args []string) error {
			names := settingNames()
			if !interactive() {
				return fmt.Errorf("this asks questions, so it needs a terminal. The answers are kept in %s: "+
					"skip_settings, a list of any of %q, and skip_settings_in_new_boxes, true or false", configPath(), names)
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
			err = huh.NewForm(huh.NewGroup(
				huh.NewMultiSelect[string]().Title("What should be copied into boxes?").
					Description("Space ticks and unticks, Enter goes on.").
					Options(options...).Value(&chosen).
					Height(len(options)+2), // the title and description count too
				huh.NewConfirm().Title("Copy it into every new box?").
					Description("Either way, pouch copy-settings <box> copies it when you ask.").
					Affirmative("Yes").Negative("No").Value(&intoNew),
			)).Run()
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
			if err := saveConfig(cfg); err != nil {
				return err
			}
			done("Saved your choices")
			return nil
		},
	}
}

// copySettingsIntoNew gives a box that was just made the settings found on
// this computer, if there are any and "pouch config" has not said no.
func copySettingsIntoNew(ctx context.Context, box string) error {
	cfg, err := readConfig()
	if err != nil || cfg.SkipSettingsInNewBoxes {
		return err
	}
	found, err := findSettings(cfg.SkipSettings)
	if err != nil || found.nothing() {
		return err
	}
	if err := copySettings(ctx, box, found); err != nil {
		return err
	}
	done("Copied your settings into %s", box)
	return nil
}

// foundSettings is what this computer has of the paths in copiedSettings,
// and who git says you are here. Either of the two may be empty.
type foundSettings struct {
	paths        []string
	instructions []string
	gitName      string
	gitEmail     string
}

func (found foundSettings) all() []string {
	return slices.Concat(found.paths, found.instructions)
}

func (found foundSettings) nothing() bool {
	return len(found.all()) == 0 && found.gitName == "" && found.gitEmail == ""
}

// settingNames is everything "pouch config" offers to copy or skip.
func settingNames() []string {
	names := []string{gitIdentity}
	for _, agent := range copiedSettings {
		names = append(names, agent.name)
	}
	return names
}

// findSettings looks in the home folder, leaving out what skip names (what
// was unticked in "pouch config"). Only what exists here is copied:
// a folder this computer does not have is left alone in the box.
func findSettings(skip []string) (foundSettings, error) {
	var found foundSettings
	// Passing over a name it does not know would copy something that
	// somebody asked to keep out.
	for _, name := range skip {
		if !slices.Contains(settingNames(), name) {
			return found, fmt.Errorf("skip_settings in %s has %q, which is not something pouch copies; choose again with: pouch config", configPath(), name)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return found, err
	}
	wanted := func(name string) bool {
		_, err := os.Stat(filepath.Join(home, name))
		return err == nil
	}
	for _, agent := range copiedSettings {
		if slices.Contains(skip, agent.name) {
			continue
		}
		for _, name := range agent.paths {
			if wanted(name) {
				found.paths = append(found.paths, name)
			}
		}
		if agent.instructions != "" && wanted(agent.instructions) {
			found.instructions = append(found.instructions, agent.instructions)
		}
	}
	if !slices.Contains(skip, gitIdentity) {
		found.gitName, found.gitEmail = gitSetting("user.name"), gitSetting("user.email")
	}
	return found, nil
}

// gitSetting reads one of your own git settings on this computer, or
// returns nothing if it is not set or there is no git.
func gitSetting(name string) string {
	// --includes: the setting may be in a file your .gitconfig includes.
	value, err := exec.Command("git", "config", "--global", "--includes", name).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(value))
}

// copySettings copies what was found into a box.
func copySettings(ctx context.Context, box string, found foundSettings) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	// The archive is finished before the box is touched, so a file that
	// cannot be read here leaves the box as it was.
	var archive bytes.Buffer
	packer := tar.NewWriter(&archive)
	for _, name := range found.all() {
		if err := pack(packer, home, name, 0); err != nil {
			return fmt.Errorf("could not read your settings: %w", err)
		}
	}
	// The script in the box looks for this last file, so that an upload
	// cut short is not mistaken for a small one.
	if err := packer.WriteHeader(&tar.Header{Name: lastFile, Mode: 0o600}); err != nil {
		return err
	}
	if err := packer.Close(); err != nil {
		return err
	}

	if err := readyForSSH(ctx, box); err != nil {
		return err
	}
	return working(ctx, "Copying settings into "+box+"…", func(ctx context.Context) error {
		unpack := sshProgram(ctx, box, nil, unpackScript(found))
		var problems bytes.Buffer
		unpack.Stdin, unpack.Stderr = &archive, &problems
		if err := unpack.Run(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err() // stopped with Ctrl-C
			}
			// What ssh and tar printed says more than "exit status 1".
			why := strings.TrimSpace(problems.String())
			if why == "" {
				why = err.Error()
			}
			return fmt.Errorf("could not copy your settings into %s: %s", box, why)
		}
		return nil
	})
}

const lastFile = ".pouch-settings-complete"

// pack adds a file, or a folder and everything in it, to the archive.
// depth is how far below a listed path this is.
func pack(packer *tar.Writer, home, name string, depth int) error {
	full := filepath.Join(home, filepath.FromSlash(name))
	link, err := os.Lstat(full)
	if err != nil {
		return err
	}
	isLink := link.Mode()&os.ModeSymlink != 0
	info, err := os.Stat(full) // what a link points to, if it is one
	if err != nil {
		if isLink {
			return nil // a link to nothing
		}
		return err
	}
	// A skills folder, or a skill in it, is often a link into a dotfiles
	// folder, so those are copied as what they point to. A link to a
	// folder further in stays a link, so that it cannot pull some
	// unrelated folder into the box.
	if isLink && info.IsDir() && depth > 1 {
		target, err := os.Readlink(full)
		if err != nil {
			return err
		}
		return packer.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: filepath.ToSlash(target), Mode: 0o777})
	}
	// 0o200 lets the owner write. Something read-only here would
	// otherwise be something the next copy cannot replace in the box.
	header := &tar.Header{Name: name, Mode: int64(info.Mode().Perm() | 0o200), ModTime: info.ModTime()}
	switch {
	case info.IsDir():
		header.Typeflag = tar.TypeDir
		header.Name += "/"
		if err := packer.WriteHeader(header); err != nil {
			return err
		}
		entries, err := os.ReadDir(full)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := pack(packer, home, path.Join(name, entry.Name()), depth+1); err != nil {
				return err
			}
		}
	case info.Mode().IsRegular():
		content, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		header.Size = int64(len(content))
		if err := packer.WriteHeader(header); err != nil {
			return err
		}
		if _, err := packer.Write(content); err != nil {
			return err
		}
	}
	return nil
}

// unpackScript is what runs in the box, with the archive as its input. It
// unpacks into a folder of its own, and swaps each path for the new one
// only once everything has arrived.
//
// The paths come from copiedSettings, so they are safe to put in a shell
// script as they are. The git name and email are a person's own words, so
// they go through shellQuote.
func unpackScript(found foundSettings) string {
	lines := []string{
		"set -e",
		"cd",
		"new=$(mktemp -d .pouch-settings.XXXXXX)",
		`trap 'rm -rf "$new"' EXIT`,
		`tar -xf - -C "$new"`,
		fmt.Sprintf(`[ -e "$new/%s" ] || { echo "the copy was cut off before it finished" >&2; exit 1; }`, lastFile),
	}
	for _, name := range found.instructions {
		lines = append(lines, fmt.Sprintf(`{ echo; cat %s; } >> "$new/%s"`, boxNote, name))
	}
	for _, name := range found.all() {
		lines = append(lines,
			"mkdir -p "+path.Dir(name),
			"rm -rf "+name,
			// -T: never move into a folder that is already there.
			fmt.Sprintf(`mv -T "$new/%s" %s`, name, name))
	}
	// A box that already has a name or email keeps it: someone may commit
	// under another name there. Signing settings are left out on purpose,
	// because signing in a box needs more than a setting (see the docs).
	for _, setting := range [][2]string{{"user.name", found.gitName}, {"user.email", found.gitEmail}} {
		name, value := setting[0], setting[1]
		if value != "" {
			lines = append(lines, fmt.Sprintf("git config --global --includes %s > /dev/null || git config --global %s %s", name, name, shellQuote(value)))
		}
	}
	return strings.Join(lines, "\n")
}

// shellQuote writes a value so that a shell reads it as one word, exactly
// as it is: in single quotes, with each single quote inside it closed,
// escaped and reopened.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
