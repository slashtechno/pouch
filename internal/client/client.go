// Package client talks to a pouch server's HTTP API. It is written by
// hand: each method is one request, using the types in internal/api.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/coder/websocket"

	"github.com/slashtechno/pouch/internal/api"
)

// ErrUnreachable is returned when no server answered at all.
var ErrUnreachable = errors.New("could not reach the pouch server")

// ErrLost is returned when a long operation's connection broke, so how the
// operation went is not known.
var ErrLost = errors.New("the connection to the server was lost before it finished")

type Client struct {
	Server string // for example https://pouch.example.dev
	Token  string
}

func (c *Client) unreachable(cause error) error {
	// Go wraps the reason in the request's method and address, which the
	// person did not type. The innermost error is the reason itself, such
	// as "connection refused".
	for errors.Unwrap(cause) != nil {
		cause = errors.Unwrap(cause)
	}
	return fmt.Errorf("%w at %s (%v)", ErrUnreachable, c.Server, cause)
}

// request sends one API request. A reply of 400 or above comes back as an
// error carrying the server's explanation.
func (c *Client) request(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.Server+"/api"+path, body)
	if err != nil {
		return nil, err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err() // cancelled, for example with Ctrl-C
		}
		return nil, c.unreachable(err)
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		return nil, readError(resp)
	}
	return resp, nil
}

// readError reads the server's explanation, sent as {"error": "..."}.
func readError(resp *http.Response) error {
	var reply struct {
		Error string `json:"error"`
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if json.Unmarshal(data, &reply) != nil || reply.Error == "" {
		return fmt.Errorf("the server answered %s", resp.Status)
	}
	return errors.New(reply.Error)
}

// call sends a JSON request and decodes a JSON reply. in and out may be
// nil.
func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	contentType := ""
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, contentType = bytes.NewReader(data), "application/json"
	}
	resp, err := c.request(ctx, method, path, body, contentType)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// ---- signing in ----

// Status works without a token. It is how the CLI checks that a server is
// there.
func (c *Client) Status(ctx context.Context) (api.Status, error) {
	var out api.Status
	err := c.call(ctx, "GET", "/status", nil, &out)
	return out, err
}

// LoginStart begins signing this computer in. The person approves the
// returned code in a browser; LoginFinish then collects the token.
func (c *Client) LoginStart(ctx context.Context, label string) (api.LoginStart, error) {
	var out api.LoginStart
	err := c.call(ctx, "POST", "/login/start", api.LoginStartRequest{Label: label}, &out)
	return out, err
}

func (c *Client) LoginFinish(ctx context.Context, secret string) (api.LoginFinish, error) {
	var out api.LoginFinish
	err := c.call(ctx, "POST", "/login/finish", api.LoginFinishRequest{Secret: secret}, &out)
	return out, err
}

func (c *Client) Logout(ctx context.Context) error {
	return c.call(ctx, "POST", "/logout", nil, nil)
}

func (c *Client) Me(ctx context.Context) (api.Info, error) {
	var out api.Info
	err := c.call(ctx, "GET", "/me", nil, &out)
	return out, err
}

func (c *Client) AddSSHKey(ctx context.Context, publicKey string) error {
	return c.call(ctx, "POST", "/ssh-keys", api.SSHKeyRequest{Key: publicKey}, nil)
}

// ---- boxes ----

func (c *Client) Boxes(ctx context.Context) ([]api.Box, error) {
	var out []api.Box
	err := c.call(ctx, "GET", "/boxes", nil, &out)
	return out, err
}

// Image says whether the image new boxes start from has been built.
func (c *Client) Image(ctx context.Context) (api.Image, error) {
	var out api.Image
	err := c.call(ctx, "GET", "/image", nil, &out)
	return out, err
}

// BuildImage builds that image, or waits for a build already going on.
func (c *Client) BuildImage(ctx context.Context) error {
	ws, err := c.stream(ctx, "/image/build")
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	return result(ctx, ws, io.Discard)
}

func (c *Client) NewBox(ctx context.Context, name string) error {
	ws, err := c.stream(ctx, "/boxes/"+url.PathEscape(name)+"/new")
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	return result(ctx, ws, io.Discard)
}

func (c *Client) Box(ctx context.Context, name string) (api.Box, error) {
	var out api.Box
	err := c.call(ctx, "GET", "/boxes/"+url.PathEscape(name), nil, &out)
	return out, err
}

func (c *Client) DeleteBox(ctx context.Context, name string) error {
	return c.call(ctx, "DELETE", "/boxes/"+url.PathEscape(name), nil, nil)
}

// BoxAction runs api.Start, api.Stop or api.Restart on a box.
func (c *Client) BoxAction(ctx context.Context, name, action string) (api.Box, error) {
	var out api.Box
	err := c.call(ctx, "POST", "/boxes/"+url.PathEscape(name)+"/"+action, nil, &out)
	return out, err
}

