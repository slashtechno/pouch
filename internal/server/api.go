package server

// The JSON API under /api, which the pouch command talks to.
//
// Each operation is a function named handle<Something> that takes the
// request and the signed-in user. They live in api_boxes.go, api_apps.go
// and api_users.go; the long-lived ones (SSH, backup, restore) are in
// streams.go, and the ones about signing in are in this file. The list of
// routes below is the whole API.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
)

// Version is reported by the API and by "pouch --version".
const Version = "0.1.0"

func (s *Server) registerAPI() {
	// Anyone may call these three: they are how signing in starts.
	s.mux.HandleFunc("GET /api/status", s.handleStatus)
	s.mux.HandleFunc("POST /api/login/start", s.handleLoginStart)
	s.mux.HandleFunc("POST /api/login/finish", s.handleLoginFinish)

	s.mux.HandleFunc("POST /api/logout", s.signedIn(s.handleLogout))
	s.mux.HandleFunc("GET /api/me", s.signedIn(s.handleMe))
	s.mux.HandleFunc("POST /api/ssh-keys", s.signedIn(s.handleAddSSHKey))

	s.mux.HandleFunc("GET /api/boxes", s.signedIn(s.handleListBoxes))
	s.mux.HandleFunc("POST /api/boxes", s.signedIn(s.handleNewBox))
	s.mux.HandleFunc("GET /api/image", s.signedIn(s.handleImage))
	s.mux.HandleFunc("POST /api/image", s.signedIn(s.handlePrepareImage))
	s.mux.HandleFunc("GET /api/boxes/{name}", s.signedIn(s.handleGetBox))
	s.mux.HandleFunc("DELETE /api/boxes/{name}", s.signedIn(s.handleDeleteBox))
	s.mux.HandleFunc("POST /api/boxes/{name}/start", s.signedIn(s.handleStartBox))
	s.mux.HandleFunc("POST /api/boxes/{name}/stop", s.signedIn(s.handleStopBox))
	s.mux.HandleFunc("POST /api/boxes/{name}/restart", s.signedIn(s.handleRestartBox))
	s.mux.HandleFunc("GET /api/boxes/{name}/copy", s.signedIn(s.handleCopyBox))
	s.mux.HandleFunc("GET /api/boxes/{name}/ssh", s.signedIn(s.handleSSH))
	s.mux.HandleFunc("GET /api/boxes/{name}/backup", s.signedIn(s.handleBackup))
	s.mux.HandleFunc("GET /api/boxes/{name}/restore", s.signedIn(s.handleRestore))

	s.mux.HandleFunc("GET /api/apps", s.signedIn(s.handleListApps))
	s.mux.HandleFunc("PUT /api/apps/{hostname}", s.signedIn(s.handleExpose))
	s.mux.HandleFunc("DELETE /api/apps/{hostname}", s.signedIn(s.handleUnexpose))

	s.mux.HandleFunc("GET /api/users", s.signedIn(s.handleListUsers))
	s.mux.HandleFunc("POST /api/users", s.signedIn(s.handleNewUser))
	s.mux.HandleFunc("POST /api/users/{name}/reset", s.signedIn(s.handleResetUser))
	s.mux.HandleFunc("DELETE /api/users/{name}", s.signedIn(s.handleDeleteUser))
}

// signedIn wraps an operation so that it only runs for a request carrying
// a valid token, and is told who the token belongs to.
func (s *Server) signedIn(operation func(http.ResponseWriter, *http.Request, store.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.userFromBearer(r)
		if !ok {
			writeError(w, refuse(http.StatusUnauthorized, "this computer's sign-in to %s no longer works; sign in again with: pouch login %s", s.cfg.URL, s.cfg.URL))
			return
		}
		operation(w, r, u)
	}
}

// ---- answering ----

// refusal is an error that knows which HTTP status to be answered with.
// Any other error is answered as 500, "something broke on the server".
type refusal struct {
	status  int
	message string
}

func (r refusal) Error() string { return r.message }

