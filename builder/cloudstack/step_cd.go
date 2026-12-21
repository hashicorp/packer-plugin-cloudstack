// Copyright IBM Corp. 2016, 2025
// SPDX-License-Identifier: MPL-2.0

package cloudstack

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/apache/cloudstack-go/v2/cloudstack"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"
)

// cdPollInterval is how often the upload status of the CD ISO is checked.
var cdPollInterval = 5 * time.Second

// stepUploadCD uploads the ISO built from cd_files/cd_content (by
// commonsteps.StepCreateCD) to CloudStack, using the same direct upload the
// CloudStack UI uses, and waits until it is ready to be attached.
type stepUploadCD struct{}

func (s *stepUploadCD) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	rawPath, ok := state.GetOk("cd_path")
	if !ok {
		return multistep.ActionContinue
	}
	cdPath := rawPath.(string)

	client := state.Get("client").(*cloudstack.CloudStackClient)
	config := state.Get("config").(*Config)
	ui := state.Get("ui").(packersdk.Ui)

	halt := func(err error) multistep.StepAction {
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	ui.Say("Uploading CD to CloudStack...")

	name := config.InstanceName + "-cd"
	params, err := getUploadParamsForIso(client, config, name)
	if err != nil {
		return halt(err)
	}

	// The ISO record exists from here on, so make sure Cleanup removes it.
	state.Put("cd_iso_id", params.ID)
	ui.Message(fmt.Sprintf("CD ISO ID: %s", params.ID))

	if err := uploadISO(ctx, params, cdPath, config.SSLNoVerify); err != nil {
		return halt(fmt.Errorf("Error uploading CD to %s: %s", params.PostURL, err))
	}

	ui.Message("Waiting for the CD to become ready...")
	if err := waitForISOReady(ctx, client, config, params.ID); err != nil {
		return halt(err)
	}

	return multistep.ActionContinue
}

func (s *stepUploadCD) Cleanup(state multistep.StateBag) {
	isoID, ok := state.Get("cd_iso_id").(string)
	if !ok || isoID == "" {
		return
	}

	client := state.Get("client").(*cloudstack.CloudStackClient)
	ui := state.Get("ui").(packersdk.Ui)

	ui.Say("Deleting CD ISO...")
	p := client.ISO.NewDeleteIsoParams(isoID)
	if _, err := client.ISO.DeleteIso(p); err != nil {
		ui.Error(fmt.Sprintf("Error deleting CD ISO. Please delete it manually.\n\n"+
			"\tID: %s\n"+
			"\tError: %s", isoID, err))
	}
}

// uploadParams is the response of getUploadParamsForIso.
type uploadParams struct {
	ID        string
	PostURL   string
	Signature string
	Expires   string
	Metadata  string
}

