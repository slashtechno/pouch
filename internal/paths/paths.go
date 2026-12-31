// Package paths says where pouch keeps its files. It follows the XDG
// convention used by most command-line tools, on every operating system:
//
//	settings   ~/.config/pouch        (or $XDG_CONFIG_HOME/pouch)
//	data       ~/.local/share/pouch   (or $XDG_DATA_HOME/pouch)
//	logs       ~/.local/state/pouch   (or $XDG_STATE_HOME/pouch)
//
// "pouch status" prints every file in use.
package paths

import (
	"os"
	"path/filepath"
)

// Config is the folder for settings: which server this computer is signed
// in to, and the SSH settings that make "ssh shop.pouch" work.
func Config() string { return folder("XDG_CONFIG_HOME", ".config") }

// Data is the folder for things pouch creates and must not lose: this
// computer's SSH key, the list of boxes that run on this computer, and the
// disks of those that are virtual machines.
func Data() string { return folder("XDG_DATA_HOME", ".local/share") }

// State is the folder for things that are fine to delete, such as logs.
func State() string { return folder("XDG_STATE_HOME", ".local/state") }

// folder returns $<variable>/pouch if the variable is set, and otherwise
// the fallback folder inside the home directory.
func folder(variable, fallback string) string {
	if base := os.Getenv(variable); base != "" {
		return filepath.Join(base, "pouch")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "." // no home directory; use the current folder
	}
	return filepath.Join(home, fallback, "pouch")
}
