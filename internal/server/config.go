package server

// The server's settings, which are read from environment variables.
// SettingsHelp, below, describes them and repeats the defaults, so change
// both together. The sizes of boxes are also in internal/cli/config.go.

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/paths"
	"github.com/slashtechno/pouch/internal/vm"
)

// Config is read from environment variables, so the same settings work in
// a terminal, a systemd unit and a container.
type Config struct {
	Addr    string // POUCH_ADDR: where to listen
	DataDir string // POUCH_DATA: database, keys and box disks
	URL     string // POUCH_URL: the address people use to reach this server
	// OtherURLs are the addresses after the first in POUCH_URL.
	OtherURLs []string
	// POUCH_APP_DOMAIN: the box "shop" is served at shop.<this>. Unset, it
	// is the hostname in URL.
	AppDomain string
	VM        string // POUCH_VM: "msb", "podman" or "fake"

	Admin string // POUCH_ADMIN: the admin's username

	// Sign-in through an OpenID Connect provider instead of passwords.
	// All three are set, or none (see oidc.go).
	OIDCIssuer       string // POUCH_OIDC_ISSUER, for example https://id.example.dev
	OIDCClientID     string // POUCH_OIDC_CLIENT_ID
	OIDCClientSecret string // POUCH_OIDC_CLIENT_SECRET

	BoxImage    string // POUCH_BOX_IMAGE: what new boxes start as; see image.go
	BoxCPUs     int    // POUCH_BOX_CPUS
	BoxMemoryGB int    // POUCH_BOX_MEMORY_GB
	BoxDiskGB   int    // POUCH_BOX_DISK_GB: only the part in use takes up space
	MaxBoxes    int    // POUCH_MAX_BOXES: per member; admins are not limited

	// Local is set by StartLocal, never by a setting. See local.go.
	Local bool
}

// SettingsHelp is what "pouch server run --help" says about the settings
// read below. Keep the two in step.
const SettingsHelp = "Settings are environment variables. An empty one counts as not set.\n\n" +
	"  POUCH_URL                 address people use to reach the server\n" +
	"                            (default http://localhost:7680). Separate several\n" +
	"                            with commas, the main one first\n" +
	"  POUCH_ADDR                address to listen on (default 127.0.0.1:7680);\n" +
	"                            needs POUCH_URL set as well\n" +
	"  POUCH_DATA                folder for the database and box disks\n" +
	"                            (default ~/.local/share/pouch/server)\n" +
	"  POUCH_APP_DOMAIN          apps are served at <box>.<this>\n" +
	"                            (default the first host in POUCH_URL)\n" +
	"  POUCH_ADMIN               username of the admin (default admin)\n" +
	"  POUCH_MAX_BOXES           boxes per member (default 5)\n" +
	"  POUCH_BOX_CPUS            CPUs per box (default 2)\n" +
	"  POUCH_BOX_MEMORY_GB       most memory a box may use (default 2)\n" +
	"  POUCH_BOX_DISK_GB         most disk a box may use (default 20)\n" +
	"  POUCH_BOX_IMAGE           image that new boxes start as, instead of pouch's\n" +
	"  POUCH_OIDC_ISSUER         with POUCH_OIDC_CLIENT_ID and POUCH_OIDC_CLIENT_SECRET:\n" +
	"                            sign people in through an OpenID Connect provider\n" +
	"                            instead of passwords. POUCH_ADMIN is then your\n" +
	"                            username there\n" +
	"  POUCH_VM                  podman for containers (compose.yaml sets this), msb\n" +
	"                            for virtual machines (the default otherwise), or\n" +
	"                            fake to try the server without real boxes"

