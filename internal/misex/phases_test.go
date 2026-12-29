package misex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

const (
	phaseToken        = "host_0123456789012345678901234567890123456789012"
	phaseIntent       = "2d40d37d-5416-4a51-9759-4c644173f1ec"
	phaseGrant        = "0e570ff7-bbb2-4004-a5ef-54f2ae6443eb"
	phaseUpload       = "3af182aa-a31f-4ad1-a1b5-2769d89bad6f"
	phaseOperation    = "192ba257-6dc3-4500-943c-d91f2dd59c86"
	phaseManifest     = "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"
	phaseCDN          = "https://cdn.example.org/test/assets-rev/"
	phaseURL          = "https://edits.example.org"
	phasePrepareJSON  = `{"cdn_url":"` + phaseCDN + `"}`
	phaseUploadJSON   = `{"upload_id":"` + phaseUpload + `"}`
	phaseIDsJSON      = `"upload_id":"` + phaseUpload + `","operation_id":"` + phaseOperation + `","manifest_id":"` + phaseManifest + `"`
	phaseFinalizeJSON = `{` + phaseIDsJSON + `,"branch":"edits","environment":"preview","url":"` + phaseURL + `"}`
)

func phaseOptions() ManagedOptions {
	deploy := deployOptions()
	deploy.TargetURL = phaseURL
	return ManagedOptions{
		DeployOptions: deploy, Token: phaseToken, Origin: "https://r2ware.dev", Site: "test",
		Secrets: []string{phaseGrant, phaseIntent}, CDNURL: phaseCDN, UploadID: phaseUpload,
	}
}

func TestManagedDeployRealMise(t *testing.T) {
	mise, err := exec.LookPath("mise")
	if err != nil {
		t.Skip("mise not available on PATH")
	}
	const config = `[env]
PFLY_REPOSITORY = "https://r2ware.dev/git/test.git"
` + commonTasks + `[tasks.deploy-prepare]
run = "./record prepare"
[tasks.deploy-build]
run = "./record build"
[tasks.deploy-upload]
run = "./record upload"
[tasks.deploy-finalize]
run = "./record finalize"
`
	const record = `#!/bin/sh
set -eu
printf '%s\n' "$1" >> order
env > "$1.env"
test "$1" = build
echo 'progress on stdout'
`
	for _, live := range []bool{false, true} {
		opts := phaseOptions()
		if live {
			opts.Branch, opts.Environment, opts.TargetURL = "main", "live", "https://main.example.org"
		}
		t.Run(opts.Environment, func(t *testing.T) {
			root := contractRoot(t, config)
			if err := os.WriteFile(filepath.Join(root, "record"), []byte(record), 0755); err != nil {
				t.Fatal(err)
			}
			env := []string{
				"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "MISE_OFFLINE=true", "MISE_SELF_UPDATE_AVAILABLE=false",
				"PFLY_API_TOKEN=ambient-token", "PFLY_REPOSITORY=ambient-repo", "PFLY_TARGET_URL=ambient-target",
				"PFLY_CDN_URL=ambient-cdn", "PFLY_UPLOAD_ID=ambient-upload", "PFLY_GRANT_ID=ambient-grant",
				"PFLY_API_ORIGIN=ambient-origin", "PFLY_OTHER=ambient-other", "PFLY_SITE=ambient-site",
				"DASH_API_TOKEN=ambient-dash", "TAKEOFF_API_TOKEN=ambient-takeoff", "AWS_SECRET_ACCESS_KEY=ambient-key",
				"CUSTOM_HOSTING_CREDENTIAL=ambient-hosting", "R2WARE_PUBLISH_INTENT=ambient-intent",
			}
			client := New(Options{MisePath: mise, Env: env})
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			if err := client.PrepareWorkspace(ctx, root); err != nil {
				t.Fatal(err)
			}
			if err := client.RunBuild(ctx, root, opts); err != nil {
				t.Fatal(err)
			}
			if order, err := os.ReadFile(filepath.Join(root, "order")); err != nil || string(order) != "build\n" {
				t.Fatalf("unexpected task invocations %q, %v", order, err)
			}
			phase := "build"
			data, err := os.ReadFile(filepath.Join(root, phase+".env"))
			if err != nil {
				t.Fatal(err)
			}
			expected := map[string]string{
				"PFLY_REPOSITORY": "https://r2ware.dev/git/test.git", "PFLY_REVISION": opts.Revision,
				"PFLY_BRANCH": opts.Branch, "PFLY_ENVIRONMENT": opts.Environment,
			}
			if live {
				expected["PFLY_TARGET_URL"] = opts.TargetURL
			}
			expected["PFLY_CDN_URL"] = phaseCDN
			actual := make(map[string]string)
			for line := range strings.SplitSeq(string(data), "\n") {
				key, value, _ := strings.Cut(line, "=")
				if strings.Contains(value, "ambient-") || strings.Contains(value, phaseGrant) || strings.Contains(value, phaseIntent) ||
					strings.Contains(value, phaseToken) {
					t.Errorf("private value in %s variable %s", phase, key)
				}
				if strings.HasPrefix(key, "PFLY_") {
					actual[key] = value
				}
			}
			if !maps.Equal(expected, actual) {
				t.Errorf("unexpected %s environment keys %v, want %v with exact values", phase, slices.Sorted(maps.Keys(actual)), slices.Sorted(maps.Keys(expected)))
			}
		})
	}
}

