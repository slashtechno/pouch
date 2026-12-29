package server

// Who is asking. There are three ways to prove it:
//
//   - a password, typed into the sign-in page
//   - a browser cookie, set after that
//   - a token, held by the pouch command on a signed-in computer
//
// Everything else in this file is a short-lived, one-time code that leads
// to one of those: an invite (choose a password), a hand-off code
// (carries a sign-in over to an app's hostname), and the code "pouch
// login" shows (gives a computer its token).

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
)

// The kinds of credential; see the credentials table in the migrations.
const (
	kindInvite  = "invite"
	kindToken   = "token"
	kindSession = "session"
	kindHandoff = "handoff"
	kindApp     = "app"
)

// Cookie names. See cookieName for the prefix they get.
const (
	// sessionCookie is set on the server's own hostname only.
	sessionCookie = "pouch_session"
	// appCookie is set separately on each app hostname. Code in a box is
	// untrusted, so no cookie is ever shared between hostnames, and this
	// one is removed from requests before they reach the box.
	appCookie = "pouch_app"
	// nextCookie remembers where a visitor was headed while they sign in.
	nextCookie = "pouch_next"
)

const (
	maxWaitingLogins = 100

	inviteLife   = 24 * time.Hour
	sessionLife  = 30 * 24 * time.Hour
	cliLoginLife = 10 * time.Minute
	oneTimeLife  = time.Minute // hand-off codes are used at once

	minPasswordLength = 8
	// bcrypt, which hashes passwords, reads no further than 72 bytes.
	maxPasswordLength = 72
)

// ---- secrets ----

// randomHex returns a secret nobody can guess, as text.
func randomHex() string {
	random := make([]byte, 24)
	rand.Read(random) // never fails; see the crypto/rand documentation
	return hex.EncodeToString(random)
}

// hashSecret is how codes, cookies and tokens are stored. They are long
// and random, so a plain SHA-256 is enough; passwords are not, and get
// bcrypt instead (see setPassword).
func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// issue creates a new secret for a user and stores its hash. The secret
// itself is returned once and never stored. A zero life means no expiry.
func issue(db *store.Store, userID int64, kind, label, hostname string, life time.Duration) (string, error) {
	secret := "pouch_" + kind + "_" + randomHex()
	var expires time.Time
	if life > 0 {
		expires = time.Now().Add(life)
	}
	err := db.AddCredential(userID, kind, hashSecret(secret), label, hostname, expires)
	return secret, err
}

// useOnce trades a one-time code for its user and deletes it.
func (s *Server) useOnce(kind, code, hostname string) (store.User, bool) {
	hash := hashSecret(code)
	u, err := s.store.UserForCredential(kind, hash, hostname)
	if err != nil {
		return store.User{}, false
	}
	deleted, err := s.store.DeleteCredential(kind, hash)
	if err != nil || !deleted {
		return store.User{}, false // someone else used it a moment ago
	}
	return u, true
}

// ---- tokens and cookies ----

// bearerToken returns the token from a request's "Authorization: Bearer
// <token>" header, or nothing.
func bearerToken(r *http.Request) string {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token
}

// userFromBearer finds who a request's token belongs to.
func (s *Server) userFromBearer(r *http.Request) (store.User, bool) {
	secret := bearerToken(r)
	if secret == "" {
		return store.User{}, false
	}
	if s.cfg.Local {
		// ConstantTimeCompare takes the same time whether the first or the
		// last character differs, so timing gives a guesser no hints.
		if subtle.ConstantTimeCompare([]byte(secret), []byte(s.localToken)) != 1 {
			return store.User{}, false
		}
		// Every box on this computer belongs to the one user there is.
		u, err := s.store.UserByName(s.cfg.Admin)
		return u, err == nil
	}
	u, err := s.store.UserForCredential(kindToken, hashSecret(secret), "")
	return u, err == nil
}

// cookieName adds the "__Host-" prefix when the server is on HTTPS.
// Browsers accept a cookie with that prefix only from the exact hostname
// it is for. Without it, an app at shop.example.dev could plant a cookie
// for pouch.example.dev and so sign a visitor in as somebody else.
func (s *Server) cookieName(name string) string {
	if s.url.Scheme == "https" {
		return "__Host-" + name
	}
	return name
}

// userFromCookie checks a session cookie (hostname "") or an app cookie.
func (s *Server) userFromCookie(r *http.Request, name, kind, hostname string) (store.User, bool) {
	cookie, err := r.Cookie(s.cookieName(name))
	if err != nil || cookie.Value == "" {
		return store.User{}, false
	}
	u, err := s.store.UserForCredential(kind, hashSecret(cookie.Value), hostname)
	return u, err == nil
}

