// Copyright IBM Corp. 2016, 2025
// SPDX-License-Identifier: MPL-2.0

package cloudstack

import (
	"testing"
	"time"
)

func TestNewConfig(t *testing.T) {
	cases := map[string]struct {
		Config  map[string]interface{}
		Nullify string
		Err     bool
	}{
		"no_api_url": {
			Config: map[string]interface{}{
				"disk_size":       "20",
				"source_template": "d31e6af5-94a8-4756-abf3-6493c38db7e5",
			},
			Nullify: "api_url",
			Err:     true,
		},
		"no_api_key": {
			Config: map[string]interface{}{
				"disk_size":       "20",
				"source_template": "d31e6af5-94a8-4756-abf3-6493c38db7e5",
			},
			Nullify: "api_key",
			Err:     true,
		},
		"no_secret_key": {
			Config: map[string]interface{}{
				"disk_size":       "20",
				"source_template": "d31e6af5-94a8-4756-abf3-6493c38db7e5",
			},
			Nullify: "secret_key",
			Err:     true,
		},
		"no_cidr_list": {
			Config: map[string]interface{}{
				"disk_size":       "20",
				"source_template": "d31e6af5-94a8-4756-abf3-6493c38db7e5",
			},
			Nullify: "cidr_list",
			Err:     false,
		},
		"no_cidr_list_with_use_local_ip_address": {
			Config: map[string]interface{}{
				"disk_size":            "20",
				"source_template":      "d31e6af5-94a8-4756-abf3-6493c38db7e5",
				"use_local_ip_address": true,
			},
			Nullify: "cidr_list",
			Err:     false,
		},
		"no_network": {
			Config: map[string]interface{}{
				"disk_size":       "20",
				"source_template": "d31e6af5-94a8-4756-abf3-6493c38db7e5",
			},
			Nullify: "network",
			Err:     true,
		},
		"no_service_offering": {
			Config: map[string]interface{}{
				"disk_size":       "20",
				"source_template": "d31e6af5-94a8-4756-abf3-6493c38db7e5",
			},
			Nullify: "service_offering",
			Err:     true,
		},
		"no_template_os": {
			Config: map[string]interface{}{
				"disk_size":       "20",
				"source_template": "d31e6af5-94a8-4756-abf3-6493c38db7e5",
			},
			Nullify: "template_os",
			Err:     true,
		},
		"no_zone": {
			Config: map[string]interface{}{
				"disk_size":       "20",
				"source_template": "d31e6af5-94a8-4756-abf3-6493c38db7e5",
			},
			Nullify: "zone",
			Err:     true,
		},
		"no_source": {
			Err: true,
		},
		"both_sources": {
			Config: map[string]interface{}{
				"disk_offering":   "f043d193-242f-4941-a847-29408b998711",
				"disk_size":       "20",
				"hypervisor":      "KVM",
				"source_iso":      "fbd904dc-f46c-42e7-a467-f27480c667d5",
				"source_template": "d31e6af5-94a8-4756-abf3-6493c38db7e5",
			},
			Err: true,
		},
		"source_iso_good": {
			Config: map[string]interface{}{
				"disk_offering": "f043d193-242f-4941-a847-29408b998711",
				"hypervisor":    "KVM",
				"source_iso":    "fbd904dc-f46c-42e7-a467-f27480c667d5",
			},
			Err: false,
		},
		"source_iso_without_disk_offering": {
			Config: map[string]interface{}{
				"hypervisor": "KVM",
				"source_iso": "fbd904dc-f46c-42e7-a467-f27480c667d5",
			},
			Err: true,
		},
		"source_iso_without_hypervisor": {
			Config: map[string]interface{}{
				"disk_offering": "f043d193-242f-4941-a847-29408b998711",
				"source_iso":    "fbd904dc-f46c-42e7-a467-f27480c667d5",
			},
			Err: true,
		},
		"source_template_good": {
			Config: map[string]interface{}{
				"disk_size":       "20",
				"source_template": "d31e6af5-94a8-4756-abf3-6493c38db7e5",
			},
			Err: false,
		},
	}

	for desc, tc := range cases {
		raw := testConfig(tc.Config)

		if tc.Nullify != "" {
			raw[tc.Nullify] = nil
		}

		var c Config
		errs := c.Prepare(raw)

		if tc.Err {
			if errs == nil {
				t.Fatalf("%q should error", desc)
			}
		} else {
			if errs != nil {
				t.Fatalf("%q should not error: %s", desc, errs)
			}
		}
	}
}