func TestManagedDeployValidatesInputsBeforeLaunch(t *testing.T) {
	root := managedRoot(t)
	runner := &fakeRunner{}
	client := New(Options{Runner: runner})
	for _, change := range []func(*ManagedOptions){
		func(o *ManagedOptions) { o.Branch = "main" },
		func(o *ManagedOptions) { o.Revision = "bad" },
		func(o *ManagedOptions) { o.Token = "gitat_fake" },
		func(o *ManagedOptions) { o.Token = "" },
		func(o *ManagedOptions) { o.Origin = "https://other.r2ware.dev" },
		func(o *ManagedOptions) { o.Site = "another" },
		func(o *ManagedOptions) { o.TargetURL = "" },
		func(o *ManagedOptions) {
			o.Branch, o.Environment, o.TargetURL = "main", "live", "http://invalid.example.org"
		},
	} {
		opts := phaseOptions()
		change(&opts)
		if _, err := client.RunPrepare(t.Context(), root, opts); !errors.Is(err, ErrDeployFailed) {
			t.Fatalf("invalid scope accepted, got %v", err)
		}
	}
	opts := phaseOptions()
	if _, err := client.RunUpload(t.Context(), genericRoot(t), opts); !errors.Is(err, ErrDeployFailed) {
		t.Fatal("generic provider accepted a grant")
	}
	opts.UploadID = "invalid"
	if _, err := client.RunFinalize(t.Context(), root, opts); !errors.Is(err, ErrDeployFailed) {
		t.Fatal("invalid transfer accepted")
	}
	opts.CDNURL = "https://cdn.example.org/" + phaseGrant + "/"
	if err := client.RunBuild(t.Context(), root, opts); !errors.Is(err, ErrDeployFailed) {
		t.Fatal("secret-bearing CDN accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.RunPrepare(ctx, root, phaseOptions()); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected cancellation error %v", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("launched %d tasks for invalid or cancelled requests", len(runner.calls))
	}
}

func TestManagedDeployDiagnostics(t *testing.T) {
	root := managedRoot(t)
	opts := phaseOptions()
	var msg, notice bytes.Buffer
	p := output.New(output.Options{Stdout: &msg, Stderr: &notice, JSON: true, Verbose: true})
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	wantDeadline, _ := ctx.Deadline()
	runner := &fakeRunner{fn: func(ctx context.Context, spec execx.Spec) (execx.Result, error) {
		if end, ok := ctx.Deadline(); !ok || !end.Equal(wantDeadline) || spec.CaptureLimit != deployOutputLimit ||
			spec.Name != "/usr/bin/takeoff" || spec.Args[0] != "upload" || spec.StderrWriter != nil || spec.StdoutWriter != nil {
			t.Fatal("unexpected invocation, deadline or output limit")
		}
		return execx.Result{Stdout: `{"upload_id":"` + phaseGrant + `"}`, Stderr: phaseToken + " " + phaseGrant + " " + phaseIntent + " ambient-key", ExitCode: 1}, errors.New(phaseToken)
	}}
	client := New(Options{Runner: runner, Printer: p, Env: []string{"CUSTOM_HOST_KEY=ambient-key"}})
	got, err := client.RunUpload(ctx, root, opts)
	if !errors.Is(err, ErrDeployFailed) || got != (DeployResult{}) || msg.Len() != 0 || notice.Len() != 0 {
		t.Fatal("missing failure or duplicate diagnostics")
	}
	marshaled, _ := json.Marshal(opts)
	combined := notice.String() + err.Error() + string(marshaled)
	for _, secret := range []string{phaseGrant, phaseIntent, phaseToken, "ambient-key"} {
		if strings.Contains(combined, secret) {
			t.Fatal("private material escaped into task output")
		}
	}
	runner.fn = func(context.Context, execx.Spec) (execx.Result, error) {
		return execx.Result{Stderr: phaseToken + " " + phaseIntent, Stdout: phaseToken, ExitCode: 1}, errors.New(phaseToken)
	}
	client = New(Options{Runner: runner})
	if _, err := client.RunUpload(ctx, root, opts); err == nil || strings.Contains(err.Error(), phaseToken) || strings.Contains(err.Error(), phaseIntent) {
		t.Fatal("unsafe nonstreaming diagnostic")
	}
}

func TestManagedCDNURL(t *testing.T) {
	for _, raw := range []string{phaseCDN, "https://cdn.example.org/site/prod/caf%C3%A9%20%2B/~/", "http://127.0.0.1:9/site/dev/", "http://[::1]:9/site/dev/"} {
		if !validCDNURL(raw, nil) {
			t.Errorf("rejected %s", raw)
		}
	}
	for _, raw := range []string{
		"", "/assets/", "http://cdn.example.org/assets/", "https://bad..host/assets/", "https://user@example.org/assets/",
		"https://cdn.example.org", "https://cdn.example.org/", "https://cdn.example.org/assets", phaseCDN + "?",
		phaseCDN + "#fragment", phaseCDN + "../", phaseCDN + "./", phaseCDN + "%2E/", phaseCDN + "%2f/", phaseCDN + "%5C/",
		phaseCDN + "%FF/", phaseCDN + "%00/", phaseCDN + "/", phaseCDN + "%61/", phaseCDN + "a b/", phaseCDN + "literal+/",
		phaseCDN + phaseToken + "/",
	} {
		if validCDNURL(raw, []string{phaseToken}) {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestManagedDeploymentResponses(t *testing.T) {
	root := managedRoot(t)
	opts := phaseOptions()
	var stdout string
	runner := &fakeRunner{fn: func(context.Context, execx.Spec) (execx.Result, error) {
		return execx.Result{Stdout: stdout}, nil
	}}
	client := New(Options{Runner: runner})
	for _, raw := range []string{
		"", "null", "[]", phasePrepareJSON + "{}", "progress " + phasePrepareJSON, phasePrepareJSON + " progress",
		`{"cdn_url":false}`, `{"CDN_URL":"` + phaseCDN + `"}`, `{"cdn_url":"` + phaseCDN + `","cdn_\u0075rl":"` + phaseCDN + `"}`,
		`{"cdn_url":"` + phaseCDN + `","token":"` + phaseToken + `"}`, `{"cdn_url":"` + phaseCDN + phaseGrant + `/"}`,
		phasePrepareJSON + strings.Repeat(" ", deployOutputLimit),
	} {
		stdout = raw
		if got, err := client.RunPrepare(t.Context(), root, opts); !errors.Is(err, ErrDeployUnverified) || got != "" || strings.Contains(err.Error(), phaseToken) {
			t.Errorf("unsafe prepare response %q", raw[:min(len(raw), 128)])
		}
	}
	for _, raw := range []string{
		`{"upload_id":"not-an-id"}`, `{"upload_id":null}`, `{"deploy_id":"` + phaseUpload + `"}`,
		strings.Replace(phaseUploadJSON, phaseUpload, strings.ToUpper(phaseUpload), 1),
		strings.Replace(phaseUploadJSON, "4ad1", "7ad1", 1), strings.Replace(phaseUploadJSON, "a1b5", "c1b5", 1),
		phaseUploadJSON + "{}", `{` + phaseIDsJSON + `}`, `{"upload_id":"` + phaseUpload + `","upload_id":"` + phaseOperation + `"}`,
	} {
		stdout = raw
		if _, err := client.RunUpload(t.Context(), root, opts); !errors.Is(err, ErrDeployUnverified) {
			t.Errorf("unsafe upload response %q", raw)
		}
	}
	for _, pair := range [][2]string{
		{"upload_id", "deploy_id"}, {phaseUpload, phaseGrant}, {phaseOperation, phaseUpload}, {phaseOperation, "bad"},
		{phaseManifest, strings.ToUpper(phaseManifest)}, {phaseManifest, "abc"}, {"edits", "other"}, {"preview", "live"},
		{phaseURL, "http://site.example.org"}, {phaseURL, phaseURL + "/other"}, {phaseURL, phaseURL + "?secret"},
		{phaseURL, `https://\u0030` + phaseGrant[1:] + ".example.org"}, {"}", `,"url":"` + phaseURL + `"}`}, {"}", `,"extra":"x"}`},
	} {
		stdout = strings.Replace(phaseFinalizeJSON, pair[0], pair[1], 1)
		got, err := client.RunFinalize(t.Context(), root, opts)
		if !errors.Is(err, ErrDeployUnverified) || got.URL != "" || got.UploadID != phaseUpload || got.OperationID == phaseUpload {
			t.Errorf("unsafe finalize response %+v, %v", got, err)
		}
	}
	opts.Branch, opts.Environment, opts.TargetURL = "main", "live", "https://main.example.org"
	stdout = strings.NewReplacer("edits", "main", "preview", "live", phaseURL, "https://wrong.example.org").Replace(phaseFinalizeJSON)
	if got, err := client.RunFinalize(t.Context(), root, opts); !errors.Is(err, ErrDeployUnverified) || got.URL != "" || got.OperationID != phaseOperation {
		t.Errorf("wrong live address %+v, %v", got, err)
	}
}

func TestManagedDeploymentRecovery(t *testing.T) {
	root := managedRoot(t)
	ids := DeployResult{UploadID: phaseUpload, OperationID: phaseOperation, ManifestID: phaseManifest}
	diagnostic := fmt.Sprintf("uncertain; operation_id: %s; upload_id: %s; manifest_id: %s; inspect status", phaseOperation, phaseUpload, phaseManifest)
	for _, tc := range []struct {
		name   string
		res    execx.Result
		cancel bool
		want   DeployResult
	}{
		{"upload interrupted", execx.Result{Stdout: phaseUploadJSON}, true, DeployResult{UploadID: phaseUpload}},
		{"upload partial", execx.Result{Stdout: `{` + phaseIDsJSON + `,`}, false, ids},
		{"upload error details", execx.Result{Stdout: `{"error":{"code":42},` + phaseIDsJSON + `}`, ExitCode: 1}, false, ids},
		{"upload failed", execx.Result{ExitCode: 1, Stderr: diagnostic}, false, ids},
		{"finalize cancelled", execx.Result{Stdout: phaseFinalizeJSON}, true, ids},
		{"finalize truncated", execx.Result{Stdout: phaseFinalizeJSON, StdoutTruncated: true}, false, ids},
		{"finalize failed", execx.Result{ExitCode: 1, Stderr: diagnostic}, false, ids},
		{"finalize lost", execx.Result{ExitCode: -1}, false, DeployResult{UploadID: phaseUpload}},
		{"finalize mismatched", execx.Result{Stderr: strings.Replace(diagnostic, phaseUpload, "f8d0b2e2-bc7b-4584-906d-cbc8466d66fc", 1)}, false, DeployResult{UploadID: phaseUpload}},
		{"finalize ambiguous", execx.Result{Stdout: `{` + phaseIDsJSON + `,"operation_id":"` + phaseGrant + `"}`}, false, DeployResult{UploadID: phaseUpload, ManifestID: phaseManifest}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			runner := &fakeRunner{fn: func(context.Context, execx.Spec) (execx.Result, error) {
				if tc.cancel {
					cancel()
				}
				return tc.res, nil
			}}
			client := New(Options{Runner: runner})
			invoke := client.RunFinalize
			upload := strings.HasPrefix(tc.name, "upload")
			if upload {
				invoke = client.RunUpload
			}
			got, err := invoke(ctx, root, phaseOptions())
			if got != tc.want || err == nil || tc.cancel && !errors.Is(err, context.Canceled) ||
				!upload && !errors.Is(err, ErrDeployUnverified) || len(runner.calls) != 1 {
				t.Fatalf("got %+v, %v, %d calls", got, err, len(runner.calls))
			}
		})
	}
}
