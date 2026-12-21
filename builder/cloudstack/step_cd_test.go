// Copyright IBM Corp. 2016, 2025
// SPDX-License-Identifier: MPL-2.0

package cloudstack

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/cloudstack-go/v2/cloudstack"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"
)

// fakeCloudStack is a minimal CloudStack API for the CD steps. Async
// commands complete immediately with the configured job result.
type fakeCloudStack struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	calls     []string
	params    map[string]stringMap
	history   []stringMap
	uploaded  []byte
	uploadHdr http.Header
	polls     int

	// vmIsoID is the isoid listVirtualMachines reports after attachIso.
	vmIsoID string
	// vmStates are the states listVirtualMachines reports, one per call;
	// the last one repeats.
	vmStates []string
}

type stringMap = map[string]string

func newFakeCloudStack(t *testing.T) *fakeCloudStack {
	f := &fakeCloudStack{t: t, params: map[string]stringMap{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeCloudStack) client() *cloudstack.CloudStackClient {
	return cloudstack.NewAsyncClient(f.srv.URL+"/client/api", "key", "secret", false)
}

func (f *fakeCloudStack) called(cmd string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == cmd {
			return true
		}
	}
	return false
}

func (f *fakeCloudStack) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if r.URL.Path == "/upload" {
		f.uploadHdr = r.Header.Clone()
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		part, err := mr.NextPart()
		if err != nil || part.FormName() != "files[]" {
			http.Error(w, "missing files[] part", http.StatusBadRequest)
			return
		}
		f.uploaded, _ = io.ReadAll(part)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cmd := r.Form.Get("command")
	f.calls = append(f.calls, cmd)
	p := stringMap{}
	for k := range r.Form {
		p[k] = r.Form.Get(k)
	}
	f.params[cmd] = p
	f.history = append(f.history, p)

	reply := func(v interface{}) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{strings.ToLower(cmd) + "response": v})
	}
	job := func() { reply(map[string]interface{}{"jobid": "job-" + cmd}) }

	switch cmd {
	case "getUploadParamsForIso":
		reply(map[string]interface{}{"getuploadparams": map[string]interface{}{
			"id":        "cd-iso",
			"postURL":   f.srv.URL + "/upload",
			"signature": "sig",
			"expires":   "2026-12-21T00:00:00+0000",
			"metadata":  "meta",
		}})
	case "listIsos":
		f.polls++
		status, ready := "Upload in Progress", false
		if f.polls > 1 {
			status, ready = "Successfully Installed", true
		}
		reply(map[string]interface{}{"count": 1, "iso": []interface{}{
			map[string]interface{}{"id": "cd-iso", "status": status, "isready": ready},
		}})
	case "listVirtualMachines":
		state := "Running"
		if len(f.vmStates) > 0 {
			state = f.vmStates[0]
			if len(f.vmStates) > 1 {
				f.vmStates = f.vmStates[1:]
			}
		}
		reply(map[string]interface{}{"count": 1, "virtualmachine": []interface{}{
			map[string]interface{}{"id": "vm-1", "isoid": f.vmIsoID, "state": state},
		}})
	case "updateTemplate":
		reply(map[string]interface{}{"template": map[string]interface{}{"id": r.Form.Get("id")}})
	case "listTemplates":
		reply(map[string]interface{}{"count": 1, "template": []interface{}{
			map[string]interface{}{"id": r.Form.Get("id"), "details": map[string]interface{}{
				"UEFI": "SECURE", "SSH.PublicKey": "ssh-rsa AAAA", "nicAdapter": "e1000",
			}},
		}})
	case "attachIso", "detachIso", "startVirtualMachine", "deleteIso":
		job()
	case "queryAsyncJobResult":
		var result interface{} = map[string]interface{}{"success": true}
		switch r.Form.Get("jobid") {
		case "job-attachIso", "job-detachIso", "job-startVirtualMachine":
			result = map[string]interface{}{"virtualmachine": map[string]interface{}{"id": "vm-1"}}
		}
		reply(map[string]interface{}{"jobid": r.Form.Get("jobid"), "jobstatus": 1, "jobresult": result})
	default:
		http.Error(w, "unexpected command "+cmd, http.StatusBadRequest)
	}
}

func testCDState(client *cloudstack.CloudStackClient, config *Config) *multistep.BasicStateBag {
	state := new(multistep.BasicStateBag)
	state.Put("client", client)
	state.Put("config", config)
	state.Put("ui", &packersdk.BasicUi{Reader: new(bytes.Buffer), Writer: io.Discard, ErrorWriter: io.Discard})
	return state
}

