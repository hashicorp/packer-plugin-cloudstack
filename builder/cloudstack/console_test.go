// Copyright IBM Corp. 2016, 2025
// SPDX-License-Identifier: MPL-2.0

package cloudstack

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/apache/cloudstack-go/v2/cloudstack"
	"github.com/hashicorp/packer-plugin-sdk/bootcommand"
	"golang.org/x/net/websocket"
)

// fakeProxyHandshake plays the server side of the RFB handshake the way the
// CloudStack console proxy (ConsoleProxyNoVncClient) does: RFB 3.8, a single
// security type mirrored from the hypervisor, then SecurityResult OK.
func fakeProxyHandshake(rw io.ReadWriter, secType byte) error {
	if _, err := rw.Write([]byte("RFB 003.008\n")); err != nil {
		return err
	}
	ver := make([]byte, 12)
	if _, err := io.ReadFull(rw, ver); err != nil {
		return err
	}
	if string(ver) != "RFB 003.008\n" {
		return fmt.Errorf("unexpected client version %q", ver)
	}
	if _, err := rw.Write([]byte{1, secType}); err != nil {
		return err
	}
	choice := make([]byte, 1)
	if _, err := io.ReadFull(rw, choice); err != nil {
		return err
	}
	if choice[0] != secType {
		return fmt.Errorf("client chose security type %d, want %d", choice[0], secType)
	}
	if _, err := rw.Write([]byte{0, 0, 0, 0}); err != nil {
		return err
	}
	shared := make([]byte, 1)
	if _, err := io.ReadFull(rw, shared); err != nil {
		return err
	}
	name := "i-2-42-VM"
	init := make([]byte, 24)
	binary.BigEndian.PutUint16(init[0:], 1024)
	binary.BigEndian.PutUint16(init[2:], 768)
	binary.BigEndian.PutUint32(init[20:], uint32(len(name)))
	_, err := rw.Write(append(init, name...))
	return err
}

func TestRFBHandshake(t *testing.T) {
	for _, secType := range []byte{1, 2} {
		client, server := net.Pipe()
		errc := make(chan error, 1)
		go func() { errc <- fakeProxyHandshake(server, secType) }()

		c, err := newRFBClient(client, 5*time.Second)
		if err != nil {
			t.Fatalf("security type %d: handshake failed: %s", secType, err)
		}
		if err := <-errc; err != nil {
			t.Fatalf("security type %d: server: %s", secType, err)
		}
		if c.Name != "i-2-42-VM" || c.Width != 1024 || c.Height != 768 {
			t.Errorf("unexpected server init: %s", c)
		}

		go func() { _ = c.KeyEvent(0xff0d, true) }()
		msg := make([]byte, 8)
		if _, err := io.ReadFull(server, msg); err != nil {
			t.Fatal(err)
		}
		if want := []byte{4, 1, 0, 0, 0, 0, 0xff, 0x0d}; string(msg) != string(want) {
			t.Errorf("key event = %v, want %v", msg, want)
		}
		server.Close()
		c.Close()
	}
}

func TestRFBHandshakeRefused(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	go func() {
		_, _ = server.Write([]byte("RFB 003.008\n"))
		_, _ = io.ReadFull(server, make([]byte, 12))
		reason := "too many clients"
		msg := []byte{0, 0, 0, 0, byte(len(reason))}
		_, _ = server.Write(append(msg, reason...))
	}()

	_, err := newRFBClient(client, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "too many clients") {
		t.Fatalf("expected refusal reason, got %v", err)
	}
}

