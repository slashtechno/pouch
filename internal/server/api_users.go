package server

// API operations on users, all for admins.

import (
	"context"
	"net/http"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
)

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request, u store.User) {
	if err := adminOnly(u); err != nil {
		writeError(w, err)
		return
	}
	users, err := s.store.ListUsers()
	if err != nil {
		writeError(w, err)
		return
	}
	out := []api.User{}
	for _, row := range users {
		out = append(out, toAPIUser(row))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleNewUser adds a user and answers with their invite link.
func (s *Server) handleNewUser(w http.ResponseWriter, r *http.Request, u store.User) {
	var in api.NewUserRequest
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, err)
		return
	}
	invite, err := s.newUser(u, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, invite)
}

func (s *Server) newUser(admin store.User, in api.NewUserRequest) (api.InviteLink, error) {
	if err := adminOnly(admin); err != nil {
		return api.InviteLink{}, err
	}
	if err := checkName("usernames", in.Name); err != nil {
		return api.InviteLink{}, err
	}
	if in.Role != api.Admin && in.Role != api.Member {
		return api.InviteLink{}, refuse(http.StatusUnprocessableEntity, "a user is an admin or a member")
	}
	if _, err := s.store.UserByName(in.Name); err == nil {
		return api.InviteLink{}, refuse(http.StatusConflict, "there is already a user named %s", in.Name)
	}
	created, err := s.store.CreateUser(in.Name, in.Role)
	if err != nil {
		return api.InviteLink{}, err
	}
	if s.usesOIDC() {
		// Nothing to send them: they sign in through the provider.
		return api.InviteLink{User: created.Name}, nil
	}
	return newInvite(s.store, s.cfg.URL, created)
}

// handleResetUser signs a user out everywhere at once: for a lost
// laptop, for someone who should no longer get in, or for a forgotten
// password. With passwords, the old one stops working too and the answer
// carries a link for choosing a new one.
func (s *Server) handleResetUser(w http.ResponseWriter, r *http.Request, u store.User) {
	if err := adminOnly(u); err != nil {
		writeError(w, err)
		return
	}
	target, err := s.store.UserByName(r.PathValue("name"))
	if err != nil {
		writeError(w, refuse(http.StatusNotFound, "there is no user named %s", r.PathValue("name")))
		return
	}
	if err := s.store.ResetUser(target.ID); err != nil {
		writeError(w, err)
		return
	}
	s.signedOut(r.Context(), target)
	if s.usesOIDC() {
		// No link to send: they come back through the provider, if it
		// still lets them.
		writeJSON(w, http.StatusOK, api.InviteLink{User: target.Name})
		return
	}
	invite, err := newInvite(s.store, s.cfg.URL, target)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invite)
}

// handleDeleteUser removes a user who has no boxes left.
func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request, u store.User) {
	err := s.deleteUser(r.Context(), u, r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteUser(ctx context.Context, admin store.User, name string) error {
	if err := adminOnly(admin); err != nil {
		return err
	}
	if name == admin.Name {
		return refuse(http.StatusUnprocessableEntity, "you cannot remove yourself")
	}
	target, err := s.store.UserByName(name)
	if err != nil {
		return refuse(http.StatusNotFound, "there is no user named %s", name)
	}
	boxes, err := s.store.ListBoxes(target.ID)
	if err != nil {
		return err
	}
	if len(boxes) > 0 {
		return refuse(http.StatusConflict, "the user %s still has boxes (%d); delete them first with: pouch rm <box>", target.Name, len(boxes))
	}
	if err := s.store.DeleteUser(target.ID); err != nil {
		return err
	}
	s.signedOut(ctx, target)
	return nil
}