func TestStepUploadCD(t *testing.T) {
	cdPollInterval = 10 * time.Millisecond
	f := newFakeCloudStack(t)

	cdPath := filepath.Join(t.TempDir(), "packer.iso")
	content := bytes.Repeat([]byte("iso-data"), 1000)
	if err := os.WriteFile(cdPath, content, 0o600); err != nil {
		t.Fatal(err)
	}

	config := &Config{Zone: "zone-1", Project: "proj-1", InstanceName: "packer-x", AsyncTimeout: time.Minute}
	state := testCDState(f.client(), config)
	state.Put("cd_path", cdPath)

	step := &stepUploadCD{}
	if action := step.Run(context.Background(), state); action != multistep.ActionContinue {
		t.Fatalf("upload failed: %v", state.Get("error"))
	}

	if id, _ := state.Get("cd_iso_id").(string); id != "cd-iso" {
		t.Errorf("cd_iso_id = %q", id)
	}
	if !bytes.Equal(f.uploaded, content) {
		t.Errorf("uploaded %d bytes, want %d", len(f.uploaded), len(content))
	}
	for k, v := range map[string]string{"X-Signature": "sig", "X-Metadata": "meta", "X-Expires": "2026-12-21T00:00:00+0000"} {
		if got := f.uploadHdr.Get(k); got != v {
			t.Errorf("header %s = %q, want %q", k, got, v)
		}
	}
	p := f.params["getUploadParamsForIso"]
	if p["format"] != "ISO" || p["zoneid"] != "zone-1" || p["projectid"] != "proj-1" ||
		p["bootable"] != "false" || p["name"] != "packer-x-cd" {
		t.Errorf("unexpected getUploadParamsForIso params: %v", p)
	}
	if f.polls < 2 {
		t.Errorf("expected to poll until ready, polled %d times", f.polls)
	}

	step.Cleanup(state)
	if !f.called("deleteIso") || f.params["deleteIso"]["id"] != "cd-iso" {
		t.Error("expected the CD ISO to be deleted on cleanup")
	}
}

func TestStepUploadCDSkippedWithoutCD(t *testing.T) {
	f := newFakeCloudStack(t)
	state := testCDState(f.client(), &Config{})
	if action := (&stepUploadCD{}).Run(context.Background(), state); action != multistep.ActionContinue {
		t.Fatal("expected to continue")
	}
	if len(f.calls) != 0 {
		t.Errorf("expected no API calls, got %v", f.calls)
	}
}

func TestStepAttachCD(t *testing.T) {
	cases := map[string]struct {
		SourceISO string
		VMIsoID   string
		WantErr   bool
		WantMulti bool
	}{
		"template":           {},
		"iso_kept":           {SourceISO: "win-iso", VMIsoID: "win-iso", WantMulti: true},
		"iso_replaced_<4.23": {SourceISO: "win-iso", VMIsoID: "cd-iso", WantErr: true},
	}

	for desc, tc := range cases {
		t.Run(desc, func(t *testing.T) {
			f := newFakeCloudStack(t)
			f.vmIsoID = tc.VMIsoID

			config := &Config{SourceISO: tc.SourceISO, AsyncTimeout: time.Minute}
			state := testCDState(f.client(), config)
			state.Put("cd_iso_id", "cd-iso")
			state.Put("instance_id", "vm-1")
			state.Put("source", tc.SourceISO)

			step := &stepAttachCD{}
			action := step.Run(context.Background(), state)
			if tc.WantErr {
				if action != multistep.ActionHalt {
					t.Fatal("expected the step to halt")
				}
				if f.called("startVirtualMachine") {
					t.Error("instance must not be started after a failed attach")
				}
			} else {
				if action != multistep.ActionContinue {
					t.Fatalf("attach failed: %v", state.Get("error"))
				}
				if !f.called("startVirtualMachine") {
					t.Error("expected the instance to be started")
				}
			}
			if multi, _ := state.Get("multiple_isos").(bool); multi != tc.WantMulti {
				t.Errorf("multiple_isos = %v, want %v", multi, tc.WantMulti)
			}

			// A running instance (failed build) is not detached from: it is
			// destroyed next, and hot-ejecting can hang.
			f.vmStates = []string{"Running"}
			step.Cleanup(state)
			if f.called("detachIso") {
				t.Fatal("must not detach the CD from a running instance")
			}

			// A stopped instance (end of a build) is.
			f.vmStates = []string{"Stopped"}
			step.Cleanup(state)
			p := f.params["detachIso"]
			if p["virtualmachineid"] != "vm-1" {
				t.Fatalf("expected detachIso on cleanup, got %v", p)
			}
			// The id parameter only exists from CloudStack 4.23 and must
			// only be sent when several ISOs are attached.
			if wantID := map[bool]string{true: "cd-iso"}[tc.WantMulti]; p["id"] != wantID {
				t.Errorf("detachIso id = %q, want %q", p["id"], wantID)
			}
		})
	}
}
