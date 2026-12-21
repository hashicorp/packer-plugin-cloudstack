// Copyright IBM Corp. 2016, 2025
// SPDX-License-Identifier: MPL-2.0

package cloudstack

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/apache/cloudstack-go/v2/cloudstack"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"
)

// poweroffPollInterval is how often the instance state is checked while
// waiting for the installer to power it off.
var poweroffPollInterval = 15 * time.Second

// stepWaitForPoweroff waits for the OS installer to power the instance off,
// detaches source_iso and starts the instance again. CloudStack's KVM agent
// always puts the CD-ROM first in the boot order, so without this the
// installer boots again whenever the guest restarts with the ISO attached.
type stepWaitForPoweroff struct{}

func (s *stepWaitForPoweroff) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	config := state.Get("config").(*Config)
	if !config.EjectISOOnPoweroff {
		return multistep.ActionContinue
	}

	client := state.Get("client").(*cloudstack.CloudStackClient)
	ui := state.Get("ui").(packersdk.Ui)
	instanceID := state.Get("instance_id").(string)

	halt := func(err error) multistep.StepAction {
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	ui.Say(fmt.Sprintf("Waiting up to %s for the installer to power off the instance...", config.PoweroffTimeout))
	if err := waitForVMState(ctx, client, config, instanceID, "Stopped", config.PoweroffTimeout); err != nil {
		return halt(err)
	}

	// Detach only source_iso: a CD built from cd_files is not bootable and
	// may still be needed by the installed OS (e.g. first-logon scripts).
	isoID := ""
	if multi, _ := state.Get("multiple_isos").(bool); multi {
		isoID, _ = state.Get("source").(string)
	}

	ui.Say("Installer finished; detaching the ISO...")
	if err := detachIso(client, instanceID, isoID, config.AsyncTimeout); err != nil {
		return halt(fmt.Errorf("Error detaching ISO: %s", err))
	}

	ui.Say("Starting the instance from its disk...")
	if _, err := client.VirtualMachine.StartVirtualMachine(
		client.VirtualMachine.NewStartVirtualMachineParams(instanceID)); err != nil {
		return halt(fmt.Errorf("Error starting instance: %s", err))
	}

	return multistep.ActionContinue
}

func (s *stepWaitForPoweroff) Cleanup(multistep.StateBag) {}

// waitForVMState polls the instance until it reaches the wanted state.
func waitForVMState(ctx context.Context, client *cloudstack.CloudStackClient, config *Config, instanceID, want string, timeout time.Duration) error {
	var opts []cloudstack.OptionFunc
	if config.Project != "" {
		opts = append(opts, cloudstack.WithProject(config.Project))
	}

	deadline := time.Now().Add(timeout)
	for {
		vm, _, err := client.VirtualMachine.GetVirtualMachineByID(instanceID, opts...)
		if err != nil {
			return fmt.Errorf("Error checking the instance state: %s", err)
		}
		if strings.EqualFold(vm.State, want) {
			return nil
		}
		switch strings.ToLower(vm.State) {
		case "error", "destroyed", "expunging":
			return fmt.Errorf("Instance entered state %s while waiting for %s", vm.State, want)
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("Timed out after %s waiting for the instance to be %s (state: %s)",
				timeout, want, vm.State)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poweroffPollInterval):
		}
	}
}
