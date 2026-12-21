// Copyright IBM Corp. 2016, 2025
// SPDX-License-Identifier: MPL-2.0

package cloudstack

import (
	"context"
	"fmt"
	"time"

	"github.com/apache/cloudstack-go/v2/cloudstack"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"
)

type stepCreateTemplate struct{}

func (s *stepCreateTemplate) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	client := state.Get("client").(*cloudstack.CloudStackClient)
	config := state.Get("config").(*Config)
	ui := state.Get("ui").(packersdk.Ui)

	ui.Say(fmt.Sprintf("Creating template: %s", config.TemplateName))

	// Retrieve the instance ID from the previously saved state.
	instanceID, ok := state.Get("instance_id").(string)
	if !ok || instanceID == "" {
		err := fmt.Errorf("Could not retrieve instance_id from state!")
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	// Create a new parameter struct.
	p := client.Template.NewCreateTemplateParams(
		config.TemplateDisplayText,
		config.TemplateName,
		config.TemplateOS,
	)

	// Configure the template according to the supplied config.
	p.SetIsfeatured(config.TemplateFeatured)
	p.SetIspublic(config.TemplatePublic)
	p.SetIsdynamicallyscalable(config.TemplateScalable)
	p.SetPasswordenabled(config.TemplatePasswordEnabled)
	p.SetRequireshvm(config.TemplateRequiresHVM)

	if config.Project != "" {
		p.SetProjectid(config.Project)
	}

	if config.TemplateTag != "" {
		p.SetTemplatetag(config.TemplateTag)
	}

	if details := templateDetails(config); len(details) > 0 {
		p.SetDetails(details)
	}

	ui.Message("Retrieving the ROOT volume ID...")
	volumeID, err := getRootVolumeID(client, instanceID, config.Project)
	if err != nil {
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	// Set the volume ID from which to create the template.
	p.SetVolumeid(volumeID)

	ui.Message("Creating the new template...")
	template, err := client.Template.CreateTemplate(p)
	if err != nil {
		err := fmt.Errorf("Error creating the new template %s: %s", config.TemplateName, err)
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	// CloudStack copies the build instance's details into the template.
	// Remove the ones that only applied to that instance.
	if err := removeBuildOnlyDetails(client, config, template.Id, template.Details); err != nil {
		ui.Error(fmt.Sprintf("Warning: could not remove build-only details from the template "+
			"(it is still usable): %s", err))
	}

	// This is kind of nasty, but it appears to be needed to prevent corrupt templates.
	// When CloudStack says the template creation is done and you then delete the source
	// volume shortly after, it seems to corrupt the newly created template. Giving it an
	// additional 30 seconds to really finish up, seem to prevent that from happening.
	time.Sleep(30 * time.Second)

	ui.Message("Template has been created!")

	// Store the template.
	state.Put("template", template)

	return multistep.ActionContinue
}

// Cleanup any resources that may have been created during the Run phase.
func (s *stepCreateTemplate) Cleanup(state multistep.StateBag) {
	// Nothing to cleanup for this step.
}

func getRootVolumeID(client *cloudstack.CloudStackClient, instanceID, projectID string) (string, error) {
	// Retrieve the virtual machine object.
	p := client.Volume.NewListVolumesParams()

	// Set the type and virtual machine ID
	p.SetType("ROOT")
	p.SetVirtualmachineid(instanceID)
	if projectID != "" {
		p.SetProjectid(projectID)
	}

	volumes, err := client.Volume.ListVolumes(p)
	if err != nil {
		return "", fmt.Errorf("Failed to retrieve ROOT volume: %s", err)
	}
	if volumes.Count != 1 {
		return "", fmt.Errorf("Could not find ROOT disk of instance %s", instanceID)
	}

	return volumes.Volumes[0].Id, nil
}

// templateDetails returns the details to set on the new template. When the
// instance was booted with UEFI, the "UEFI" detail is set to the boot mode,
// and when it had a TPM the vTPM details are set, so that instances deployed
// from the template get the same firmware and TPM. Explicit template_details
// take precedence.
func templateDetails(config *Config) map[string]string {
	details := tpmDetails(config)
	if config.BootType == "UEFI" {
		details["UEFI"] = config.BootMode
	}
	for k, v := range config.TemplateDetails {
		details[k] = v
	}
	return details
}

// buildOnlyTemplateDetails are instance details that CloudStack copies from
// the build instance into the template but that only applied to that
// instance: the temporary SSH key (deleted at the end of the build), the
// instance's encrypted password and an internal capacity flag.
var buildOnlyTemplateDetails = []string{
	"SSH.PublicKey",
	"SSH.KeyPairNames",
	"Encrypted.Password",
	"Message.ReservedCapacityFreed.Flag",
}

// templateDetailsWithoutBuildOnly returns details minus the build-only ones,
// keeping any that were set explicitly in template_details, and whether
// anything was removed.
func templateDetailsWithoutBuildOnly(details, explicit map[string]string) (map[string]string, bool) {
	kept := make(map[string]string, len(details))
	for k, v := range details {
		kept[k] = v
	}

	removed := false
	for _, k := range buildOnlyTemplateDetails {
		if _, ok := kept[k]; !ok {
			continue
		}
		if _, ok := explicit[k]; ok {
			continue
		}
		delete(kept, k)
		removed = true
	}
	return kept, removed
}

// removeBuildOnlyDetails strips the build-only details from the template.
// updateTemplate either wipes all details (cleanupdetails) or sets details,
// so this wipes them and then writes back the ones to keep.
func removeBuildOnlyDetails(client *cloudstack.CloudStackClient, config *Config, templateID string, details map[string]string) error {
	if details == nil {
		// Not in the createTemplate response: look them up.
		p := client.Template.NewListTemplatesParams("self")
		p.SetId(templateID)
		if config.Project != "" {
			p.SetProjectid(config.Project)
		}
		l, err := client.Template.ListTemplates(p)
		if err != nil {
			return err
		}
		if l.Count == 0 {
			return fmt.Errorf("template %s not found", templateID)
		}
		details = l.Templates[0].Details
	}

	kept, removed := templateDetailsWithoutBuildOnly(details, config.TemplateDetails)
	if !removed {
		return nil
	}

	cleanup := client.Template.NewUpdateTemplateParams(templateID)
	cleanup.SetCleanupdetails(true)
	if _, err := client.Template.UpdateTemplate(cleanup); err != nil {
		return err
	}

	if len(kept) == 0 {
		return nil
	}
	restore := client.Template.NewUpdateTemplateParams(templateID)
	restore.SetDetails(kept)
	if _, err := client.Template.UpdateTemplate(restore); err != nil {
		return fmt.Errorf("details were cleared but could not be restored (%v): %s", kept, err)
	}
	return nil
}
