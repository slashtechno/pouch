package server

// API operations on apps: the web addresses given to ports in boxes. The
// requests for those addresses are served by proxy.go.

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
)

// maxAppsPerBox keeps one person from making the server ask for
// certificates without end: each address needs its own.
const maxAppsPerBox = 10

func (s *Server) handleListApps(w http.ResponseWriter, r *http.Request, u store.User) {
	apps, err := s.store.ListApps(scope(u))
	if err != nil {
		writeError(w, err)
		return
	}
	out := []api.App{}
	for _, row := range apps {
		out = append(out, s.toAPIApp(row))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleExpose serves a port of a box at a hostname, or changes the app
// already at that hostname.
func (s *Server) handleExpose(w http.ResponseWriter, r *http.Request, u store.User) {
	var in api.ExposeRequest
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, err)
		return
	}
	hostname := strings.ToLower(r.PathValue("hostname"))
	b, err := s.boxFor(u, in.Box)
	if err != nil {
		writeError(w, err)
		return
	}
	// Checking an address and taking it must be one step, or two requests
	// at the same moment could both pass the check.
	s.appsMu.Lock()
	defer s.appsMu.Unlock()
	if err := s.checkApp(u, hostname, b, in); err != nil {
		writeError(w, err)
		return
	}
	if err := s.store.PutApp(hostname, b.ID, in.Port, in.Visibility); err != nil {
		writeError(w, err)
		return
	}
	row, err := s.store.AppByHostname(hostname)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.toAPIApp(row))
}

func (s *Server) handleUnexpose(w http.ResponseWriter, r *http.Request, u store.User) {
	hostname := strings.ToLower(r.PathValue("hostname"))
	s.appsMu.Lock()
	defer s.appsMu.Unlock()
	row, err := s.store.AppByHostname(hostname)
	if err != nil || !mayUse(u, row.OwnerID) {
		writeError(w, refuse(http.StatusNotFound, "you have no app at %s; see: pouch apps", hostname))
		return
	}
	if err := s.store.DeleteApp(row.Hostname); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var hostnamePattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]*[a-z0-9]$`)

// checkApp decides whether a user may serve a box at a hostname.
//
// Under the server's app domain, a box owns its own name and anything
// that starts with its name and a dash: the box "shop" may use
// shop.example.dev and shop-api.example.dev (each after the app prefix,
// if one is set). Any other address is a custom domain. Only admins may
// add those, because whoever holds a hostname receives everything sent to
// it, and the server cannot know which other names people use to reach it.
func (s *Server) checkApp(u store.User, hostname string, b store.Box, in api.ExposeRequest) error {
	if in.Port < 1 || in.Port > 65535 {
		return refuse(http.StatusUnprocessableEntity, "a port is a number from 1 to 65535")
	}
	if in.Visibility != api.Private && in.Visibility != api.Public {
		return refuse(http.StatusUnprocessableEntity, "an app is private or public")
	}
	if !hostnamePattern.MatchString(hostname) || len(hostname) > 253 {
		return refuse(http.StatusUnprocessableEntity, "that is not a usable web address: %s. Names use lowercase letters, digits and dashes", hostname)
	}
	if hostname == s.url.Hostname() {
		return refuse(http.StatusUnprocessableEntity, "the address %s is the pouch server itself", hostname)
	}

	if !s.isAppHostname(hostname) {
		if u.Role != api.Admin {
			return refuse(http.StatusForbidden, "only admins can serve an app at an address that is not like %s", s.appHostname(b.Name))
		}
	} else {
		label := strings.TrimSuffix(strings.TrimPrefix(hostname, s.cfg.AppPrefix), "."+s.cfg.AppDomain)
		// One name only: shop-x.blog.example.dev would look like part of
		// the box "blog".
		if strings.Contains(label, ".") || (label != b.Name && !strings.HasPrefix(label, b.Name+"-")) {
			return refuse(http.StatusUnprocessableEntity, "the box %s can use %s, or %s with a dash and more after its name",
				b.Name, s.appHostname(b.Name), s.appHostname(b.Name+"-api"))
		}
		if other, err := s.store.BoxByName(label); err == nil && other.ID != b.ID {
			return refuse(http.StatusConflict, "the address %s belongs to the box %s", hostname, label)
		}
	}

	existing, err := s.store.AppByHostname(hostname)
	if err == nil && !mayUse(u, existing.OwnerID) {
		return refuse(http.StatusConflict, "the address %s is already in use", hostname)
	}
	if err != nil { // a new address, not a change to an existing one
		apps, err := s.store.ListApps(b.OwnerID)
		if err != nil {
			return err
		}
		count := 0
		for _, a := range apps {
			if a.BoxID == b.ID {
				count++
			}
		}
		if count >= maxAppsPerBox {
			return refuse(http.StatusForbidden, "the box %s already has %d web addresses, which is the most a box can have", b.Name, count)
		}
	}
	return nil
}