// CopyBox makes a new box from a copy of another.
func (c *Client) CopyBox(ctx context.Context, source, name string) error {
	ws, err := c.stream(ctx, "/boxes/"+url.PathEscape(source)+"/copy?to="+url.QueryEscape(name))
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	return result(ctx, ws, io.Discard)
}

// Backup downloads a box's disk as an archive, into archive.
func (c *Client) Backup(ctx context.Context, name string, archive io.Writer) error {
	ws, err := c.stream(ctx, "/boxes/"+url.PathEscape(name)+"/backup")
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	return result(ctx, ws, archive)
}

// Restore uploads an archive made by Backup as a new box.
func (c *Client) Restore(ctx context.Context, name string, archive io.Reader) error {
	ws, err := c.stream(ctx, "/boxes/"+url.PathEscape(name)+"/restore")
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	// Send while listening, because the server may refuse part-way (the
	// backup is too large, its disk is full) and say why.
	sending, stopSending := context.WithCancel(ctx)
	defer stopSending()
	go func() {
		err := api.SendArchive(sending, ws, archive)
		if err == nil {
			err = ws.Write(sending, websocket.MessageText, []byte("complete"))
		}
		if err != nil {
			ws.CloseNow() // so that result, below, stops waiting
		}
	}()
	return result(ctx, ws, io.Discard)
}

// Tunnel opens a connection to a box's SSH server through the pouch
// server.
func (c *Client) Tunnel(ctx context.Context, name string) (net.Conn, error) {
	ws, err := c.stream(ctx, "/boxes/"+url.PathEscape(name)+"/ssh")
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(-1) // SSH decides its own packet sizes
	return websocket.NetConn(ctx, ws, websocket.MessageBinary), nil
}

// stream opens a WebSocket to the server: for SSH, and for the long
// operations described in internal/api/stream.go.
func (c *Client) stream(ctx context.Context, path string) (*websocket.Conn, error) {
	// http://… becomes ws://… and https://… becomes wss://…
	address := "ws" + strings.TrimPrefix(c.Server, "http") + "/api" + path
	header := http.Header{"Authorization": {"Bearer " + c.Token}}
	ws, resp, err := websocket.Dial(ctx, address, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		if resp != nil && resp.StatusCode >= 400 {
			return nil, readError(resp)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err() // cancelled, for example with Ctrl-C
		}
		return nil, c.unreachable(err)
	}
	return ws, nil
}

// result waits for the server to say how a long operation went. Any
// archive it sends first is written to archive.
func result(ctx context.Context, ws *websocket.Conn, archive io.Writer) error {
	last, err := api.ReceiveArchive(ctx, ws, archive)
	var writing api.WriteError
	if errors.As(err, &writing) {
		return fmt.Errorf("could not write the backup: %w", err)
	}
	if err != nil {
		return lost(ctx, err)
	}
	var reply api.StreamResult
	if err := json.Unmarshal(last, &reply); err != nil {
		return fmt.Errorf("the server's answer was not understood: %w", err)
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	return nil
}

// ---- apps ----

func (c *Client) Apps(ctx context.Context) ([]api.App, error) {
	var out []api.App
	err := c.call(ctx, "GET", "/apps", nil, &out)
	return out, err
}

func (c *Client) Expose(ctx context.Context, hostname string, req api.ExposeRequest) (api.App, error) {
	var out api.App
	err := c.call(ctx, "PUT", "/apps/"+url.PathEscape(hostname), req, &out)
	return out, err
}

func (c *Client) Unexpose(ctx context.Context, hostname string) error {
	return c.call(ctx, "DELETE", "/apps/"+url.PathEscape(hostname), nil, nil)
}

// ---- users ----

func (c *Client) Users(ctx context.Context) ([]api.User, error) {
	var out []api.User
	err := c.call(ctx, "GET", "/users", nil, &out)
	return out, err
}

func (c *Client) NewUser(ctx context.Context, name, role string) (api.InviteLink, error) {
	var out api.InviteLink
	err := c.call(ctx, "POST", "/users", api.NewUserRequest{Name: name, Role: role}, &out)
	return out, err
}

// ResetUser signs a user out everywhere. On a server with passwords the
// answer has a link where they choose a new one.
func (c *Client) ResetUser(ctx context.Context, name string) (api.InviteLink, error) {
	var out api.InviteLink
	err := c.call(ctx, "POST", "/users/"+url.PathEscape(name)+"/reset", nil, &out)
	return out, err
}

func (c *Client) DeleteUser(ctx context.Context, name string) error {
	return c.call(ctx, "DELETE", "/users/"+url.PathEscape(name), nil, nil)
}

// lost explains a stream that ended early.
func lost(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err() // cancelled, for example with Ctrl-C
	}
	return fmt.Errorf("%w (%v)", ErrLost, err)
}