func TestConsoleEndpointWebsocketURL(t *testing.T) {
	ep := &consoleEndpoint{
		URL: "https://10-0-0-5.example.com/resource/noVNC/vnc.html?port=8443&token=abc",
		Websocket: map[string]interface{}{
			"host":  "10-0-0-5.example.com",
			"port":  float64(8443),
			"path":  "websockify",
			"token": "abc_-123",
			"extra": "deadbeef",
		},
	}
	got, err := ep.websocketURL()
	if err != nil {
		t.Fatal(err)
	}
	want := "wss://10-0-0-5.example.com:8443/websockify?token=abc_-123&extra=deadbeef"
	if got != want {
		t.Errorf("got %s, want %s", got, want)
	}

	ep.URL = "http://10.0.0.5/resource/noVNC/vnc.html"
	ep.Websocket["port"] = "8080"
	ep.Websocket["host"] = "10.0.0.5"
	delete(ep.Websocket, "extra")
	if got, _ := ep.websocketURL(); got != "ws://10.0.0.5:8080/websockify?token=abc_-123" {
		t.Errorf("unexpected URL %s", got)
	}

	delete(ep.Websocket, "token")
	if _, err := ep.websocketURL(); err == nil {
		t.Error("expected an error without a token")
	}
}

// TestDialConsole runs the whole path: createConsoleEndpoint against a fake
// management server, websocket to a fake console proxy, RFB handshake, and a
// boot command typed through the SDK's VNC driver.
func TestDialConsole(t *testing.T) {
	keys := make(chan []byte, 64)
	proxyErr := make(chan error, 1)
	var extraSent string

	proxy := httptest.NewServer(websocket.Server{
		Handshake: func(cfg *websocket.Config, r *http.Request) error {
			q := r.URL.Query()
			if q.Get("token") != "secret-token" || q.Get("extra") != extraSent || r.URL.Path != "/websockify" {
				return fmt.Errorf("bad websocket request %s", r.URL)
			}
			cfg.Protocol = []string{"binary"}
			return nil
		},
		Handler: func(ws *websocket.Conn) {
			ws.PayloadType = websocket.BinaryFrame
			if err := fakeProxyHandshake(ws, 2); err != nil {
				proxyErr <- err
				return
			}
			for {
				msg := make([]byte, 8)
				if _, err := io.ReadFull(ws, msg); err != nil {
					close(keys)
					return
				}
				keys <- msg
			}
		},
	})
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	proxyHost, proxyPort, _ := net.SplitHostPort(proxyURL.Host)

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Requests may be sent as GET or POST.
		_ = r.ParseForm()
		q := r.Form
		if q.Get("command") != "createConsoleEndpoint" || q.Get("virtualmachineid") != "vm-1" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		extraSent = q.Get("token")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"createconsoleendpointresponse": map[string]interface{}{
				"consoleendpoint": map[string]interface{}{
					"success": "true",
					"url":     "http://" + proxyURL.Host + "/resource/noVNC/vnc.html",
					"websocket": map[string]interface{}{
						"host":  proxyHost,
						"port":  proxyPort,
						"path":  "websockify",
						"token": "secret-token",
						"extra": q.Get("token"),
					},
				},
			},
		})
	}))
	defer api.Close()

	client := cloudstack.NewAsyncClient(api.URL, "key", "secret", false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := dialConsole(ctx, client, "vm-1", false)
	if err != nil {
		select {
		case perr := <-proxyErr:
			t.Fatalf("dial: %s (proxy: %s)", err, perr)
		default:
			t.Fatalf("dial: %s", err)
		}
	}
	if len(extraSent) != 32 {
		t.Errorf("expected a random extra token, got %q", extraSent)
	}

	seq, err := bootcommand.GenerateExpressionSequence("a<enter>")
	if err != nil {
		t.Fatal(err)
	}
	if err := seq.Do(ctx, bootcommand.NewVNCDriver(conn, time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	conn.Close()

	var got []string
	for msg := range keys {
		got = append(got, fmt.Sprintf("%d:%x", msg[1], binary.BigEndian.Uint32(msg[4:])))
	}
	want := []string{"1:61", "0:61", "1:ff0d", "0:ff0d"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("keys = %v, want %v", got, want)
	}
}
