package server

// API operations on boxes. What each one actually does to a box is in
// boxes.go. Backups, restores and the SSH tunnel are in streams.go.

import (
	"context"
	"net/http"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
)

func (s *Server) handleListBoxes(w http.ResponseWriter, r *http.Request, u store.User) {
	boxes, err := s.listBoxes(r.Context(), u)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, boxes)
}

func (s *Server) handleNewBox(w http.ResponseWriter, r *http.Request, u store.User) {
	var in api.NewBoxRequest
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, err)
		return
	}
	b, err := s.newBox(r.Context(), u, in.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	s.writeBox(w, r, b, http.StatusCreated)
}

func (s *Server) handleGetBox(w http.ResponseWriter, r *http.Request, u store.User) {
	b, err := s.boxFor(u, r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	s.writeBox(w, r, b, http.StatusOK)
}

func (s *Server) handleDeleteBox(w http.ResponseWriter, r *http.Request, u store.User) {
	b, err := s.boxFor(u, r.PathValue("name"))
	if err == nil {
		err = s.deleteBox(r.Context(), b)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleStartBox(w http.ResponseWriter, r *http.Request, u store.User) {
	s.setRunningAndAnswer(w, r, u, api.Start)
}

func (s *Server) handleStopBox(w http.ResponseWriter, r *http.Request, u store.User) {
	s.setRunningAndAnswer(w, r, u, api.Stop)
}

func (s *Server) handleRestartBox(w http.ResponseWriter, r *http.Request, u store.User) {
	s.setRunningAndAnswer(w, r, u, api.Restart)
}

func (s *Server) setRunningAndAnswer(w http.ResponseWriter, r *http.Request, u store.User, action string) {
	b, err := s.boxFor(u, r.PathValue("name"))
	if err == nil {
		err = s.setRunning(r.Context(), b, action)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	s.writeBox(w, r, b, http.StatusOK)
}

func (s *Server) handleCopyBox(w http.ResponseWriter, r *http.Request, u store.User) {
	var in api.NewBoxRequest
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, err)
		return
	}
	source, err := s.boxFor(u, r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	b, err := s.copyBox(r.Context(), u, source, in.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	s.writeBox(w, r, b, http.StatusCreated)
}

func (s *Server) listBoxes(ctx context.Context, u store.User) ([]api.Box, error) {
	boxes, err := s.store.ListBoxes(scope(u))
	if err != nil {
		return nil, err
	}
	apps, err := s.store.ListApps(scope(u))
	if err != nil {
		return nil, err
	}
	running, err := s.vm.Running(ctx)
	if err != nil {
		return nil, err
	}
	out := []api.Box{}
	for _, b := range boxes {
		out = append(out, s.toAPIBox(b, running, apps))
	}
	return out, nil
}

// writeBox answers with one box, as it is now.
func (s *Server) writeBox(w http.ResponseWriter, r *http.Request, b store.Box, status int) {
	// Read the row again: the operation may have changed it.
	b, err := s.store.BoxByName(b.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	apps, err := s.store.ListApps(b.OwnerID)
	if err != nil {
		writeError(w, err)
		return
	}
	running, err := s.vm.Running(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, status, s.toAPIBox(b, running, apps))
}