func TestConfigBootType(t *testing.T) {
	iso := map[string]interface{}{
		"disk_offering": "f043d193-242f-4941-a847-29408b998711",
		"hypervisor":    "KVM",
		"source_iso":    "fbd904dc-f46c-42e7-a467-f27480c667d5",
	}

	cases := map[string]struct {
		BootType, BootMode string
		WantType, WantMode string
		Err                bool
	}{
		"unset":             {},
		"bios":              {BootType: "bios", WantType: "BIOS"},
		"bios_legacy":       {BootType: "BIOS", BootMode: "legacy", WantType: "BIOS", WantMode: "LEGACY"},
		"bios_secure":       {BootType: "BIOS", BootMode: "SECURE", Err: true},
		"uefi_default_mode": {BootType: "uefi", WantType: "UEFI", WantMode: "LEGACY"},
		"uefi_secure":       {BootType: "UEFI", BootMode: "secure", WantType: "UEFI", WantMode: "SECURE"},
		"uefi_bad_mode":     {BootType: "UEFI", BootMode: "FAST", Err: true},
		"bad_type":          {BootType: "EFI", Err: true},
		"mode_without_type": {BootMode: "SECURE", Err: true},
	}

	for desc, tc := range cases {
		raw := testConfig(iso)
		if tc.BootType != "" {
			raw["boot_type"] = tc.BootType
		}
		if tc.BootMode != "" {
			raw["boot_mode"] = tc.BootMode
		}

		var c Config
		err := c.Prepare(raw)
		if tc.Err {
			if err == nil {
				t.Errorf("%s: expected an error", desc)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected error: %s", desc, err)
			continue
		}
		if c.BootType != tc.WantType || c.BootMode != tc.WantMode {
			t.Errorf("%s: got %q/%q, want %q/%q", desc, c.BootType, c.BootMode, tc.WantType, tc.WantMode)
		}
	}
}

func TestConfigBootCommand(t *testing.T) {
	raw := testConfig(map[string]interface{}{
		"disk_offering": "f043d193-242f-4941-a847-29408b998711",
		"hypervisor":    "KVM",
		"source_iso":    "fbd904dc-f46c-42e7-a467-f27480c667d5",
		"boot_command":  []interface{}{"<spacebar><wait>", "http://{{ .HTTPIP }}:{{ .HTTPPort }}/{{ .Name }}<enter>"},
	})

	var c Config
	if err := c.Prepare(raw); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	// The template must survive Prepare so it can be rendered at boot time.
	if c.BootCommand[1] != "http://{{ .HTTPIP }}:{{ .HTTPPort }}/{{ .Name }}<enter>" {
		t.Errorf("boot_command was interpolated too early: %q", c.BootCommand[1])
	}
	if c.BootWait != 10*time.Second {
		t.Errorf("expected default boot_wait of 10s, got %s", c.BootWait)
	}

}

func TestTemplateDetails(t *testing.T) {
	c := &Config{BootType: "UEFI", BootMode: "SECURE", TemplateDetails: map[string]string{"foo": "bar"}}
	d := templateDetails(c)
	if d["UEFI"] != "SECURE" || d["foo"] != "bar" || len(d) != 2 {
		t.Errorf("unexpected details: %v", d)
	}

	c.TemplateDetails["UEFI"] = "LEGACY"
	if d := templateDetails(c); d["UEFI"] != "LEGACY" {
		t.Errorf("user supplied UEFI detail should win, got %v", d)
	}

	if d := templateDetails(&Config{BootType: "BIOS"}); len(d) != 0 {
		t.Errorf("expected no details for BIOS, got %v", d)
	}
}

func testConfig(config map[string]interface{}) map[string]interface{} {
	raw := map[string]interface{}{
		"api_url":          "https://cloudstack.com/client/api",
		"api_key":          "some-api-key",
		"secret_key":       "some-secret-key",
		"ssh_username":     "root",
		"cidr_list":        []interface{}{"0.0.0.0/0"},
		"network":          "c5ed8a14-3f21-4fa9-bd74-bb887fc0ed0d",
		"service_offering": "a29c52b1-a83d-4123-a57d-4548befa47a0",
		"template_os":      "52d54d24-cef1-480b-b963-527703aa4ff9",
		"zone":             "a3b594d9-25e9-47c1-9c03-7a5fc61e3f43",
	}

	for k, v := range config {
		raw[k] = v
	}

	return raw
}

func TestConfigTPM(t *testing.T) {
	cases := map[string]struct {
		Extra map[string]interface{}
		Err   bool
	}{
		"tpm_kvm_bios":           {Extra: map[string]interface{}{"tpm": true}},
		"tpm_kvm_uefi_full":      {Extra: map[string]interface{}{"tpm": true, "boot_type": "UEFI", "tpm_model": "TPM-CRB", "tpm_version": "2.0"}},
		"tpm_tis_12":             {Extra: map[string]interface{}{"tpm": true, "tpm_model": "tpm-tis", "tpm_version": "1.2"}},
		"tpm_crb_12":             {Extra: map[string]interface{}{"tpm": true, "tpm_model": "tpm-crb", "tpm_version": "1.2"}, Err: true},
		"bad_model":              {Extra: map[string]interface{}{"tpm": true, "tpm_model": "tpm-spapr"}, Err: true},
		"bad_version":            {Extra: map[string]interface{}{"tpm": true, "tpm_version": "3"}, Err: true},
		"model_without_tpm":      {Extra: map[string]interface{}{"tpm_model": "tpm-tis"}, Err: true},
		"vmware_without_uefi":    {Extra: map[string]interface{}{"tpm": true, "hypervisor": "VMware"}, Err: true},
		"vmware_with_uefi":       {Extra: map[string]interface{}{"tpm": true, "hypervisor": "VMware", "boot_type": "UEFI"}},
		"xenserver_without_uefi": {Extra: map[string]interface{}{"tpm": true, "hypervisor": "XenServer"}, Err: true},
	}

	for desc, tc := range cases {
		cfg := map[string]interface{}{
			"disk_offering": "f043d193-242f-4941-a847-29408b998711",
			"hypervisor":    "KVM",
			"source_iso":    "fbd904dc-f46c-42e7-a467-f27480c667d5",
		}
		for k, v := range tc.Extra {
			cfg[k] = v
		}

		var c Config
		err := c.Prepare(testConfig(cfg))
		if tc.Err && err == nil {
			t.Errorf("%s: expected an error", desc)
		}
		if !tc.Err && err != nil {
			t.Errorf("%s: unexpected error: %s", desc, err)
		}
	}
}

func TestTPMDetails(t *testing.T) {
	c := &Config{
		BootType:        "UEFI",
		BootMode:        "SECURE",
		TPM:             true,
		TPMModel:        "tpm-crb",
		TPMVersion:      "2.0",
		InstanceDetails: map[string]string{"nicAdapter": "e1000"},
	}

	want := map[string]string{
		"virtual.tpm.enabled": "true",
		"virtual.tpm.model":   "tpm-crb",
		"virtual.tpm.version": "2.0",
		"nicAdapter":          "e1000",
	}
	got := instanceDetails(c)
	if len(got) != len(want) {
		t.Fatalf("instance details = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("instance detail %s = %q, want %q", k, got[k], v)
		}
	}

	td := templateDetails(c)
	if td["virtual.tpm.enabled"] != "true" || td["virtual.tpm.model"] != "tpm-crb" || td["UEFI"] != "SECURE" {
		t.Errorf("unexpected template details: %v", td)
	}
	if _, ok := td["nicAdapter"]; ok {
		t.Errorf("instance_details must not leak into template details: %v", td)
	}

	// Explicit instance_details win over the generated ones.
	c.InstanceDetails["virtual.tpm.version"] = "1.2"
	if got := instanceDetails(c); got["virtual.tpm.version"] != "1.2" {
		t.Errorf("instance_details should override, got %v", got)
	}

	if d := instanceDetails(&Config{}); len(d) != 0 {
		t.Errorf("expected no details without tpm, got %v", d)
	}
}

func TestConfigEjectISOOnPoweroff(t *testing.T) {
	iso := map[string]interface{}{
		"disk_offering":         "f043d193-242f-4941-a847-29408b998711",
		"hypervisor":            "KVM",
		"source_iso":            "fbd904dc-f46c-42e7-a467-f27480c667d5",
		"eject_iso_on_poweroff": true,
	}

	var c Config
	if err := c.Prepare(testConfig(iso)); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if c.PoweroffTimeout != 2*time.Hour {
		t.Errorf("expected default poweroff_timeout of 2h, got %s", c.PoweroffTimeout)
	}

	raw := testConfig(iso)
	raw["eject_iso"] = true
	if err := (&Config{}).Prepare(raw); err == nil {
		t.Error("expected an error combining eject_iso and eject_iso_on_poweroff")
	}

	raw = testConfig(map[string]interface{}{
		"source_template":       "d31e6af5-94a8-4756-abf3-6493c38db7e5",
		"eject_iso_on_poweroff": true,
	})
	if err := (&Config{}).Prepare(raw); err == nil {
		t.Error("expected an error using eject_iso_on_poweroff without source_iso")
	}
}

func TestConfigHTTP(t *testing.T) {
	base := map[string]interface{}{
		"source_template": "d31e6af5-94a8-4756-abf3-6493c38db7e5",
		"user_data":       "#cloud-config\nurl: http://{{ .HTTPIP }}:{{ .HTTPPort }}/ks.cfg",
	}

	var c Config
	if err := c.Prepare(testConfig(base)); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	// Without these defaults the HTTP server listened on port 0 and
	// {{ .HTTPPort }} rendered as 0.
	if c.HTTPPortMin != 8000 || c.HTTPPortMax != 9000 {
		t.Errorf("http port range = %d-%d, want 8000-9000", c.HTTPPortMin, c.HTTPPortMax)
	}
	if c.UserData != base["user_data"] {
		t.Errorf("user_data was interpolated too early: %q", c.UserData)
	}

	raw := testConfig(base)
	raw["http_ip"] = "not-an-ip"
	if err := (&Config{}).Prepare(raw); err == nil {
		t.Error("expected an error for an invalid http_ip")
	}

	raw = testConfig(base)
	raw["http_ip"] = "203.0.113.10"
	c = Config{}
	if err := c.Prepare(raw); err != nil || c.HTTPIP != "203.0.113.10" {
		t.Errorf("http_ip: %q, %v", c.HTTPIP, err)
	}
}

func TestConfigTemporaryKeypair(t *testing.T) {
	base := map[string]interface{}{"source_template": "d31e6af5-94a8-4756-abf3-6493c38db7e5"}

	cases := map[string]struct {
		Extra   map[string]interface{}
		WantTmp bool
	}{
		"ssh_default":  {WantTmp: true},
		"ssh_explicit": {Extra: map[string]interface{}{"communicator": "ssh"}, WantTmp: true},
		"ssh_password": {Extra: map[string]interface{}{"ssh_password": "secret"}},
		"winrm":        {Extra: map[string]interface{}{"communicator": "winrm", "winrm_username": "packer", "winrm_password": "x"}},
		"none":         {Extra: map[string]interface{}{"communicator": "none"}},
	}

	for desc, tc := range cases {
		raw := testConfig(base)
		if tc.Extra != nil && tc.Extra["communicator"] != nil && tc.Extra["communicator"] != "ssh" {
			delete(raw, "ssh_username")
		}
		for k, v := range tc.Extra {
			raw[k] = v
		}

		var c Config
		if err := c.Prepare(raw); err != nil {
			t.Errorf("%s: unexpected error: %s", desc, err)
			continue
		}
		if got := c.Comm.SSHTemporaryKeyPairName != ""; got != tc.WantTmp {
			t.Errorf("%s: temporary keypair = %q, want one: %v", desc, c.Comm.SSHTemporaryKeyPairName, tc.WantTmp)
		}
	}
}
