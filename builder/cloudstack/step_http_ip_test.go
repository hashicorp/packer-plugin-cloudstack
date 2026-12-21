// Copyright IBM Corp. 2016, 2025
// SPDX-License-Identifier: MPL-2.0

package cloudstack

import (
	"context"
	"net"
	"testing"

	"github.com/hashicorp/packer-plugin-sdk/multistep"
)

func TestHTTPIP(t *testing.T) {
	// An explicit http_ip always wins.
	ip, err := httpIP(&Config{HTTPIP: "203.0.113.10", APIURL: "https://192.0.2.1/client/api"})
	if err != nil || ip != "203.0.113.10" {
		t.Errorf("http_ip: got %q, %v", ip, err)
	}

	// A specific bind address is what instances must connect to.
	cfg := &Config{APIURL: "https://192.0.2.1/client/api"}
	cfg.HTTPAddress = "198.51.100.7"
	if ip, err := httpIP(cfg); err != nil || ip != "198.51.100.7" {
		t.Errorf("http_bind_address: got %q, %v", ip, err)
	}

	// http_interface uses that interface's address.
	cfg = &Config{}
	cfg.HTTPInterface = loopbackInterface(t)
	if ip, err := httpIP(cfg); err != nil || ip != "127.0.0.1" {
		t.Errorf("http_interface: got %q, %v", ip, err)
	}

	// Otherwise the address on the route to the API is used.
	want, err := routeIP("https://192.0.2.1/client/api")
	if err != nil {
		t.Skipf("no route to a test address on this host: %s", err)
	}
	cfg = &Config{APIURL: "https://192.0.2.1/client/api"}
	cfg.HTTPAddress = "0.0.0.0"
	if ip, err := httpIP(cfg); err != nil || ip != want {
		t.Errorf("route: got %q, want %q (%v)", ip, want, err)
	}
	if net.ParseIP(want).IsLoopback() {
		t.Errorf("route IP must not be loopback: %s", want)
	}
}

func TestRouteIPRejectsLoopback(t *testing.T) {
	if ip, err := routeIP("http://127.0.0.1:8080/client/api"); err == nil {
		t.Errorf("expected loopback to be rejected, got %s", ip)
	}
	if _, err := routeIP("not a url"); err == nil {
		t.Error("expected an error for a URL without a host")
	}
}

func TestStepHTTPIP(t *testing.T) {
	config := &Config{HTTPIP: "203.0.113.10"}
	state := testCDState(nil, config)
	state.Put("http_port", 8123)

	if action := (&stepHTTPIP{}).Run(context.Background(), state); action != multistep.ActionContinue {
		t.Fatalf("step failed: %v", state.Get("error"))
	}
	if ip, _ := state.Get("http_ip").(string); ip != "203.0.113.10" {
		t.Errorf("http_ip = %q", ip)
	}

	// Without a usable address it is only fatal when the HTTP server runs.
	config = &Config{}
	config.HTTPInterface = "does-not-exist0"
	state = testCDState(nil, config)
	state.Put("http_port", 0)
	if action := (&stepHTTPIP{}).Run(context.Background(), state); action != multistep.ActionContinue {
		t.Error("expected to continue without an HTTP server")
	}
	state.Put("http_port", 8123)
	if action := (&stepHTTPIP{}).Run(context.Background(), state); action != multistep.ActionHalt {
		t.Error("expected to halt when the HTTP server needs an address")
	}
}

func loopbackInterface(t *testing.T) string {
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 {
			return iface.Name
		}
	}
	t.Skip("no loopback interface")
	return ""
}
