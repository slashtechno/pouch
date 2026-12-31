package server

// API operations that are WebSockets instead of JSON: the SSH tunnel, and
// making, backing up, restoring and copying a box. (Building the box image
// is one too; it is in image.go.)

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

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

// handleBackup sends a box's disk as one archive. The box is stopped for
// the moment the archive is made.
func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request, u store.User) {
	b, err := s.boxFor(u, r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	ws, done := s.openStream(w, r)
	if ws == nil {
		return
	}
	defer done()
	ctx := keepAwake(r.Context(), ws)
	sendResult(ws, s.sendBackup(ctx, ws, b))
}

func (s *Server) sendBackup(ctx context.Context, ws *websocket.Conn, b store.Box) error {
	path, err := s.transferPath()
	if err != nil {
		return err
	}
	defer os.RemoveAll(filepath.Dir(path))
	if err := s.backupBox(ctx, b, path); err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return api.SendArchive(ctx, ws, file)
}

// handleRestore makes a new box from an uploaded backup.
//
// The archive is unpacked by the VM tool on the server itself, outside any
// box. Members are trusted that far. If that ever has to change, this is
// the place to check the archive or the person.
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request, u store.User) {
	name := r.PathValue("name")
	// Before receiving what may be gigabytes.
	if err := s.checkNewBox(u, name); err != nil {
		writeError(w, err)
		return
	}
	ws, done := s.openStream(w, r)
	if ws == nil {
		return
	}
	defer done()
	sendResult(ws, s.receiveRestore(r.Context(), ws, u, name))
}

func (s *Server) receiveRestore(ctx context.Context, ws *websocket.Conn, u store.User, name string) error {
	path, err := s.transferPath()
	if err != nil {
		return err
	}
	defer os.RemoveAll(filepath.Dir(path))
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	// A backup this server could hold as a box is no larger than a box.
	limit := &atMost{to: file, left: int64(s.cfg.BoxDiskGB) << 30}
	_, err = api.ReceiveArchive(ctx, ws, limit)
	file.Close()
	if err != nil {
		return err
	}
	// The upload kept the connection busy. Unpacking is silent.
	ctx = keepAwake(ctx, ws)
	_, err = s.restoreBox(ctx, u, name, path)
	return err
}

// atMost passes on what is written to it, up to a number of bytes.
type atMost struct {
	to   io.Writer
	left int64
}

func (a *atMost) Write(part []byte) (int, error) {
	a.left -= int64(len(part))
	if a.left < 0 {
		return 0, refuse(http.StatusRequestEntityTooLarge, "that backup is larger than a box's disk on this server")
	}
	return a.to.Write(part)
}

// handleNewBox makes a new box from the box image.
func (s *Server) handleNewBox(w http.ResponseWriter, r *http.Request, u store.User) {
	name := r.PathValue("name")
	if err := s.checkNewBox(u, name); err != nil {
		writeError(w, err)
		return
	}
	ws, done := s.openStream(w, r)
	if ws == nil {
		return
	}
	defer done()
	_, err := s.newBox(keepAwake(r.Context(), ws), u, name)
	sendResult(ws, err)
}

// checkNewBox refuses what can be refused before the slow part. Both are
// checked again when the box is made.
func (s *Server) checkNewBox(u store.User, name string) error {
	if err := s.checkNewBoxName(name); err != nil {
		return err
	}
	return s.checkBoxLimit(u)
}

// handleCopyBox makes a new box, named by ?to=, from a copy of another.
func (s *Server) handleCopyBox(w http.ResponseWriter, r *http.Request, u store.User) {
	source, err := s.boxFor(u, r.PathValue("name"))
	if err == nil {
		err = s.checkNewBox(u, r.URL.Query().Get("to"))
	}
	if err != nil {
		writeError(w, err)
		return
	}
	ws, done := s.openStream(w, r)
	if ws == nil {
		return
	}
	defer done()
	ctx := keepAwake(r.Context(), ws)
	_, err = s.copyBox(ctx, u, source, r.URL.Query().Get("to"))
	sendResult(ws, err)
}

// openStream turns a request into a WebSocket (see internal/api/stream.go
// for why and for what is sent on it). Anything that should be refused
// with an ordinary error has to be refused before this. ws is nil when the
// request could not be turned into one. Otherwise call done at the end:
// until then, a server that is shutting down waits (see finishRequests).
func (s *Server) openStream(w http.ResponseWriter, r *http.Request) (ws *websocket.Conn, done func()) {
	// Counted before the server lets go of the connection, so that a
	// shutdown at this very moment still waits.
	s.streams.Add(1)
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		s.streams.Done()
		return nil, nil // Accept has already answered
	}
	return ws, func() {
		ws.CloseNow()
		s.streams.Done()
	}
}

// keepAwake sends a ping every half minute, so that a proxy does not take
// a long silence for a dead connection and close it. Call it once nothing
// more is expected from the other side. The context it returns ends when
// the other side goes away, which stops the work being done for it.
func keepAwake(ctx context.Context, ws *websocket.Conn) context.Context {
	ctx = ws.CloseRead(ctx) // also reads the answers to the pings
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
				ws.Ping(ctx)
			}
		}
	}()
	return ctx
}

// sendResult ends a stream by telling the other side how it went.
func sendResult(ws *websocket.Conn, err error) {
	var result api.StreamResult
	if err != nil {
		result.Error = err.Error()
		var refused refusal
		if !errors.As(err, &refused) {
			log.Printf("error: %v", err)
		}
	}
	message, _ := json.Marshal(result)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws.Write(ctx, websocket.MessageText, message)
	ws.Close(websocket.StatusNormalClosure, "")
}

func (s *Server) transfersDir() string { return filepath.Join(s.cfg.DataDir, "transfers") }

// transferPath is a file name for a backup on its way in or out, in a new
// folder of its own. Remove the folder afterwards, not just the file: when
// it is interrupted, the VM tool leaves an unfinished file beside it.
func (s *Server) transferPath() (string, error) {
	if err := os.MkdirAll(s.transfersDir(), 0o700); err != nil {
		return "", err
	}
	folder, err := os.MkdirTemp(s.transfersDir(), "box-*")
	if err != nil {
		return "", err
	}
	return filepath.Join(folder, "box.pouchbox"), nil
}
