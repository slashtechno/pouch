package server

// The front door for apps running in boxes. A request for an exposed
// hostname passes the visibility check here and is then forwarded to the
// app's port inside its box.
//
// Code in a box is untrusted, so three rules hold in this file:
//   - the check runs on every request; a hostname being hard to guess or
//     missing from DNS protects nothing
//   - sign-in cookies are per hostname and never reach the box
//   - an app cannot be told a made-up user name

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
)

const appLoginPath = "/.pouch/login"

func (s *Server) serveApp(w http.ResponseWriter, r *http.Request, a store.App) {
	if r.URL.Path == appLoginPath {
		s.finishAppLogin(w, r, a)
		return
	}

	visitor := ""
	if a.Visibility != api.Public {
		// A page on another address must not be able to use a visitor's
		// sign-in here. Browsers say where such a request comes from in
		// the Origin header, including for WebSockets.
		if origin := r.Header.Get("Origin"); origin != "" && origin != s.appURL(a.Hostname) {
			http.Error(w, "this app is not public, so other sites cannot send requests to it", http.StatusForbidden)
			return
		}
		// Some requests carry no Origin, such as an image another page
		// embeds. Browsers still say they come from elsewhere, in
		// Sec-Fetch-Site. Following a link ("navigate") stays allowed.
		from := r.Header.Get("Sec-Fetch-Site")
		if (from == "same-site" || from == "cross-site") && r.Header.Get("Sec-Fetch-Mode") != "navigate" {
			http.Error(w, "this app is not public, so other sites cannot send requests to it", http.StatusForbidden)
			return
		}
		u, signedIn := s.userFromCookie(r, appCookie, kindApp, a.Hostname)
		if !signedIn {
			s.startAppLogin(w, r, a)
			return
		}
		if !mayUse(u, a.OwnerID) {
			s.renderMessage(w, http.StatusForbidden, "This app is private",
				"The app at "+a.Hostname+" belongs to someone else.")
			return
		}
		visitor = u.Name
	}

	s.forwardToApp(w, r, a, visitor)
}

// startAppLogin sends a visitor without an app cookie to the pouch server
// to prove who they are. A cookie cannot simply be shared with the app's
// hostname, because then code in one box could read everyone's session.
func (s *Server) startAppLogin(w http.ResponseWriter, r *http.Request, a store.App) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "sign in at "+s.cfg.URL+" first", http.StatusUnauthorized)
		return
	}
	query := url.Values{"host": {a.Hostname}, "path": {r.URL.RequestURI()}}
	http.Redirect(w, r, s.cfg.URL+"/auth/app?"+query.Encode(), http.StatusFound)
}

// finishAppLogin is where the pouch server sends the visitor back to, on
// the app's own hostname, carrying a one-time code. The code becomes a
// cookie for this hostname alone.
func (s *Server) finishAppLogin(w http.ResponseWriter, r *http.Request, a store.App) {
	u, ok := s.useOnce(kindHandoff, r.URL.Query().Get("code"), a.Hostname)
	if !ok {
		s.renderMessage(w, http.StatusUnauthorized, "That sign-in has expired", "Open "+a.Hostname+" again to retry.")
		return
	}

	secret, err := issue(s.store, u.ID, kindApp, "", a.Hostname, sessionLife)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.setCookie(w, appCookie, secret, sessionLife)
	http.Redirect(w, r, localPath(r.URL.Query().Get("path")), http.StatusFound)
}

