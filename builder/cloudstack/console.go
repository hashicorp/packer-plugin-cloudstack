// Copyright IBM Corp. 2016, 2025
// SPDX-License-Identifier: MPL-2.0

package cloudstack

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apache/cloudstack-go/v2/cloudstack"
	"golang.org/x/net/websocket"
)

// consoleEndpoint is the part of the createConsoleEndpoint result
// (CloudStack 4.18+) needed to connect to the console.
type consoleEndpoint struct {
	URL       string
	Websocket map[string]interface{}
}

// wsField returns a websocket field as a string, whatever its JSON type.
func (e *consoleEndpoint) wsField(key string) string {
	switch v := e.Websocket[key].(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

// websocketURL builds the URL the noVNC client of the CloudStack console
// proxy connects to: <scheme>://<host>:<port>/<path>?token=<token>[&extra=..].
func (e *consoleEndpoint) websocketURL() (string, error) {
	host, port, path, token := e.wsField("host"), e.wsField("port"), e.wsField("path"), e.wsField("token")
	if host == "" || port == "" || token == "" {
		return "", fmt.Errorf("console endpoint returned an incomplete websocket description (host=%q port=%q)", host, port)
	}
	if path == "" {
		path = "websockify"
	}

	scheme := "ws"
	if strings.HasPrefix(strings.ToLower(e.URL), "https") {
		scheme = "wss"
	}

	// The token is passed exactly as the management server issued it, like
	// the noVNC client bundled with CloudStack does.
	u := fmt.Sprintf("%s://%s/%s?token=%s",
		scheme, net.JoinHostPort(host, port), strings.TrimPrefix(path, "/"), token)
	if extra := e.wsField("extra"); extra != "" {
		u += "&extra=" + url.QueryEscape(extra)
	}
	return u, nil
}

// createConsoleEndpoint asks the management server for a one-time console
// endpoint for the given instance. The extra token, if non-empty, must be
// presented again when connecting.
func createConsoleEndpoint(client *cloudstack.CloudStackClient, instanceID, extraToken string) (*consoleEndpoint, error) {
	p := client.ConsoleEndpoint.NewCreateConsoleEndpointParams(instanceID)
	if extraToken != "" {
		p.SetToken(extraToken)
	}

	resp, err := client.ConsoleEndpoint.CreateConsoleEndpoint(p)
	if err != nil {
		return nil, fmt.Errorf("createConsoleEndpoint failed (requires CloudStack 4.18 or later): %s", err)
	}
	if !resp.Success {
		return nil, fmt.Errorf("createConsoleEndpoint was unsuccessful: %s", resp.Details)
	}
	return &consoleEndpoint{URL: resp.Url, Websocket: resp.Websocket}, nil
}

// dialConsole opens a VNC session to the instance console through the
// CloudStack console proxy and completes the RFB handshake.
func dialConsole(ctx context.Context, client *cloudstack.CloudStackClient, instanceID string, insecure bool) (*rfbClient, error) {
	extra := make([]byte, 16)
	if _, err := rand.Read(extra); err != nil {
		return nil, err
	}

	ep, err := createConsoleEndpoint(client, instanceID, hex.EncodeToString(extra))
	if err != nil {
		return nil, err
	}

	wsURL, err := ep.websocketURL()
	if err != nil {
		return nil, err
	}

	location, err := url.Parse(wsURL)
	if err != nil {
		return nil, err
	}
	originScheme := "http"
	if location.Scheme == "wss" {
		originScheme = "https"
	}

	cfg, err := websocket.NewConfig(wsURL, originScheme+"://"+location.Host)
	if err != nil {
		return nil, err
	}
	cfg.Protocol = []string{"binary"}
	cfg.TlsConfig = &tls.Config{
		InsecureSkipVerify: insecure, // #nosec G402 -- opt-in via ssl_no_verify
		ServerName:         location.Hostname(),
	}
	cfg.Dialer = &net.Dialer{Timeout: 30 * time.Second}

	ws, err := cfg.DialContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("error connecting to console proxy at %s://%s: %s",
			location.Scheme, location.Host, err)
	}
	ws.PayloadType = websocket.BinaryFrame

	c, err := newRFBClient(ws, 30*time.Second)
	if err != nil {
		ws.Close()
		return nil, fmt.Errorf("VNC handshake with console proxy failed: %s\n\n"+
			"Unless consoleproxy.kvm.multiple.viewers.enabled is true (KVM, newer "+
			"CloudStack releases), the console proxy allows one viewer per "+
			"instance: close any console (e.g. the CloudStack UI's) open on this "+
			"instance.", err)
	}
	return c, nil
}

// rfbClient is a minimal RFB (VNC) client that can only send key events,
// which is all that is needed to type a boot command. It implements
// bootcommand.VNCKeyEvent.
type rfbClient struct {
	conn       net.Conn
	mu         sync.Mutex
	Name       string
	Width      uint16
	Height     uint16
	readerDone chan struct{}
}

// newRFBClient performs the RFB handshake on conn. Only the "None" security
// type is handled by the client itself; the CloudStack console proxy
// authenticates against the hypervisor's VNC server on our behalf and then
// reports success, whatever type it advertised.
func newRFBClient(conn net.Conn, timeout time.Duration) (*rfbClient, error) {
	if timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(timeout))
	}

	// ProtocolVersion
	ver := make([]byte, 12)
	if _, err := io.ReadFull(conn, ver); err != nil {
		return nil, fmt.Errorf("reading protocol version: %s", err)
	}
	var major, minor int
	if _, err := fmt.Sscanf(string(ver), "RFB %03d.%03d\n", &major, &minor); err != nil || major != 3 {
		return nil, fmt.Errorf("unsupported protocol version %q", string(ver))
	}
	switch {
	case minor >= 8:
		minor = 8
	case minor == 7:
	default:
		minor = 3
	}
	if _, err := fmt.Fprintf(conn, "RFB 003.%03d\n", minor); err != nil {
		return nil, err
	}

	// Security
	var secType uint32
	if minor == 3 {
		if err := binary.Read(conn, binary.BigEndian, &secType); err != nil {
			return nil, fmt.Errorf("reading security type: %s", err)
		}
		if secType == 0 {
			return nil, readFailureReason(conn)
		}
	} else {
		var n uint8
		if err := binary.Read(conn, binary.BigEndian, &n); err != nil {
			return nil, fmt.Errorf("reading security types: %s", err)
		}
		if n == 0 {
			return nil, readFailureReason(conn)
		}
		types := make([]byte, n)
		if _, err := io.ReadFull(conn, types); err != nil {
			return nil, fmt.Errorf("reading security types: %s", err)
		}
		// Prefer None, otherwise take what is offered: the console proxy
		// offers exactly one type and handles authentication itself.
		chosen := types[0]
		for _, t := range types {
			if t == 1 {
				chosen = t
				break
			}
		}
		secType = uint32(chosen)
		if _, err := conn.Write([]byte{chosen}); err != nil {
			return nil, err
		}
	}

	// SecurityResult: sent for every type in 3.8, and for non-None types in
	// 3.3/3.7.
	if minor == 8 || secType != 1 {
		var result uint32
		if err := binary.Read(conn, binary.BigEndian, &result); err != nil {
			return nil, fmt.Errorf("reading security result: %s", err)
		}
		if result != 0 {
			if minor == 8 {
				return nil, readFailureReason(conn)
			}
			return nil, errors.New("authentication failed")
		}
	}

	// ClientInit: request a shared session so other viewers stay connected.
	if _, err := conn.Write([]byte{1}); err != nil {
		return nil, err
	}

	// ServerInit: width, height, 16-byte pixel format, name.
	hdr := make([]byte, 24)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		return nil, fmt.Errorf("reading server init: %s", err)
	}
	nameLen := binary.BigEndian.Uint32(hdr[20:24])
	if nameLen > 1<<16 {
		return nil, fmt.Errorf("server name too long (%d bytes)", nameLen)
	}
	name := make([]byte, nameLen)
	if _, err := io.ReadFull(conn, name); err != nil {
		return nil, fmt.Errorf("reading server name: %s", err)
	}

	_ = conn.SetDeadline(time.Time{})

	c := &rfbClient{
		conn:       conn,
		Name:       string(name),
		Width:      binary.BigEndian.Uint16(hdr[0:2]),
		Height:     binary.BigEndian.Uint16(hdr[2:4]),
		readerDone: make(chan struct{}),
	}

	// Discard anything the server sends (bells, clipboard, ...) so its
	// buffers never fill up and block our key events.
	go func() {
		defer close(c.readerDone)
		_, _ = io.Copy(io.Discard, conn)
	}()

	return c, nil
}

func readFailureReason(r io.Reader) error {
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil || n > 1<<16 {
		return errors.New("server refused the connection")
	}
	reason := make([]byte, n)
	if _, err := io.ReadFull(r, reason); err != nil {
		return errors.New("server refused the connection")
	}
	return fmt.Errorf("server refused the connection: %s", string(reason))
}

// KeyEvent sends an RFB KeyEvent message for the given X11 keysym.
func (c *rfbClient) KeyEvent(keysym uint32, down bool) error {
	msg := make([]byte, 8)
	msg[0] = 4 // KeyEvent
	if down {
		msg[1] = 1
	}
	binary.BigEndian.PutUint32(msg[4:], keysym)

	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.conn.Write(msg)
	return err
}

// Close closes the console session.
func (c *rfbClient) Close() error {
	err := c.conn.Close()
	select {
	case <-c.readerDone:
	case <-time.After(5 * time.Second):
	}
	return err
}

// String describes the session, for logging.
func (c *rfbClient) String() string {
	return c.Name + " (" + strconv.Itoa(int(c.Width)) + "x" + strconv.Itoa(int(c.Height)) + ")"
}