// setCookie sets a cookie for the hostname of the current request only.
// With no Domain attribute, browsers do not send it to other hostnames.
func (s *Server) setCookie(w http.ResponseWriter, name, value string, life time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.cookieName(name),
		Value:    value,
		Path:     "/",
		MaxAge:   int(life.Seconds()),
		HttpOnly: true,
		Secure:   s.url.Scheme == "https",
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(name), Path: "/", MaxAge: -1, Secure: s.url.Scheme == "https"})
}

// startSession signs the browser behind this response in as the user.
func (s *Server) startSession(w http.ResponseWriter, u store.User) error {
	secret, err := issue(s.store, u.ID, kindSession, "", "", sessionLife)
	if err != nil {
		return err
	}
	s.setCookie(w, sessionCookie, secret, sessionLife)
	return nil
}

// ---- passwords ----

const (
	wrongPasswordLimit = 5
	lockTime           = time.Minute
)

// checkPassword returns the user if the name and password match.
// Otherwise problem is a sentence for the sign-in page.
//
// After a few wrong passwords in a row for one name, that name is refused
// for a minute, which makes guessing passwords through the sign-in page
// far too slow to work. The price is that someone can keep a person out of
// the web page by guessing on purpose. An admin ("pouch user reset"), or
// "pouch server invite" on the server itself, can give them a link to
// choose a new password.
func (s *Server) checkPassword(name, password string) (u store.User, problem string) {
	const noMatch = "That username and password do not match."
	if !api.ValidName(name) {
		return store.User{}, noMatch // no user can have this name
	}

	// Count this attempt as wrong before checking it, so that many
	// attempts sent at the same moment cannot all slip under the limit.
	s.wrongPasswordsMu.Lock()
	if time.Now().Before(s.lockedUntil[name]) {
		s.wrongPasswordsMu.Unlock()
		return store.User{}, "Too many wrong passwords. Wait a minute and try again."
	}
	s.wrongPasswords[name]++
	if s.wrongPasswords[name] >= wrongPasswordLimit {
		s.lockedUntil[name] = time.Now().Add(lockTime)
		log.Printf("too many wrong passwords for %q; refusing that name for a minute", name)
		delete(s.wrongPasswords, name)
	}
	s.wrongPasswordsMu.Unlock()

	u, err := s.store.UserByName(name)
	if err != nil || u.PasswordHash == "" {
		return store.User{}, noMatch
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil {
		return store.User{}, noMatch
	}

	s.wrongPasswordsMu.Lock()
	delete(s.wrongPasswords, name)
	delete(s.lockedUntil, name)
	s.wrongPasswordsMu.Unlock()
	return u, ""
}

// forgetWrongPasswords empties the counts now and then, so they cannot
// grow without end.
func (s *Server) forgetWrongPasswords() {
	s.wrongPasswordsMu.Lock()
	defer s.wrongPasswordsMu.Unlock()
	clear(s.wrongPasswords)
	for name, until := range s.lockedUntil {
		if time.Now().After(until) {
			delete(s.lockedUntil, name)
		}
	}
}

// passwordProblem returns a sentence for the page if the password will not
// do, and "" if it will.
func passwordProblem(password string) string {
	if len(password) < minPasswordLength || len(password) > maxPasswordLength {
		return fmt.Sprintf("Choose a password between %d and %d characters long.", minPasswordLength, maxPasswordLength)
	}
	return ""
}

func (s *Server) setPassword(u store.User, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return s.store.SetPassword(u.ID, string(hash))
}

// ---- invites ----

// newInvite makes a one-time link where the user chooses a password.
func newInvite(db *store.Store, serverURL string, u store.User) (api.InviteLink, error) {
	// A new invite replaces any earlier one, so an old link left in a chat
	// or a log stops working.
	if err := db.DeleteCredentialsOf(u.ID, kindInvite); err != nil {
		return api.InviteLink{}, err
	}
	code, err := issue(db, u.ID, kindInvite, "", "", inviteLife)
	if err != nil {
		return api.InviteLink{}, err
	}
	return api.InviteLink{User: u.Name, URL: serverURL + "/invite?code=" + code}, nil
}

// firstAdmin returns the user the server's settings name as its admin,
// creating them if they are not there yet.
func firstAdmin(db *store.Store, name string) (store.User, error) {
	u, err := db.UserByName(name)
	if err != nil {
		return db.CreateUser(name, api.Admin)
	}
	if u.Role != api.Admin {
		if err := db.SetUserRole(u.ID, api.Admin); err != nil {
			return store.User{}, err
		}
		u.Role = api.Admin
	}
	return u, nil
}

// printFirstInvite prints an invite for the first admin at every start
// until somebody has signed in, so a new server always says how to get in.
func (s *Server) printFirstInvite() error {
	admin, err := s.store.UserByName(s.cfg.Admin)
	if err != nil {
		return err
	}
	signedIn, err := s.store.HasSignedIn()
	if err != nil {
		return err
	}
	if signedIn || admin.PasswordHash != "" {
		return nil
	}
	// Said a second time once the image is built. It has to be the same
	// link: making a new invite cancels the one before.
	if s.firstInvite != "" {
		fmt.Fprint(os.Stderr, s.firstInvite)
		return nil
	}
	if s.usesOIDC() {
		fmt.Fprintf(os.Stderr, "\n  Nobody has signed in yet. Open %s and sign in as %q,\n  who is the admin.\n\n", s.cfg.URL, admin.Name)
		return nil
	}
	invite, err := newInvite(s.store, s.cfg.URL, admin)
	if err != nil {
		return err
	}
	s.firstInvite = fmt.Sprintf("\n  Nobody has signed in yet. Open this link to choose a password for the\n  first user, %q. It works once, for 24 hours:\n\n    %s\n\n", admin.Name, invite.URL)
	fmt.Fprint(os.Stderr, s.firstInvite)
	return nil
}

// ---- signing in a computer ("pouch login") ----

// codeLetters leaves out vowels, so a code never spells a word, and
// letters that look like digits.
const codeLetters = "BCDFGHJKLMNPQRSTVWXZ"

// newCLICode returns a code that is easy to compare by eye, like BCDF-GHJK.
func newCLICode() string {
	random := make([]byte, 8)
	rand.Read(random)
	letters := make([]byte, 8)
	for i, b := range random {
		letters[i] = codeLetters[int(b)%len(codeLetters)]
	}
	return string(letters[:4]) + "-" + string(letters[4:])
}

// tidyCLICode accepts a code however it was typed: bcdfghjk, BCDF GHJK.
func tidyCLICode(typed string) string {
	code := strings.ToUpper(typed)
	code = strings.ReplaceAll(code, " ", "")
	code = strings.ReplaceAll(code, "-", "")
	if len(code) != 8 {
		return ""
	}
	return code[:4] + "-" + code[4:]
}

func (s *Server) startCLILogin(label string) (api.LoginStart, error) {
	if label == "" {
		label = "a computer"
	}
	if len(label) > 60 {
		label = label[:60]
	}
	// Anyone can start a login, so there is a ceiling on how many wait.
	waiting, err := s.store.CountCLILogins()
	if err != nil {
		return api.LoginStart{}, err
	}
	if waiting >= maxWaitingLogins {
		return api.LoginStart{}, refuse(http.StatusTooManyRequests, "too many sign-ins are waiting to be approved; try again in a few minutes")
	}
	start := api.LoginStart{
		Code:    newCLICode(),
		Secret:  "pouch_login_" + randomHex(),
		Expires: time.Now().Add(cliLoginLife),
	}
	start.URL = s.cfg.URL + "/activate?code=" + start.Code
	err = s.store.AddCLILogin(hashSecret(start.Secret), start.Code, label, start.Expires)
	return start, err
}

// finishCLILogin hands the waiting command its token once the person has
// approved the code. Until then it answers "not approved yet".
func (s *Server) finishCLILogin(secret string) (api.LoginFinish, error) {
	login, err := s.store.CLILoginBySecret(hashSecret(secret))
	if err != nil {
		return api.LoginFinish{}, refuse(http.StatusUnauthorized, "that sign-in ran out of time; start again with: pouch login <address>")
	}
	if !login.Approved {
		return api.LoginFinish{}, nil
	}
	// Delete first: the secret has done its job and must not hand out a
	// second token.
	if err := s.store.DeleteCLILogin(login.Code); err != nil {
		return api.LoginFinish{}, err
	}
	token, err := issue(s.store, login.UserID, kindToken, login.Label, "", 0)
	if err != nil {
		return api.LoginFinish{}, err
	}
	return api.LoginFinish{Approved: true, Token: token}, nil
}

// RecoveryInvite makes an invite link by writing to the database directly,
// without the server or a sign-in. Being able to read the server's files
// is the proof of running it. It is the way back in when every admin has
// forgotten their password ("pouch server invite").
func RecoveryInvite(cfg Config, userName string) (api.InviteLink, error) {
	path := filepath.Join(cfg.DataDir, "pouch.db")
	if _, err := os.Stat(path); err != nil {
		return api.InviteLink{}, fmt.Errorf("no pouch server has run with these settings: there is no database at %s", path)
	}
	db, err := store.Open(path)
	if err != nil {
		return api.InviteLink{}, fmt.Errorf("opening the database: %w", err)
	}
	defer db.Close()
	if cfg.OIDCIssuer != "" {
		return api.InviteLink{}, fmt.Errorf("this server has no passwords: people sign in through %s. To make someone an admin, set POUCH_ADMIN to their username there and restart", cfg.OIDCIssuer)
	}
	if userName == "" {
		userName = cfg.Admin
	}
	u, err := db.UserByName(userName)
	if err != nil {
		return api.InviteLink{}, fmt.Errorf("there is no user named %q on this server", userName)
	}
	return newInvite(db, cfg.URL, u)
}