// localPath makes sure a redirect target stays on the current hostname.
func localPath(path string) string {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.Contains(path, `\`) {
		return "/"
	}
	// Browsers drop tabs and newlines from addresses, which could turn
	// "/<tab>/evil.example" into "//evil.example".
	for _, char := range path {
		if char < ' ' || char == 0x7f {
			return "/"
		}
	}
	return path
}

// forwardToApp passes a request that has been let through on to the app.
// visitor is the signed-in person's username, or empty for a public app.
func (s *Server) forwardToApp(w http.ResponseWriter, r *http.Request, a store.App, visitor string) {
	proxy := &httputil.ReverseProxy{
		// Shared by all requests, so connections to an app are reused.
		Transport: s.appTransport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			// This made-up address never reaches DNS. It names the box and
			// port for dialApp below.
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = fmt.Sprintf("%s.box:%d", a.Box, a.Port)
			// The app sees the hostname the visitor typed.
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
			pr.Out.Header.Set("X-Forwarded-Proto", s.url.Scheme)
			s.removePouchSecrets(pr.Out)
			// Only the server may say who the visitor is. Remove whatever
			// the visitor sent, in any spelling, then set the truth.
			for name := range pr.Out.Header {
				if strings.EqualFold(strings.ReplaceAll(name, "_", "-"), "X-Pouch-User") {
					pr.Out.Header.Del(name)
				}
			}
			if visitor != "" {
				pr.Out.Header.Set("X-Pouch-User", visitor)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if b, boxErr := s.store.BoxByName(a.Box); boxErr == nil && !b.WantRunning {
				s.renderMessage(w, http.StatusBadGateway, "This app's box is stopped",
					"Its owner can start it with: pouch start "+a.Box)
				return
			}
			s.renderMessage(w, http.StatusBadGateway, "Nothing is answering",
				fmt.Sprintf("The box %s did not answer on port %d. Check that the app is running there and listening on that port.", a.Box, a.Port))
		},
	}
	proxy.ServeHTTP(w, r)
}

func (s *Server) newAppTransport() *http.Transport {
	return &http.Transport{
		DialContext:           s.dialApp,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 5 * time.Minute,
	}
}

// dialApp connects to a port inside a box. It is how the transport above
// opens connections, and gets addresses of the form "<box>.box:<port>",
// as forwardToApp writes them.
func (s *Server) dialApp(ctx context.Context, network, address string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, err
	}
	boxName := strings.TrimSuffix(host, ".box")
	if s.testDial != nil {
		return s.testDial(ctx, boxName, port)
	}
	b, err := s.store.BoxByName(boxName)
	if err != nil {
		return nil, err
	}
	return s.dialBox(ctx, b, port)
}

// removePouchSecrets takes pouch's own cookies out of a request on its
// way to a box, leaving the app's cookies alone. All of pouch's cookies
// have names starting "pouch_", with "__Host-" before that on HTTPS (see
// cookieName). A pouch command's token goes too: one arrives here when a
// command is pointed at an app's address by mistake.
func (s *Server) removePouchSecrets(r *http.Request) {
	if strings.HasPrefix(bearerToken(r), "pouch_") {
		r.Header.Del("Authorization")
	}
	// Worked on as text: Go's own cookie functions drop values that browsers
	// send but the standard does not allow, such as JSON.
	var kept []string
	for _, header := range r.Header.Values("Cookie") {
		for cookie := range strings.SplitSeq(header, ";") {
			cookie = strings.TrimSpace(cookie)
			if cookie != "" && !strings.HasPrefix(strings.TrimPrefix(cookie, "__Host-"), "pouch_") {
				kept = append(kept, cookie)
			}
		}
	}
	r.Header.Del("Cookie")
	if len(kept) > 0 {
		r.Header.Set("Cookie", strings.Join(kept, "; "))
	}
}

// handleTLSCheck answers Caddy's question "may I get a certificate for
// this domain?" (on-demand TLS). Without it, anyone could point a domain
// at the server and make it request certificates without end.
func (s *Server) handleTLSCheck(w http.ResponseWriter, r *http.Request) {
	domain := r.URL.Query().Get("domain")
	if domain == s.url.Hostname() {
		return
	}
	if _, err := s.store.AppByHostname(domain); err == nil {
		return
	}
	http.Error(w, "not a pouch hostname", http.StatusNotFound)
}