// ConfigFromEnv fills in a Config, using defaults that suit running pouch
// on your own computer. A setting that is empty counts as not set.
func ConfigFromEnv() (Config, error) {
	// The default POUCH_URL has the default port in it, so it is wrong as
	// soon as the server listens anywhere else.
	if os.Getenv("POUCH_ADDR") != "" && os.Getenv("POUCH_URL") == "" {
		return Config{}, errors.New("POUCH_ADDR is set, so set POUCH_URL as well: the address people use to reach this server, such as https://pouch.example.dev")
	}
	c := Config{
		Addr:    env("POUCH_ADDR", "127.0.0.1:7680"),
		DataDir: env("POUCH_DATA", filepath.Join(paths.Data(), "server")),
		VM:      env("POUCH_VM", "msb"),

		Admin: env("POUCH_ADMIN", "admin"),
		// Passed on exactly as written: providers compare it letter for
		// letter, and some end theirs with a slash.
		OIDCIssuer:       os.Getenv("POUCH_OIDC_ISSUER"),
		OIDCClientID:     os.Getenv("POUCH_OIDC_CLIENT_ID"),
		OIDCClientSecret: os.Getenv("POUCH_OIDC_CLIENT_SECRET"),
	}
	for i, address := range strings.Split(env("POUCH_URL", "http://localhost:7680"), ",") {
		// Hostnames are compared in lowercase everywhere.
		address = strings.ToLower(strings.TrimRight(strings.TrimSpace(address), "/"))
		u, err := url.Parse(address)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.Path != "" {
			return Config{}, fmt.Errorf("POUCH_URL must look like https://pouch.example.dev, with nothing after the hostname, got %q", address)
		}
		if i == 0 {
			c.URL, c.AppDomain = address, u.Hostname()
			continue
		}
		// Cookies are made for one or the other (see cookieName).
		if !strings.HasPrefix(c.URL, u.Scheme+"://") {
			return Config{}, errors.New("the addresses in POUCH_URL must all start with https://, or all with http://")
		}
		c.OtherURLs = append(c.OtherURLs, address)
	}
	if domain := os.Getenv("POUCH_APP_DOMAIN"); domain != "" {
		c.AppDomain = strings.ToLower(domain)
		// Checked as the hostname an app would get.
		if !hostnamePattern.MatchString("shop." + c.AppDomain) {
			return Config{}, fmt.Errorf("POUCH_APP_DOMAIN must be a domain alone, such as example.dev, without https:// or a *, got %q", domain)
		}
	}
	if !api.ValidName(c.Admin) {
		return Config{}, fmt.Errorf("POUCH_ADMIN is %q, but usernames are %s", c.Admin, api.NameRule)
	}
	if c.OIDCIssuer != "" || c.OIDCClientID != "" || c.OIDCClientSecret != "" {
		if c.OIDCIssuer == "" || c.OIDCClientID == "" || c.OIDCClientSecret == "" {
			return Config{}, errors.New("POUCH_OIDC_ISSUER, POUCH_OIDC_CLIENT_ID and POUCH_OIDC_CLIENT_SECRET go together; set all three or none")
		}
		if issuer, err := url.Parse(c.OIDCIssuer); err != nil || issuer.Host == "" {
			return Config{}, fmt.Errorf("POUCH_OIDC_ISSUER must look like https://id.example.dev, got %q", c.OIDCIssuer)
		}
		// With passwords, the first user gets an invite link. Here pouch
		// has to be told which of the provider's users that is.
		if os.Getenv("POUCH_ADMIN") == "" {
			return Config{}, errors.New("with POUCH_OIDC_ISSUER, set POUCH_ADMIN to your own username at the provider; that user becomes the admin")
		}
	}
	if err := boxSettingsFromEnv(&c); err != nil {
		return Config{}, err
	}
	var err error
	if c.MaxBoxes, err = envInt("POUCH_MAX_BOXES", 5); err != nil {
		return Config{}, err
	}
	return c, nil
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

// CheckBoxSettings says what is wrong with the settings about boxes, if
// anything is.
func CheckBoxSettings() error { return boxSettingsFromEnv(&Config{}) }

// boxSettingsFromEnv reads what boxes start as and how big they are. These
// settings apply to a server and to boxes on your own computer alike.
func boxSettingsFromEnv(c *Config) error {
	c.BoxImage = env("POUCH_BOX_IMAGE", DefaultBoxImage)
	var err error
	if c.BoxCPUs, err = envInt("POUCH_BOX_CPUS", 2); err != nil {
		return err
	}
	if c.BoxMemoryGB, err = envInt("POUCH_BOX_MEMORY_GB", 2); err != nil {
		return err
	}
	if c.BoxDiskGB, err = envInt("POUCH_BOX_DISK_GB", 20); err != nil {
		return err
	}
	if c.BoxDiskGB < vm.MinDiskGB {
		return fmt.Errorf("POUCH_BOX_DISK_GB must be at least %d", vm.MinDiskGB)
	}
	return nil
}

func envInt(name string, fallback int) (int, error) {
	value := os.Getenv(name)
	if value == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s must be a whole number above zero, got %q", name, value)
	}
	return n, nil
}
