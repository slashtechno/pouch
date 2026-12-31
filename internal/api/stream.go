package api

// How making a box, backup, restore, copy and building the box image
// travel.
//
// They can take minutes and backups are large, and a proxy in front of a
// server (Cloudflare, for one) caps the size of an upload and gives up on
// a request that stays silent. So each of them is a WebSocket, as
// "pouch ssh" is. An archive crosses it as binary messages. One text
// message ends the exchange: a StreamResult from the server, or any text
// from the CLI when its upload is complete.

import (
	"context"
	"io"

	"github.com/coder/websocket"
)

// StreamResult is the server's last message: how the operation went.
type StreamResult struct {
	Error string `json:"error,omitempty"` // empty when it worked
}

// One megabyte of archive goes in each message.
const messageSize = 1 << 20

// SendArchive sends everything in archive as binary messages.
func SendArchive(ctx context.Context, ws *websocket.Conn, archive io.Reader) error {
	part := make([]byte, messageSize)
	for {
		n, err := io.ReadFull(archive, part)
		if n > 0 {
			if err := ws.Write(ctx, websocket.MessageBinary, part[:n]); err != nil {
				return err
			}
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil // the end of the archive
		}
		if err != nil {
			return err
		}
	}
}

// WriteError is what went wrong with writing down an archive that did
// arrive: a full disk, for example.
type WriteError struct{ Err error }

func (e WriteError) Error() string { return e.Err.Error() }
func (e WriteError) Unwrap() error { return e.Err }

// ReceiveArchive writes the binary messages that arrive to archive, and
// returns the text message that ends them.
func ReceiveArchive(ctx context.Context, ws *websocket.Conn, archive io.Writer) (last []byte, err error) {
	ws.SetReadLimit(2 * messageSize)
	for {
		kind, message, err := ws.Read(ctx)
		if err != nil {
			return nil, err
		}
		if kind == websocket.MessageText {
			return message, nil
		}
		if _, err := archive.Write(message); err != nil {
			return nil, WriteError{err}
		}
	}
}
