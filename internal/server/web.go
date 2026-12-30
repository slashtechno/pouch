package server

// The few pages pouch shows in a browser: signing in, choosing a password,
// approving "pouch login", a small home page, and the hand-off that signs
// a visitor in to a private app. Their HTML is in web/pages.html.

import (
	"embed"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
)

//go:embed web/pages.html web/water.css
var webFiles embed.FS

var pages = template.Must(template.ParseFS(webFiles, "web/pages.html"))

func (s *Server) registerPages() {
	s.mux.HandleFunc("GET /water.css", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, webFiles, "web/water.css")
	})
	s.mux.HandleFunc("GET /tls-check", s.handleTLSCheck) // asked by Caddy; see proxy.go
	s.mux.HandleFunc("GET /{$}", s.pageHome)
	s.mux.HandleFunc("POST /logout", s.pageLogout)
	s.mux.HandleFunc("POST /computers/{id}/signout", s.pageSignOutComputer)
	s.mux.HandleFunc("GET /activate", s.pageActivate)
	s.mux.HandleFunc("POST /activate", s.pageApprove)
	s.mux.HandleFunc("GET /auth/app", s.pageAppAuth)

	// A server signs people in one way or the other, never both.
	if s.usesOIDC() {
		s.mux.HandleFunc("GET /oidc/start", s.pageOIDCStart)
		s.mux.HandleFunc("GET /oidc/callback", s.pageOIDCCallback)
	} else {
		s.mux.HandleFunc("POST /login", s.pageLogin)
		s.mux.HandleFunc("POST /password", s.pageChangePassword)
		s.mux.HandleFunc("GET /invite", s.pageInvite)
		s.mux.HandleFunc("POST /invite", s.pageAcceptInvite)
	}
}

// pageData is what a page template is given. Each page uses the fields it
// needs and leaves the rest empty.
type pageData struct {
	Title     string
	Text      string // message page
	Problem   string // what went wrong, shown above a form
	Notice    string // what just worked, shown at the top of the home page
	User      api.User
	Boxes     []api.Box
	Computers []store.Token // computers signed in with "pouch login"
	ServerURL string
	Wanted    string // sign-in page: what the visitor was trying to open
	Name      string // sign-in page: the name already typed
	Code      string // invite and activate pages
	Computer  string // activate page: the computer asking to sign in
	Provider  string // where people sign in instead of with a password, if anywhere
}

func (s *Server) render(w http.ResponseWriter, status int, page string, data pageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Pages can contain one-time codes.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	// No other page may show these inside a frame. Otherwise an app could
	// lay an invisible "approve" button under something worth clicking.
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	w.WriteHeader(status)
	if issuer, err := url.Parse(s.cfg.OIDCIssuer); err == nil && s.usesOIDC() {
		data.Provider = issuer.Host
	}
	pages.ExecuteTemplate(w, page, data)
}

func (s *Server) renderMessage(w http.ResponseWriter, status int, title, text string) {
	s.render(w, status, "message", pageData{Title: title, Text: text})
}

func (s *Server) serverError(w http.ResponseWriter, err error) {
	s.renderMessage(w, http.StatusInternalServerError, "Something went wrong on the server", err.Error())
}

func (s *Server) sessionUser(r *http.Request) (store.User, bool) {
	return s.userFromCookie(r, sessionCookie, kindSession, "")
}

// askToSignIn shows the sign-in form and remembers the page the visitor
// asked for, so they land there afterwards.
func (s *Server) askToSignIn(w http.ResponseWriter, r *http.Request, wanted string) {
	s.setCookie(w, nextCookie, r.URL.RequestURI(), 10*time.Minute)
	s.render(w, http.StatusUnauthorized, "signin", pageData{Title: "Sign in", Wanted: wanted})
}