// getUploadParamsForIso calls getUploadParamsForIso through a custom request
// because the typed client.ISO.GetUploadParamsForIso (cloudstack-go v2.19.1)
// does not unwrap the "getuploadparams" object CloudStack nests the result
// in, and so returns empty fields.
func getUploadParamsForIso(client *cloudstack.CloudStackClient, config *Config, name string) (*uploadParams, error) {
	custom, ok := client.Custom.(*cloudstack.CustomService)
	if !ok {
		return nil, errors.New("CloudStack client does not support custom API requests")
	}

	p := &cloudstack.CustomServiceParams{}
	p.SetParam("name", name)
	p.SetParam("displaytext", "Packer CD for "+config.InstanceName)
	p.SetParam("zoneid", config.Zone)
	p.SetParam("format", "ISO")
	p.SetParam("bootable", false)
	if config.Project != "" {
		p.SetParam("projectid", config.Project)
	}

	var resp struct {
		Params map[string]interface{} `json:"getuploadparams"`
	}
	if err := custom.CustomRequest("getUploadParamsForIso", p, &resp); err != nil {
		return nil, fmt.Errorf("Error requesting upload parameters for the CD: %s", err)
	}

	field := func(key string) string {
		switch v := resp.Params[key].(type) {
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

	up := &uploadParams{
		ID:        field("id"),
		PostURL:   field("postURL"),
		Signature: field("signature"),
		Expires:   field("expires"),
		Metadata:  field("metadata"),
	}
	if up.ID == "" || up.PostURL == "" {
		return nil, fmt.Errorf("getUploadParamsForIso returned incomplete upload parameters: %v", resp.Params)
	}
	return up, nil
}

// uploadISO POSTs the file to the secondary storage VM as multipart form
// data, the way the CloudStack UI does. The body is streamed with a known
// Content-Length so large ISOs (e.g. with drivers) are not held in memory.
func uploadISO(ctx context.Context, params *uploadParams, path string, insecure bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return err
	}

	var head bytes.Buffer
	mw := multipart.NewWriter(&head)
	if _, err := mw.CreateFormFile("files[]", filepath.Base(path)); err != nil {
		return err
	}
	tail := fmt.Sprintf("\r\n--%s--\r\n", mw.Boundary())

	body := io.MultiReader(bytes.NewReader(head.Bytes()), f, strings.NewReader(tail))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, params.PostURL, body)
	if err != nil {
		return err
	}
	req.ContentLength = int64(head.Len()) + fi.Size() + int64(len(tail))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-signature", params.Signature)
	req.Header.Set("X-expires", params.Expires)
	req.Header.Set("X-metadata", params.Metadata)

	httpClient := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: insecure, // #nosec G402 -- opt-in via ssl_no_verify
			},
		},
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("unexpected response %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// waitForISOReady polls the ISO until it is ready, failed, or the async
// timeout passes.
func waitForISOReady(ctx context.Context, client *cloudstack.CloudStackClient, config *Config, isoID string) error {
	deadline := time.Now().Add(config.AsyncTimeout)
	lastStatus := ""

	for {
		p := client.ISO.NewListIsosParams()
		p.SetId(isoID)
		p.SetZoneid(config.Zone)
		p.SetIsofilter("self")
		if config.Project != "" {
			p.SetProjectid(config.Project)
		}

		l, err := client.ISO.ListIsos(p)
		if err != nil {
			return fmt.Errorf("Error checking the CD ISO status: %s", err)
		}

		if l.Count > 0 {
			iso := l.Isos[0]
			if iso.Isready {
				return nil
			}
			status := strings.ToLower(iso.Status)
			if strings.Contains(status, "error") || strings.Contains(status, "fail") ||
				strings.Contains(status, "abandon") {
				return fmt.Errorf("Uploading the CD ISO failed: %s", iso.Status)
			}
			lastStatus = iso.Status
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("Timed out waiting for the CD ISO to become ready (last status: %q)", lastStatus)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(cdPollInterval):
		}
	}
}

// stepAttachCD attaches the uploaded CD ISO to the (stopped) instance, then
// starts it, so the CD is present from the first boot: Windows Setup only
// looks for Autounattend.xml when it starts.
type stepAttachCD struct {
	attached bool
}

func (s *stepAttachCD) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	isoID, ok := state.Get("cd_iso_id").(string)
	if !ok || isoID == "" {
		return multistep.ActionContinue
	}

	client := state.Get("client").(*cloudstack.CloudStackClient)
	config := state.Get("config").(*Config)
	ui := state.Get("ui").(packersdk.Ui)
	instanceID := state.Get("instance_id").(string)

	halt := func(err error) multistep.StepAction {
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	ui.Say("Attaching CD to the instance...")
	if _, err := client.ISO.AttachIso(client.ISO.NewAttachIsoParams(isoID, instanceID)); err != nil {
		if config.SourceISO != "" {
			return halt(fmt.Errorf("Error attaching CD: %s\n\nAttaching a CD next to "+
				"source_iso needs CloudStack 4.23 or later on KVM, with the "+
				"vm.iso.max.count setting raised to at least 2 for the cluster.", err))
		}
		return halt(fmt.Errorf("Error attaching CD: %s", err))
	}
	s.attached = true

	// Before 4.23, attachIso replaces the attached ISO instead of adding
	// one. Make sure the installer is still the boot ISO.
	if config.SourceISO != "" {
		var opts []cloudstack.OptionFunc
		if config.Project != "" {
			opts = append(opts, cloudstack.WithProject(config.Project))
		}
		vm, _, err := client.VirtualMachine.GetVirtualMachineByID(instanceID, opts...)
		if err != nil {
			return halt(fmt.Errorf("Error checking attached ISOs: %s", err))
		}
		if source, _ := state.Get("source").(string); vm.Isoid != source {
			return halt(errors.New("CloudStack replaced source_iso with the CD instead of " +
				"attaching both. Attaching a CD next to source_iso needs CloudStack " +
				"4.23 or later on KVM, with vm.iso.max.count of at least 2."))
		}
		state.Put("multiple_isos", true)
	}

	ui.Say("Starting the instance...")
	if _, err := client.VirtualMachine.StartVirtualMachine(
		client.VirtualMachine.NewStartVirtualMachineParams(instanceID)); err != nil {
		return halt(fmt.Errorf("Error starting instance: %s", err))
	}

	return multistep.ActionContinue
}

func (s *stepAttachCD) Cleanup(state multistep.StateBag) {
	if !s.attached {
		return
	}

	client := state.Get("client").(*cloudstack.CloudStackClient)
	config := state.Get("config").(*Config)
	ui := state.Get("ui").(packersdk.Ui)
	isoID := state.Get("cd_iso_id").(string)
	instanceID := state.Get("instance_id").(string)

	// Only detach from a stopped instance (the normal end of a build). On a
	// failed build the instance may still be running, and hot-ejecting a CD
	// the guest firmware or OS holds locked can leave the detachIso job
	// pending until the async timeout. The instance is destroyed right
	// after this anyway, which releases the CD.
	var opts []cloudstack.OptionFunc
	if config.Project != "" {
		opts = append(opts, cloudstack.WithProject(config.Project))
	}
	vm, _, err := client.VirtualMachine.GetVirtualMachineByID(instanceID, opts...)
	if err != nil || !strings.EqualFold(vm.State, "Stopped") {
		log.Printf("[DEBUG] Not detaching the CD from instance %s (state: %v, err: %v)",
			instanceID, stateOf(vm), err)
		return
	}

	// With a single ISO attached, detachIso must not be given an id on
	// CloudStack releases before 4.23.
	id := ""
	if multi, _ := state.Get("multiple_isos").(bool); multi {
		id = isoID
	}

	ui.Say("Detaching CD from the instance...")
	if err := detachIso(client, instanceID, id, config.AsyncTimeout); err != nil {
		// Not fatal: deleting the instance and the ISO is still attempted.
		ui.Message(fmt.Sprintf("Could not detach the CD: %s", err))
	}
}

// detachIso detaches an ISO from an instance. When isoID is set, only that
// ISO is detached (CloudStack 4.23+, required when several are attached).
func detachIso(client *cloudstack.CloudStackClient, instanceID, isoID string, timeout time.Duration) error {
	if isoID == "" {
		_, err := client.ISO.DetachIso(client.ISO.NewDetachIsoParams(instanceID))
		return err
	}

	custom, ok := client.Custom.(*cloudstack.CustomService)
	if !ok {
		return errors.New("CloudStack client does not support custom API requests")
	}

	p := &cloudstack.CustomServiceParams{}
	p.SetParam("virtualmachineid", instanceID)
	p.SetParam("id", isoID)

	var resp struct {
		JobID string `json:"jobid"`
	}
	if err := custom.CustomRequest("detachIso", p, &resp); err != nil {
		return err
	}
	if resp.JobID == "" {
		return nil
	}
	_, err := client.GetAsyncJobResult(resp.JobID, int64(timeout.Seconds()))
	return err
}

// stateOf returns the state of vm, or "unknown" when it is nil.
func stateOf(vm *cloudstack.VirtualMachine) string {
	if vm == nil {
		return "unknown"
	}
	return vm.State
}