// refuse makes a refusal, for example refuse(404, "you have no box named %s", name).
func refuse(status int, format string, args ...any) error {
	return refusal{status: status, message: fmt.Sprintf(format, args...)}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

// writeError answers with {"error": "..."}. On a server you run yourself
// the real message is more use than a vague one, so 500s say what broke.
func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	var refused refusal
	if errors.As(err, &refused) {
		status = refused.status
	} else {
		log.Printf("error: %v", err)
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// readJSON decodes a request body, of at most 1 MB, into value.
func readJSON(w http.ResponseWriter, r *http.Request, value any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(value); err != nil {
		return refuse(http.StatusBadRequest, "the request was not understood: %v", err)
	}
	return nil
}

// ---- checks shared by several operations ----

func checkName(kind, name string) error {
	if !api.ValidName(name) {
		return refuse(http.StatusUnprocessableEntity, "%s are %s", kind, api.NameRule)
	}
	return nil
}

func adminOnly(u store.User) error {
	if u.Role != api.Admin {
		return refuse(http.StatusForbidden, "only admins can do that")
	}
	return nil
}

// scope is the user id to list things for: 0, meaning everyone, for
// admins.
func scope(u store.User) int64 {
	if u.Role == api.Admin {
		return 0
	}
	return u.ID
}

// mayUse says whether a user may use something of this owner's: a box or
// an app. Admins may use everyone's, since whoever runs the server can
// reach every box anyway.
func mayUse(u store.User, ownerID int64) bool {
	return u.ID == ownerID || u.Role == api.Admin
}

// boxFor finds a box the user may use. Someone else's box looks the same
// as a missing one.
func (s *Server) boxFor(u store.User, name string) (store.Box, error) {
	b, err := s.store.BoxByName(name)
	if err != nil || !mayUse(u, b.OwnerID) {
		return store.Box{}, refuse(http.StatusNotFound, "you have no box named %s", name)
	}
	return b, nil
}

// ---- from database rows to API shapes ----

func (s *Server) toAPIBox(b store.Box, running map[string]bool, apps []store.App) api.Box {
	out := api.Box{
		Name:       b.Name,
		Owner:      b.Owner,
		Status:     api.BoxStopped,
		SSHHostKey: b.HostKey,
		Apps:       []api.App{},
	}
	if isRunning, exists := running[b.Name]; !exists {
		out.Status = api.BoxMissing
	} else if isRunning {
		out.Status = api.BoxRunning
	}
	for _, row := range apps {
		if row.BoxID == b.ID {
			out.Apps = append(out.Apps, s.toAPIApp(row))
		}
	}
	return out
}

func (s *Server) toAPIApp(a store.App) api.App {
	return api.App{Hostname: a.Hostname, Box: a.Box, Port: a.Port, Visibility: a.Visibility, URL: s.appURL(a.Hostname)}
}

func toAPIUser(u store.User) api.User {
	return api.User{Name: u.Name, Role: u.Role, Created: u.Created}
}

// ---- signing in, and the person calling ----

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.status())
}

func (s *Server) handleLoginStart(w http.ResponseWriter, r *http.Request) {
	var in api.LoginStartRequest
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, err)
		return
	}
	start, err := s.startCLILogin(in.Label)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, start)
}

func (s *Server) handleLoginFinish(w http.ResponseWriter, r *http.Request) {
	var in api.LoginFinishRequest
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, err)
		return
	}
	finish, err := s.finishCLILogin(in.Secret)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, finish)
}

// handleLogout revokes the token the request was made with.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, u store.User) {
	secret := bearerToken(r)
	if _, err := s.store.DeleteCredential(kindToken, hashSecret(secret)); err != nil {
		writeError(w, err)
		return
	}
	s.signedOut(r.Context(), u)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, api.Info{User: toAPIUser(u), AppDomain: s.cfg.AppDomain})
}

// handleAddSSHKey lets one more SSH key into the user's boxes.
func (s *Server) handleAddSSHKey(w http.ResponseWriter, r *http.Request, u store.User) {
	var in api.SSHKeyRequest
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, err)
		return
	}
	parsed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(in.Key))
	if err != nil {
		writeError(w, refuse(http.StatusUnprocessableEntity, "that is not an SSH public key"))
		return
	}
	// Storing the re-encoded key drops any options or comment.
	key := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(parsed)))
	// The key belongs to the sign-in it arrived with, so that signing this
	// computer out removes it. Boxes on your own computer have no sign-ins.
	var tokenID int64
	if !s.cfg.Local {
		tokenID, err = s.store.TokenID(hashSecret(bearerToken(r)))
		if err != nil {
			writeError(w, err)
			return
		}
	}
	added, err := s.store.AddSSHKey(u.ID, tokenID, key)
	if err != nil {
		writeError(w, err)
		return
	}
	if added {
		// Finish even if the command that sent the key is stopped now:
		// the key is stored, and would not be sent to boxes again.
		s.syncUserKeys(context.WithoutCancel(r.Context()), u)
	}
	w.WriteHeader(http.StatusNoContent)
}
