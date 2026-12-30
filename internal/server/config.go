package server

// The server's settings, which are read from environment variables.
// "pouch server run --help" (internal/cli/server.go) describes them and
// repeats the defaults, so change both together.

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/paths"
	"github.com/slashtechno/pouch/internal/vm"
)

// Config is read from environment variables, so the same settings work in
// a terminal, a systemd unit and a container.
type Config struct {
	Addr      string // POUCH_ADDR: where to listen
	DataDir   string // POUCH_DATA: database, keys and box disks
	URL       string // POUCH_URL: the address people use to reach this server
	AppDomain string // POUCH_APP_DOMAIN: "shop" is exposed at shop.<this>
	AppPrefix string // POUCH_APP_PREFIX: with "pouch-", at pouch-shop.<app domain> instead
	VM        string // POUCH_VM: "msb" or "fake"

	Admin string // POUCH_ADMIN: the admin's username

	// Sign-in through an OpenID Connect provider instead of passwords.
	// All three are set, or none (see oidc.go).
	OIDCIssuer       string // POUCH_OIDC_ISSUER, for example https://id.example.dev
	OIDCClientID     string // POUCH_OIDC_CLIENT_ID
	OIDCClientSecret string // POUCH_OIDC_CLIENT_SECRET

	BoxCPUs     int // POUCH_BOX_CPUS
	BoxMemoryGB int // POUCH_BOX_MEMORY_GB: a ceiling; a box uses only what it needs
	BoxDiskGB   int // POUCH_BOX_DISK_GB: only the part in use takes up space
	MaxBoxes    int // POUCH_MAX_BOXES: per member; admins are not limited

	// Local is set by StartLocal, never by a setting. See local.go.
	Local bool
}

// ConfigFromEnv fills in a Config, using defaults that suit running pouch
// on your own computer.
func ConfigFromEnv() (Config, error) {
	c := Config{
		Addr:    env("POUCH_ADDR", "127.0.0.1:7680"),
		DataDir: env("POUCH_DATA", filepath.Join(paths.Data(), "server")),
		// Hostnames are compared in lowercase everywhere.
		URL: strings.ToLower(strings.TrimRight(env("POUCH_URL", "http://localhost:7680"), "/")),
		VM:  env("POUCH_VM", "msb"),

		Admin: env("POUCH_ADMIN", "admin"),
		// Passed on exactly as written: providers compare it letter for
		// letter, and some end theirs with a slash.
		OIDCIssuer:       os.Getenv("POUCH_OIDC_ISSUER"),
		OIDCClientID:     os.Getenv("POUCH_OIDC_CLIENT_ID"),
		OIDCClientSecret: os.Getenv("POUCH_OIDC_CLIENT_SECRET"),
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
	var err error
	if err = boxSettingsFromEnv(&c); err != nil {
		return Config{}, err
	}
	if c.MaxBoxes, err = envInt("POUCH_MAX_BOXES", 5); err != nil {
		return Config{}, err
	}
	u, err := url.Parse(c.URL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.Path != "" {
		return Config{}, fmt.Errorf("POUCH_URL must look like https://pouch.example.dev, with nothing after the hostname, got %q", c.URL)
	}
	c.AppDomain = strings.ToLower(env("POUCH_APP_DOMAIN", u.Hostname()))
	c.AppPrefix = strings.ToLower(os.Getenv("POUCH_APP_PREFIX"))
	// It goes in front of a box's name to make one hostname label, which
	// has 63 characters for both.
	if c.AppPrefix != "" && !appPrefixPattern.MatchString(c.AppPrefix) {
		return Config{}, fmt.Errorf("POUCH_APP_PREFIX must be up to 16 lowercase letters, digits and dashes, starting with a letter or digit, such as pouch-, got %q", c.AppPrefix)
	}
	return c, nil
}

var appPrefixPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,15}$`)

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

// boxSettingsFromEnv reads how big boxes are. These settings apply to a
// server and to boxes on your own computer alike.
func boxSettingsFromEnv(c *Config) error {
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
	if c.BoxDiskGB < vm.ImageDiskGB {
		return fmt.Errorf("POUCH_BOX_DISK_GB must be at least %d", vm.ImageDiskGB)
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
