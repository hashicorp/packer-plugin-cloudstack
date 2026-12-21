// Copyright IBM Corp. 2016, 2025
// SPDX-License-Identifier: MPL-2.0

package cloudstack

import (
	"reflect"
	"strings"
	"testing"
)

// The details CloudStack copied into the template of the Windows 11 lab build.
var labTemplateDetails = map[string]string{
	"UEFI":                               "SECURE",
	"Message.ReservedCapacityFreed.Flag": "false",
	"SSH.PublicKey":                      "ssh-rsa AAAAB3Nza... ",
	"virtual.tpm.version":                "2.0",
	"rootdisksize":                       "64",
	"virtual.tpm.enabled":                "true",
	"virtual.tpm.model":                  "tpm-crb",
	"nicAdapter":                         "e1000",
	"SSH.KeyPairNames":                   "packer_6b29130f-7a0b-08b8-489c-893b7604e185",
	"rootDiskController":                 "sata",
}

func TestTemplateDetailsWithoutBuildOnly(t *testing.T) {
	kept, removed := templateDetailsWithoutBuildOnly(labTemplateDetails, nil)
	if !removed {
		t.Fatal("expected build-only details to be removed")
	}
	want := map[string]string{
		"UEFI":                "SECURE",
		"virtual.tpm.version": "2.0",
		"rootdisksize":        "64",
		"virtual.tpm.enabled": "true",
		"virtual.tpm.model":   "tpm-crb",
		"nicAdapter":          "e1000",
		"rootDiskController":  "sata",
	}
	if !reflect.DeepEqual(kept, want) {
		t.Errorf("kept = %v\nwant %v", kept, want)
	}
	if len(labTemplateDetails) != 10 {
		t.Error("the input map must not be modified")
	}

	// Explicit template_details win.
	kept, _ = templateDetailsWithoutBuildOnly(labTemplateDetails, map[string]string{"SSH.PublicKey": "x"})
	if _, ok := kept["SSH.PublicKey"]; !ok {
		t.Error("an explicit template_details key must be kept")
	}

	// Nothing to remove.
	if _, removed := templateDetailsWithoutBuildOnly(map[string]string{"UEFI": "LEGACY"}, nil); removed {
		t.Error("expected nothing to be removed")
	}
}

func TestRemoveBuildOnlyDetails(t *testing.T) {
	f := newFakeCloudStack(t)
	config := &Config{}

	if err := removeBuildOnlyDetails(f.client(), config, "tmpl-1", labTemplateDetails); err != nil {
		t.Fatal(err)
	}

	var updates []stringMap
	for _, p := range f.history {
		if p["command"] == "updateTemplate" {
			updates = append(updates, p)
		}
	}
	if len(updates) != 2 {
		t.Fatalf("expected 2 updateTemplate calls (cleanup, restore), got %d", len(updates))
	}
	if updates[0]["cleanupdetails"] != "true" || updates[0]["id"] != "tmpl-1" {
		t.Errorf("first call should clean up details: %v", updates[0])
	}

	restored := map[string]bool{}
	for k, v := range updates[1] {
		if strings.HasPrefix(k, "details[") {
			restored[v] = true
		}
	}
	for _, want := range []string{"SECURE", "tpm-crb", "e1000", "sata"} {
		if !restored[want] {
			t.Errorf("restore call is missing detail value %q: %v", want, updates[1])
		}
	}
	for k, v := range updates[1] {
		if strings.Contains(k, "SSH.") || strings.HasPrefix(v, "ssh-rsa") || strings.HasPrefix(v, "packer_") {
			t.Errorf("restore call must not contain SSH details: %s=%s", k, v)
		}
	}
}

func TestRemoveBuildOnlyDetailsLooksUpDetails(t *testing.T) {
	f := newFakeCloudStack(t)
	if err := removeBuildOnlyDetails(f.client(), &Config{}, "tmpl-1", nil); err != nil {
		t.Fatal(err)
	}
	if !f.called("listTemplates") {
		t.Error("expected the details to be looked up")
	}
	if !f.called("updateTemplate") {
		t.Error("expected SSH.PublicKey from the looked-up details to be removed")
	}
}

func TestRemoveBuildOnlyDetailsNoop(t *testing.T) {
	f := newFakeCloudStack(t)
	if err := removeBuildOnlyDetails(f.client(), &Config{}, "tmpl-1", map[string]string{"UEFI": "SECURE"}); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 0 {
		t.Errorf("expected no API calls, got %v", f.calls)
	}
}