// afterSignIn sends a freshly signed-in visitor on to where they were
// headed. Only pouch's own two "continue" pages are accepted, so a
// tampered cookie cannot send them somewhere else.
func (s *Server) afterSignIn(w http.ResponseWriter, r *http.Request) {
	next := "/"
	if cookie, err := r.Cookie(s.cookieName(nextCookie)); err == nil {
		if strings.HasPrefix(cookie.Value, "/auth/app?") || strings.HasPrefix(cookie.Value, "/activate?") {
			next = cookie.Value
		}
	}
	s.clearCookie(w, nextCookie)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// ---- home, signing in and out ----

func (s *Server) pageHome(w http.ResponseWriter, r *http.Request) {
	// Sign-in cookies, and the way back from an identity provider, belong
	// to the address in POUCH_URL. Someone who typed another address that
	// reaches this server would sign in and seem to get nowhere.
	if hostOnly(r.Host) != s.url.Hostname() {
		http.Redirect(w, r, s.cfg.URL, http.StatusFound)
		return
	}
	u, signedIn := s.sessionUser(r)
	if !signedIn {
		s.render(w, http.StatusOK, "signin", pageData{Title: "Sign in"})
		return
	}
	s.renderHome(w, r, u, pageData{})
}

// renderHome shows the home page. data carries a Notice or Problem, if
// there is one to show.
func (s *Server) renderHome(w http.ResponseWriter, r *http.Request, u store.User, data pageData) {
	boxes, err := s.listBoxes(r.Context(), u)
	if err != nil {
		s.serverError(w, err)
		return
	}
	computers, err := s.store.ListTokens(u.ID)
	if err != nil {
		s.serverError(w, err)
		return
	}
	data.Title, data.User, data.ServerURL = "Your boxes", toAPIUser(u), s.cfg.URL
	data.Boxes, data.Computers = boxes, computers
	s.render(w, http.StatusOK, "home", data)
}

func (s *Server) pageChangePassword(w http.ResponseWriter, r *http.Request) {
	u, signedIn := s.sessionUser(r)
	if !signedIn {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if _, problem := s.checkPassword(u.Name, r.FormValue("current")); problem != "" {
		s.renderHome(w, r, u, pageData{Problem: "Your current password was not right, so nothing changed."})
		return
	}
	if problem := passwordProblem(r.FormValue("new")); problem != "" {
		s.renderHome(w, r, u, pageData{Problem: problem})
		return
	}
	// Changing the password signs every browser out, this one included, so
	// sign this one straight back in.
	if err := s.setPassword(u, r.FormValue("new")); err != nil {
		s.serverError(w, err)
		return
	}
	if err := s.startSession(w, u); err != nil {
		s.serverError(w, err)
		return
	}
	s.renderHome(w, r, u, pageData{Notice: "Your password is changed. Other browsers have been signed out."})
}

// pageSignOutComputer revokes the token of one computer, for example a
// lost laptop.
func (s *Server) pageSignOutComputer(w http.ResponseWriter, r *http.Request) {
	u, signedIn := s.sessionUser(r)
	if !signedIn {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.store.DeleteToken(u.ID, id); err != nil {
		s.serverError(w, err)
		return
	}
	s.signedOut(r.Context(), u)
	s.renderHome(w, r, u, pageData{Notice: "That computer is signed out."})
}

func (s *Server) pageLogin(w http.ResponseWriter, r *http.Request) {
	name := strings.ToLower(strings.TrimSpace(r.FormValue("name")))
	u, problem := s.checkPassword(name, r.FormValue("password"))
	if problem != "" {
		s.render(w, http.StatusUnauthorized, "signin", pageData{Title: "Sign in", Problem: problem, Name: name})
		return
	}
	if err := s.startSession(w, u); err != nil {
		s.serverError(w, err)
		return
	}
	s.afterSignIn(w, r)
}

func (s *Server) pageLogout(w http.ResponseWriter, r *http.Request) {
	// Signing out also closes the apps this person had open, on every
	// browser. Otherwise their cookies would go on working for weeks.
	if u, signedIn := s.sessionUser(r); signedIn {
		s.store.DeleteCredentialsOf(u.ID, kindApp)
	}
	if cookie, err := r.Cookie(s.cookieName(sessionCookie)); err == nil {
		s.store.DeleteCredential(kindSession, hashSecret(cookie.Value))
	}
	s.clearCookie(w, sessionCookie)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ---- invites: choosing a password ----

const inviteGone = "Invite links work once and for a day. Ask whoever runs this server for a new one."

// pageInvite shows the form without using the code up. Chat apps and mail
// scanners open links to preview them, and that must not spend the invite.
func (s *Server) pageInvite(w http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	u, err := s.store.UserForCredential(kindInvite, hashSecret(code), "")
	if err != nil {
		s.renderMessage(w, http.StatusUnauthorized, "That link no longer works", inviteGone)
		return
	}
	s.render(w, http.StatusOK, "invite", pageData{Title: "Choose a password", Name: u.Name, Code: code})
}

func (s *Server) pageAcceptInvite(w http.ResponseWriter, r *http.Request) {
	code, password := r.FormValue("code"), r.FormValue("password")
	u, err := s.store.UserForCredential(kindInvite, hashSecret(code), "")
	if err != nil {
		s.renderMessage(w, http.StatusUnauthorized, "That link no longer works", inviteGone)
		return
	}
	if problem := passwordProblem(password); problem != "" {
		s.render(w, http.StatusUnprocessableEntity, "invite", pageData{Title: "Choose a password", Name: u.Name, Code: code, Problem: problem})
		return
	}
	if _, ok := s.useOnce(kindInvite, code, ""); !ok {
		s.renderMessage(w, http.StatusUnauthorized, "That link no longer works", inviteGone)
		return
	}
	if err := s.setPassword(u, password); err != nil {
		s.serverError(w, err)
		return
	}
	if err := s.startSession(w, u); err != nil {
		s.serverError(w, err)
		return
	}
	s.afterSignIn(w, r)
}

// ---- approving "pouch login" ----

// pageActivate asks the signed-in visitor whether the computer showing
// this code may sign in as them.
func (s *Server) pageActivate(w http.ResponseWriter, r *http.Request) {
	u, signedIn := s.sessionUser(r)
	if !signedIn {
		s.askToSignIn(w, r, "")
		return
	}
	typed := r.URL.Query().Get("code")
	data := pageData{Title: "Sign in a computer", User: toAPIUser(u)}
	if typed == "" {
		s.render(w, http.StatusOK, "activate", data)
		return
	}
	login, err := s.store.CLILoginByCode(tidyCLICode(typed))
	if err != nil {
		data.Problem = "That code is not waiting to be approved. Codes last ten minutes; run pouch login again for a new one."
		s.render(w, http.StatusNotFound, "activate", data)
		return
	}
	data.Code, data.Computer = login.Code, login.Label
	s.render(w, http.StatusOK, "activate", data)
}

func (s *Server) pageApprove(w http.ResponseWriter, r *http.Request) {
	u, signedIn := s.sessionUser(r)
	if !signedIn {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	code := tidyCLICode(r.FormValue("code"))
	if _, err := s.store.CLILoginByCode(code); err != nil {
		s.renderMessage(w, http.StatusNotFound, "That code has run out of time", "Run pouch login again for a new one.")
		return
	}
	if err := s.store.ApproveCLILogin(code, u.ID); err != nil {
		s.serverError(w, err)
		return
	}
	s.renderMessage(w, http.StatusOK, "That computer is signed in", "Go back to its terminal. You can close this tab.")
}

// ---- signing in to an app ----

// pageAppAuth is where an app's hostname sends a visitor who has no
// cookie for it yet (see startAppLogin in proxy.go). If they are signed in
// here and allowed to see the app, they go back with a one-time code.
func (s *Server) pageAppAuth(w http.ResponseWriter, r *http.Request) {
	host := r.URL.Query().Get("host")
	path := r.URL.Query().Get("path")
	a, err := s.store.AppByHostname(host)
	if err != nil {
		s.renderMessage(w, http.StatusNotFound, "No such app", "Nothing is exposed at that address.")
		return
	}

	u, signedIn := s.sessionUser(r)
	if !signedIn {
		s.askToSignIn(w, r, a.Hostname)
		return
	}
	if a.Visibility != api.Public && !mayUse(u, a.OwnerID) {
		s.renderMessage(w, http.StatusForbidden, "This app is private",
			"The app at "+a.Hostname+" belongs to someone else.")
		return
	}

	// The code is tied to this one hostname, so a box cannot use a code it
	// receives to sign in anywhere else.
	code, err := issue(s.store, u.ID, kindHandoff, "", a.Hostname, oneTimeLife)
	if err != nil {
		s.serverError(w, err)
		return
	}
	query := url.Values{"code": {code}, "path": {path}}
	http.Redirect(w, r, s.appURL(a.Hostname)+appLoginPath+"?"+query.Encode(), http.StatusFound)
}
