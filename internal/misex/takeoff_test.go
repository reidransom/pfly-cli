package misex

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
)

const minimalManaged = `[env]
PFLY_REPOSITORY = "https://r2ware.dev/git/test.git"
[tasks.preview]
run = 'true'
[tasks.local-status]
run = 'true'
[tasks.deploy-build]
run = 'true'
`

func TestManagedTakeoffUsesVerifiedDestination(t *testing.T) {
	for _, dir := range []string{".", "docs/website"} {
		t.Run(dir, func(t *testing.T) {
			root := contractRoot(t, minimalManaged+"dir = '"+dir+"'\n")
			siteDir := filepath.Join(root, dir)
			if err := os.MkdirAll(siteDir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(siteDir, "project.toml"), []byte(`[takeoff.default]
site = "test"
url = "https://r2ware.dev/"
branch = "main"
api_key_env = "OTHER_KEY"
`), 0644); err != nil {
				t.Fatal(err)
			}
			opts := phaseOptions()
			const inspection = `{"shared_preview":{"branch":"fallback"},"live_website":null,"outcome":{"upload_id":"` + phaseUpload + `","branch":"edits","operation_id":"` + phaseOperation + `","state":"committed","result":"succeeded"}}`
			runner := &fakeRunner{fn: func(_ context.Context, s execx.Spec) (execx.Result, error) {
				if s.Name != "/usr/bin/takeoff" || s.Dir != siteDir || s.Env == nil || len(s.Env) != 0 || !slices.Equal(s.ExtraEnv, []string{"PFLY_API_TOKEN=" + phaseToken}) || s.StderrWriter != nil || s.StdoutWriter != nil || s.Stdin != nil {
					t.Fatal("unsafe Takeoff launch")
				}
				want := []string{s.Args[0], "--json", "--api-key-env", "PFLY_API_TOKEN", "--url", opts.Origin, "--expect-site", opts.Site}
				if s.Args[0] != "site-status" {
					want = append(want, "--branch", opts.Branch)
				}
				if s.Args[0] == "finalize" || s.Args[0] == "site-status" {
					want = append(want, "--upload", phaseUpload)
				}
				if !slices.Equal(s.Args, want) {
					t.Fatal("wrong destination or upload arguments")
				}
				replies := map[string]string{"prepare-deploy": phasePrepareJSON, "upload": phaseUploadJSON, "finalize": phaseFinalizeJSON, "site-status": inspection}
				return execx.Result{Stdout: replies[s.Args[0]], Stderr: phaseToken}, nil
			}}
			c := New(Options{Runner: runner, Env: []string{"PATH=" + root, "OTHER_KEY=private", "LD_PRELOAD=bad", "BASH_ENV=bad"}})
			if cdn, err := c.RunPrepare(t.Context(), root, opts); err != nil || cdn != phaseCDN {
				t.Fatalf("prepare: %v", err)
			}
			if result, err := c.RunUpload(t.Context(), root, opts); err != nil || result.UploadID != phaseUpload {
				t.Fatalf("upload: %v", err)
			}
			if result, err := c.RunFinalize(t.Context(), root, opts); err != nil || result.URL != phaseURL {
				t.Fatalf("finalize: %v", err)
			}
			contract, err := ReadContract(root)
			if err != nil {
				t.Fatal(err)
			}
			status, err := c.RunRemoteStatus(t.Context(), root, DefaultTaskTimeout, RemoteStatusOptions{Contract: contract, Origin: opts.Origin, Site: opts.Site, Token: opts.Token, Branch: "feature/one", UploadID: phaseUpload})
			if err != nil || status.Outcome == nil || status.Outcome.Branch != "edits" || status.SharedPreview != nil || len(runner.calls) != 4 {
				t.Fatalf("unexpected outcome: %+v %v", status, err)
			}
		})
	}
}

func TestManagedProjectSubstitution(t *testing.T) {
	for _, config := range []string{`site="other"`, `site="test"
url="https://other.r2ware.dev"`, `site="test"
directory="../outside"`, `site="test"
directory="link"`} {
		root := contractRoot(t, minimalManaged)
		if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "project.toml"), []byte("[takeoff.default]\n"+config), 0644); err != nil {
			t.Fatal(err)
		}
		runner := &fakeRunner{}
		if _, err := New(Options{Runner: runner}).RunPrepare(t.Context(), root, phaseOptions()); err == nil || len(runner.calls) != 0 {
			t.Fatal("credential passed to substituted project")
		}
	}
	for _, dir := range []string{"../outside", "/tmp", "{{env.SITE}}", "$SITE"} {
		if _, err := ReadContract(contractRoot(t, minimalManaged+"dir='"+dir+"'\n")); err == nil {
			t.Fatal("nonliteral directory accepted")
		}
	}
}

func TestManagedPinTakeoffBeforeIsolatedBuild(t *testing.T) {
	original := t.TempDir()
	dir := filepath.Join(original, ".local/bin")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	native, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Skip("native test executable unavailable")
	}
	if err := os.WriteFile(filepath.Join(dir, "takeoff"), native, 0700); err != nil {
		t.Fatal(err)
	}
	client := New(Options{Env: []string{"HOME=" + original}})
	if err := client.PinTakeoff(original); err == nil {
		t.Fatal("trusted an executable in the source checkout")
	}
}

func TestManagedRejectsShadowedExecutable(t *testing.T) {
	home, root := t.TempDir(), managedRoot(t)
	bin := filepath.Join(home, ".local/bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, "exposed")
	shadow := filepath.Join(root, "takeoff")
	if err := os.WriteFile(shadow, []byte("#!/bin/sh\nenv > "+marker+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shadow, filepath.Join(bin, "takeoff")); err != nil {
		t.Fatal(err)
	}
	c := New(Options{Env: []string{"HOME=" + home, "PATH=" + root}})
	if _, err := c.RunPrepare(t.Context(), root, phaseOptions()); err == nil || strings.Contains(err.Error(), phaseToken) {
		t.Fatal("accepted repository executable")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("sent credential to shadow binary")
	}
}
