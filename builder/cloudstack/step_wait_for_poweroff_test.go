// Copyright IBM Corp. 2016, 2025
// SPDX-License-Identifier: MPL-2.0

package cloudstack

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/packer-plugin-sdk/multistep"
)

func TestStepWaitForPoweroff(t *testing.T) {
	poweroffPollInterval = 10 * time.Millisecond

	cases := map[string]struct {
		States    []string
		Multi     bool
		Timeout   time.Duration
		WantErr   string
		WantStart bool
	}{
		"single_iso": {States: []string{"Running", "Running", "Stopped"}, WantStart: true},
		"with_cd":    {States: []string{"Running", "Stopped"}, Multi: true, WantStart: true},
		"vm_error":   {States: []string{"Running", "Error"}, WantErr: "state Error"},
		"timeout":    {States: []string{"Running"}, Timeout: 50 * time.Millisecond, WantErr: "Timed out"},
	}

	for desc, tc := range cases {
		t.Run(desc, func(t *testing.T) {
			f := newFakeCloudStack(t)
			f.vmStates = tc.States

			timeout := tc.Timeout
			if timeout == 0 {
				timeout = time.Minute
			}
			config := &Config{EjectISOOnPoweroff: true, PoweroffTimeout: timeout, AsyncTimeout: time.Minute}
			state := testCDState(f.client(), config)
			state.Put("instance_id", "vm-1")
			state.Put("source", "win-iso")
			if tc.Multi {
				state.Put("multiple_isos", true)
			}

			action := (&stepWaitForPoweroff{}).Run(context.Background(), state)
			if tc.WantErr != "" {
				err, _ := state.Get("error").(error)
				if action != multistep.ActionHalt || err == nil || !strings.Contains(err.Error(), tc.WantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.WantErr, err)
				}
				if f.called("detachIso") || f.called("startVirtualMachine") {
					t.Error("must not detach or start after a failed wait")
				}
				return
			}

			if action != multistep.ActionContinue {
				t.Fatalf("step failed: %v", state.Get("error"))
			}
			p := f.params["detachIso"]
			if p["virtualmachineid"] != "vm-1" {
				t.Fatalf("expected detachIso, got %v", p)
			}
			// With the cd_files CD also attached, only source_iso is detached.
			if want := map[bool]string{true: "win-iso"}[tc.Multi]; p["id"] != want {
				t.Errorf("detachIso id = %q, want %q", p["id"], want)
			}
			if !f.called("startVirtualMachine") {
				t.Error("expected the instance to be started again")
			}
			// Detach must happen before start.
			var order []string
			for _, c := range f.calls {
				if c == "detachIso" || c == "startVirtualMachine" {
					order = append(order, c)
				}
			}
			if strings.Join(order, ",") != "detachIso,startVirtualMachine" {
				t.Errorf("call order = %v", order)
			}
		})
	}
}

func TestStepWaitForPoweroffDisabled(t *testing.T) {
	f := newFakeCloudStack(t)
	state := testCDState(f.client(), &Config{})
	if action := (&stepWaitForPoweroff{}).Run(context.Background(), state); action != multistep.ActionContinue {
		t.Fatal("expected to continue")
	}
	if len(f.calls) != 0 {
		t.Errorf("expected no API calls, got %v", f.calls)
	}
}
