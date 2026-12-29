package server

// API operations that carry raw streams instead of JSON: the SSH tunnel,
// box backups and restores.

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"github.com/coder/websocket"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
)

// handleSSH connects a WebSocket to a box's SSH server. "pouch ssh" and
// "ssh shop.pouch" run "pouch tunnel", which opens this, so SSH needs no
// public port of its own and passes through any proxy that can carry a
// WebSocket.
//
// The token decides who may reach which box. SSH then does its own key
// check inside the tunnel. The server is still trusted: it tells the CLI
// which host key to expect, and holds a key of its own to every box.
func (s *Server) handleSSH(w http.ResponseWriter, r *http.Request, u store.User) {
	b, err := s.boxFor(u, r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	boxConn, err := s.dialSSHPort(r.Context(), b)
	if err != nil {
		writeError(w, refuse(http.StatusBadGateway, "%v", err))
		return
	}
	defer boxConn.Close()
	// Listed while it is open, so that signing this user out can close it.
	s.tunnelsMu.Lock()
	s.tunnels[boxConn] = u.ID
	s.tunnelsMu.Unlock()
	defer func() {
		s.tunnelsMu.Lock()
		delete(s.tunnels, boxConn)
		s.tunnelsMu.Unlock()
	}()

	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept has already answered
	}
	defer ws.CloseNow()
	ws.SetReadLimit(-1) // SSH decides its own packet sizes

	// Copy bytes both ways until either side hangs up.
	client := websocket.NetConn(r.Context(), ws, websocket.MessageBinary)
	go func() {
		io.Copy(boxConn, client)
		boxConn.Close()
	}()
	io.Copy(client, boxConn)
}

// closeTunnels ends every SSH connection a user has open into boxes.
func (s *Server) closeTunnels(userID int64) {
	s.tunnelsMu.Lock()
	defer s.tunnelsMu.Unlock()
	for conn, owner := range s.tunnels {
		if owner == userID {
			conn.Close() // handleSSH then tidies up and takes it off the list
		}
	}
}

// handleBackup sends a box's disk as one archive file. The box is stopped
// for the moment the archive is made.
func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request, u store.User) {
	b, err := s.boxFor(u, r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	path, err := s.transferPath()
	if err != nil {
		writeError(w, err)
		return
	}
	defer os.Remove(path)
	if err := s.backupBox(r.Context(), b, path); err != nil {
		writeError(w, err)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		writeError(w, err)
		return
	}
	defer file.Close()
	if info, err := file.Stat(); err == nil {
		w.Header().Set("Content-Length", fmt.Sprint(info.Size()))
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	io.Copy(w, file)
}

// handleRestore makes a new box from an uploaded backup.
//
// Admins only: the archive is unpacked by the VM tool on the server
// itself, outside any box, so it has to come from someone trusted.
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request, u store.User) {
	name := r.PathValue("name")
	if u.Role != api.Admin {
		writeError(w, refuse(http.StatusForbidden, "only admins can restore a backup, because the server itself unpacks the file"))
		return
	}
	// Refuse a bad name before receiving what may be gigabytes.
	if err := s.checkNewBoxName(name); err != nil {
		writeError(w, err)
		return
	}
	path, err := s.transferPath()
	if err != nil {
		writeError(w, err)
		return
	}
	defer os.Remove(path)
	file, err := os.Create(path)
	if err != nil {
		writeError(w, err)
		return
	}
	_, err = io.Copy(file, r.Body)
	file.Close()
	if err != nil {
		writeError(w, fmt.Errorf("the upload was cut short: %w", err))
		return
	}
	if _, err := s.restoreBox(r.Context(), u, name, path); err != nil {
		log.Printf("restore of %s failed: %v", name, err)
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) transfersDir() string { return filepath.Join(s.cfg.DataDir, "transfers") }

// transferPath is a fresh file name for a backup on its way in or out.
func (s *Server) transferPath() (string, error) {
	if err := os.MkdirAll(s.transfersDir(), 0o700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(s.transfersDir(), "box-*.pouchbox")
	if err != nil {
		return "", err
	}
	file.Close()
	os.Remove(file.Name()) // the VM tool wants to create the file itself
	return file.Name(), nil
}
