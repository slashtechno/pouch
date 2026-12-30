// Package api holds the request and response shapes of the pouch HTTP API.
// The server and the CLI both import it, so the two cannot drift apart.
// The server checks what arrives by hand (see checkName and checkApp in
// internal/server).
package api

import (
	"regexp"
	"time"
)

// Visibility says who may open an exposed app.
const (
	Private = "private" // the box's owner, and admins
	Public  = "public"  // everyone
)

// Roles a user can have.
const (
	Admin  = "admin"
	Member = "member"
)

type Box struct {
	Name   string `json:"name"`
	Owner  string `json:"owner"`
	Status string `json:"status"` // one of the Box words below
	// SSHHostKey lets the CLI trust the box's SSH server without asking.
	SSHHostKey string `json:"ssh_host_key"`
	Apps       []App  `json:"apps"`
}

type App struct {
	Hostname   string `json:"hostname"`
	Box        string `json:"box"`
	Port       int    `json:"port"`
	Visibility string `json:"visibility"`
	URL        string `json:"url"`
}

type User struct {
	Name    string    `json:"name"`
	Role    string    `json:"role"`
	Created time.Time `json:"created"`
}

// ---- signing in ----

// "pouch login" works in two steps. It starts a login and shows the person
// a short code. They approve that code in a browser, where they are signed
// in. Meanwhile the command keeps asking to finish.

type LoginStartRequest struct {
	Label string `json:"label"`
}

type LoginStart struct {
	Code    string    `json:"code"`   // shown to the person, who approves it in a browser
	Secret  string    `json:"secret"` // kept by the command and sent back to finish
	URL     string    `json:"url"`    // the page where the person approves the code
	Expires time.Time `json:"expires"`
}

type LoginFinishRequest struct {
	Secret string `json:"secret"`
}

type LoginFinish struct {
	Approved bool   `json:"approved"` // false while the person has not approved yet; ask again
	Token    string `json:"token,omitempty"`
}

// InviteLink lets its holder choose a password, the first time or after
// forgetting one. On a server that signs people in through an OpenID Connect provider
// there are no invites, and URL is empty.
type InviteLink struct {
	User string `json:"user"`
	URL  string `json:"url"` // works once, for 24 hours
}

// ---- requests ----

type NewBoxRequest struct {
	Name string `json:"name"`
}

type ExposeRequest struct {
	Box        string `json:"box"`
	Port       int    `json:"port"`
	Visibility string `json:"visibility"`
}

type NewUserRequest struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

type SSHKeyRequest struct {
	Key string `json:"key"`
}

// ---- about the server ----

// Status can be read without signing in. The CLI uses it to tell whether a
// server is there and whether it can make boxes yet.
type Status struct {
	Version    string `json:"version"`
	Image      string `json:"image"` // one of the Image words below
	ImageError string `json:"image_error,omitempty"`
}

// What Box.Status can say. Why a box is not running (stopped on purpose,
// crashed, the computer restarted) changes nothing for its owner, since
// connecting to it starts it, so there is one word for all of them.
const (
	BoxRunning = "running"
	BoxStopped = "stopped"
	BoxMissing = "missing" // its disk is gone; all that can be done is pouch rm
)

// What can be done to a box: POST /api/boxes/<name>/<action>.
const (
	Start   = "start"
	Stop    = "stop"
	Restart = "restart"
)

// What Status.Image can say about the image new boxes start from.
const (
	ImageReady    = "ready"
	ImageBuilding = "building" // a server does this when it first starts; a few minutes
	ImageFailed   = "failed"   // the reason is in ImageError
	ImageMissing  = "missing"  // without a server: the first box will build it
)

// Info describes the server to a signed-in client.
type Info struct {
	User User `json:"user"`
	// A box's app is served at <prefix><box>.<domain>. The prefix is
	// usually empty.
	AppPrefix string `json:"app_prefix"`
	AppDomain string `json:"app_domain"`
}

// NameRule describes, in words, the names ValidName accepts.
const NameRule = "2 to 32 lowercase letters, digits and dashes, starting with a letter"

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}[a-z0-9]$`)

// ValidName is the rule for box names and usernames. A name ends up in
// hostnames, file names and commands, so nothing else may get through.
func ValidName(name string) bool {
	return namePattern.MatchString(name)
}
