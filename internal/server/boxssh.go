package server

// Connections into boxes. Each box runs an ordinary SSH server on one
// published port, and there are two ways in:
//
//   - A person's own SSH connection, carried by the tunnel (handleSSH in
//     streams.go), goes straight to that port: dialSSHPort. Connecting is
//     using the box, so a stopped box is started.
//   - A visitor to an app goes through the server's own SSH connection
//     into the box, which forwards to the app's port: dialBox. So exposing
//     a new app needs no change to the box. A visitor never starts a box
//     that was stopped on purpose (see wake in boxes.go).

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
)

// loadOrCreateSSHKey reads the server's private key, making one on first
// start. Its public half goes into every box's list of allowed keys.
func loadOrCreateSSHKey(path string) (ssh.Signer, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		block, err := ssh.MarshalPrivateKey(private, "pouch server")
		if err != nil {
			return nil, err
		}
		data = pem.EncodeToMemory(block)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return ssh.ParsePrivateKey(data)
}

func (s *Server) sshPublicKey() string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.sshKey.PublicKey()))) + " pouch-server"
}

// sshClient returns a connection to the box's SSH server, reusing one if
// it is already open.
func (s *Server) sshClient(ctx context.Context, b store.Box) (*ssh.Client, error) {
	s.sshClientMu.Lock()
	client, ok := s.sshClients[b.ID]
	s.sshClientMu.Unlock()
	if ok {
		return client, nil
	}

	// The box's host key was recorded when the box was set up. Checking it
	// means the server only ever talks to the box it expects.
	hostKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(b.HostKey))
	if err != nil {
		return nil, fmt.Errorf("there is no usable SSH host key on record for %s", b.Name)
	}
	address, err := s.sshAddress(ctx, b)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		return nil, err
	}
	// A box that accepts the connection and then says nothing must not
	// hold this up for ever, so the whole greeting gets ten seconds.
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	sshConn, channels, requests, err := ssh.NewClientConn(conn, address, &ssh.ClientConfig{
		User:            "dev",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(s.sshKey)},
		HostKeyCallback: ssh.FixedHostKey(hostKey),
		// Post-quantum key exchange only, matching what boxes accept
		// (image/files/sshd.conf).
		Config: ssh.Config{KeyExchanges: []string{ssh.KeyExchangeMLKEM768X25519}},
	})
	if err != nil {
		conn.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{}) // no deadline from here on
	client = ssh.NewClient(sshConn, channels, requests)

	s.sshClientMu.Lock()
	defer s.sshClientMu.Unlock()
	if existing, ok := s.sshClients[b.ID]; ok {
		// Another request connected at the same moment. Keep theirs.
		client.Close()
		return existing, nil
	}
	s.sshClients[b.ID] = client
	return client, nil
}

// dropSSHClient closes the cached connection to a box, if there is one.
func (s *Server) dropSSHClient(boxID int64) {
	s.sshClientMu.Lock()
	defer s.sshClientMu.Unlock()
	if client, ok := s.sshClients[boxID]; ok {
		client.Close()
		delete(s.sshClients, boxID)
	}
}

// dialBox opens a connection to a port inside a box. If the box turns out
// to be down, it is started first, and the app inside is given a few
// seconds to come back up.
func (s *Server) dialBox(ctx context.Context, b store.Box, port int) (net.Conn, error) {
	// A box stopped on purpose is not tried: nothing of it is listening,
	// and its port may be in use by some other program by now.
	if !b.WantRunning {
		return nil, stoppedOnPurpose(b)
	}
	conn, err := s.dialBoxOnce(ctx, b, port)
	if err == nil {
		return conn, nil
	}
	started, wakeErr := s.wake(ctx, b)
	if wakeErr != nil {
		return nil, wakeErr
	}
	if !started {
		// The box is up. Either nothing is listening on the port, or the
		// box restarted itself and the old connection was dropped just
		// now, in which case a second try opens a new one.
		return s.dialBoxOnce(ctx, b, port)
	}
	// Starting it may have given it the host key it did not have yet.
	if b, err = s.store.BoxByName(b.Name); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		conn, err := s.dialBoxOnce(ctx, b, port)
		if err == nil || time.Now().After(deadline) {
			return conn, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (s *Server) dialBoxOnce(ctx context.Context, b store.Box, port int) (net.Conn, error) {
	client, err := s.sshClient(ctx, b)
	if err != nil {
		return nil, err
	}
	// A box that has frozen, or been tampered with, may never answer.
	limited, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := client.DialContext(limited, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		// The app may be down or stuck while the SSH connection, which every
		// app in the box shares, is fine. Only if that is broken too, forget
		// it and let the next attempt open a new one.
		if ctx.Err() == nil && !answers(client) {
			s.dropSSHClient(b.ID)
		}
		return nil, err
	}
	return conn, nil
}

// answers reports whether the other end of an SSH connection still replies.
func answers(client *ssh.Client) bool {
	replied := make(chan error, 1)
	go func() {
		_, _, err := client.SendRequest("keepalive@pouch", true, nil)
		replied <- err
	}()
	select {
	case err := <-replied:
		return err == nil
	case <-time.After(5 * time.Second):
		return false
	}
}

// dialSSHPort connects to the box's SSH server. If the box is not
// running it is started first: whoever gets this far may use the box, and
// connecting to it is using it.
func (s *Server) dialSSHPort(ctx context.Context, b store.Box) (net.Conn, error) {
	// This does nothing to a box that is already running. Trying the port
	// to find out would not do: while a box is stopped, some other
	// program may be listening there.
	if err := s.setRunning(ctx, b, api.Start); err != nil {
		return nil, err
	}
	address, err := s.sshAddress(ctx, b)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	return dialer.DialContext(ctx, "tcp", address)
}

// sshAddress is where the server reaches a box's SSH server. The port can
// change when a box starts, so the answer is not kept.
func (s *Server) sshAddress(ctx context.Context, b store.Box) (string, error) {
	port, err := s.vm.SSHPort(ctx, b.Name)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("127.0.0.1:%d", port), nil
}
