// Copyright IBM Corp. 2016, 2025
// SPDX-License-Identifier: MPL-2.0

package cloudstack

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/apache/cloudstack-go/v2/cloudstack"
	"github.com/hashicorp/packer-plugin-sdk/bootcommand"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"
	"github.com/hashicorp/packer-plugin-sdk/template/interpolate"
)

// bootCommandTemplateData represents the variables available in boot_command.
type bootCommandTemplateData struct {
	HTTPIP   string
	HTTPPort int
	Name     string
}

// stepTypeBootCommand types the configured boot_command into the instance
// console, through the CloudStack console proxy.
type stepTypeBootCommand struct {
	Ctx interpolate.Context
}

func (s *stepTypeBootCommand) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	config := state.Get("config").(*Config)
	if len(config.BootCommand) == 0 || config.DisableVNC {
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

	// Connect before waiting so that console problems surface early and the
	// keystrokes go out on time (Windows' "Press any key to boot from CD"
	// prompt only lasts a few seconds).
	ui.Say("Connecting to the instance console...")
	start := time.Now()
	conn, err := dialConsole(ctx, client, instanceID, config.SSLNoVerify)
	if err != nil {
		return halt(fmt.Errorf("Error connecting to the instance console: %s", err))
	}
	defer conn.Close()
	log.Printf("[DEBUG] Connected to console %s", conn)

	if wait := config.BootWait - time.Since(start); config.BootWait > 0 && wait > 0 {
		ui.Say(fmt.Sprintf("Waiting %s for boot...", config.BootWait))
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return multistep.ActionHalt
		}
	}

	httpIP, _ := state.Get("http_ip").(string)
	httpPort, _ := state.Get("http_port").(int)

	s.Ctx.Data = &bootCommandTemplateData{
		HTTPIP:   httpIP,
		HTTPPort: httpPort,
		Name:     config.InstanceName,
	}

	command, err := interpolate.Render(config.FlatBootCommand(), &s.Ctx)
	if err != nil {
		return halt(fmt.Errorf("Error preparing boot command: %s", err))
	}

	seq, err := bootcommand.GenerateExpressionSequence(command)
	if err != nil {
		return halt(fmt.Errorf("Error generating boot command: %s", err))
	}

	ui.Say("Typing the boot command over VNC...")
	driver := bootcommand.NewVNCDriver(conn, config.BootKeyInterval)
	if err := seq.Do(ctx, driver); err != nil {
		return halt(fmt.Errorf("Error running boot command: %s\n\n"+
			"If the console connection was closed, another viewer may have opened "+
			"this instance's console (e.g. in the CloudStack UI). Unless "+
			"consoleproxy.kvm.multiple.viewers.enabled is true (KVM, newer "+
			"CloudStack releases), the console proxy allows one viewer per "+
			"instance and a new viewer disconnects the previous one, so do not "+
			"open the console while the boot command is typed.", err))
	}

	return multistep.ActionContinue
}

func (s *stepTypeBootCommand) Cleanup(multistep.StateBag) {}
