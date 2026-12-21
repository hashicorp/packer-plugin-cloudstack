// Copyright IBM Corp. 2016, 2025
// SPDX-License-Identifier: MPL-2.0

package cloudstack

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"

	"github.com/hashicorp/packer-plugin-sdk/multistep"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"
)

// stepHTTPIP determines the address instances use to reach Packer's HTTP
// server and stores it as "http_ip", for user_data, boot_command and
// provisioners ({{ .HTTPIP }}, build.PackerHTTPIP).
type stepHTTPIP struct{}

func (s *stepHTTPIP) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	config := state.Get("config").(*Config)
	ui := state.Get("ui").(packersdk.Ui)
	httpPort, _ := state.Get("http_port").(int)

	ip, err := httpIP(config)
	if err != nil {
		// Only fatal when the HTTP server is actually used.
		if httpPort > 0 {
			err := fmt.Errorf("Failed to determine the HTTP server IP, set http_ip: %s", err)
			state.Put("error", err)
			ui.Error(err.Error())
			return multistep.ActionHalt
		}
		log.Printf("[DEBUG] Could not determine HTTP IP: %s", err)
		return multistep.ActionContinue
	}

	state.Put("http_ip", ip)
	if httpPort > 0 {
		ui.Message(fmt.Sprintf("HTTP server address: http://%s", net.JoinHostPort(ip, fmt.Sprint(httpPort))))
	}
	return multistep.ActionContinue
}

func (s *stepHTTPIP) Cleanup(multistep.StateBag) {}

// httpIP returns, in order of preference: http_ip, the IPv4 address of
// http_interface, a specific http_bind_address, or the local address used to
// reach the CloudStack API (the interface facing the cloud, rather than e.g.
// a docker or libvirt bridge).
func httpIP(config *Config) (string, error) {
	if config.HTTPIP != "" {
		return config.HTTPIP, nil
	}

	if config.HTTPInterface != "" {
		return interfaceIPv4(config.HTTPInterface)
	}

	if addr := net.ParseIP(config.HTTPAddress); addr != nil && !addr.IsUnspecified() {
		return addr.String(), nil
	}

	if ip, err := routeIP(config.APIURL); err == nil {
		return ip, nil
	} else {
		log.Printf("[DEBUG] Could not determine the route to the CloudStack API: %s", err)
	}

	return hostIP()
}

// routeIP returns the local IPv4 address the host uses to reach the API
// endpoint. Dialing UDP sends no packets; it only selects a route.
func routeIP(apiURL string) (string, error) {
	u, err := url.Parse(apiURL)
	if err != nil {
		return "", err
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("no host in %q", apiURL)
	}

	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}

	conn, err := net.Dial("udp4", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return "", err
	}
	defer conn.Close()

	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr.IP.IsLoopback() || addr.IP.IsUnspecified() {
		return "", errors.New("no usable local address")
	}
	return addr.IP.String(), nil
}

// interfaceIPv4 returns the first IPv4 address of the named interface.
func interfaceIPv4(name string) (string, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return "", err
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return "", err
	}
	for _, addr := range addrs {
		if ipnet, ok := addr.(*net.IPNet); ok && ipnet.IP.To4() != nil {
			return ipnet.IP.String(), nil
		}
	}
	return "", fmt.Errorf("interface %s has no IPv4 address", name)
}
