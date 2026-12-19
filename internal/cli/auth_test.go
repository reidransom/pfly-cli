package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

type cliFakeRunner struct {
	mu      sync.Mutex
	paths   map[string]string
	handler func(spec execx.Spec) (execx.Result, error)
}

func (f *cliFakeRunner) LookPath(file string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.paths[file]; ok && p != "" {
		return p, nil
	}
	return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
}

func (f *cliFakeRunner) Run(_ context.Context, spec execx.Spec) (execx.Result, error) {
	if f.handler == nil {
		return execx.Result{}, nil
	}
	return f.handler(spec)
}

func TestLoginAndLogoutCLIFlagsAndEndToEnd(t *testing.T) {
	const privateDiagnostic = "cli-private-diagnostic"

	newTestApp := func(t *testing.T, scope string, withWhoami bool) (*App, *bytes.Buffer, *bytes.Buffer, string, *int) {
		t.Helper()
		tmp := t.TempDir()
		stateDir := filepath.Join(tmp, "xdg-state")
		misePath := "/usr/local/bin/mise"
		gitPath := "/usr/bin/git"
		helperPath := "/usr/local/bin/git-credential-r2ware"

		gitCfg := map[string]string{}
		credHelpers := map[string][]string{}
		var signOutCount int

		runner := &cliFakeRunner{
			paths: map[string]string{
				"mise":                  misePath,
				"git":                   gitPath,
				"git-credential-r2ware": helperPath,
			},
			handler: func(spec execx.Spec) (execx.Result, error) {
				switch {
				case spec.Name == misePath && slices.Equal(spec.Args, []string{"--version"}):
					return execx.Result{Stdout: "2026.3.0\n"}, nil

				case spec.Name == gitPath && slices.Equal(spec.Args, []string{"--version"}):
					return execx.Result{Stdout: "git version 2.48.0\n"}, nil

				case spec.Name == gitPath && len(spec.Args) >= 4 && spec.Args[0] == "config" && spec.Args[1] == "--global":
					switch spec.Args[2] {
					case "--get-all":
						vals := credHelpers[spec.Args[3]]
						if len(vals) == 0 {
							return execx.Result{ExitCode: 1}, errors.New("exit status 1")
						}
						return execx.Result{Stdout: strings.Join(vals, "\n") + "\n"}, nil
					case "--unset-all":
						if _, ok := credHelpers[spec.Args[3]]; !ok {
							return execx.Result{ExitCode: 5}, errors.New("exit status 5")
						}
						delete(credHelpers, spec.Args[3])
						return execx.Result{}, nil
					case "--add":
						credHelpers[spec.Args[3]] = append(credHelpers[spec.Args[3]], spec.Args[4])
						return execx.Result{}, nil
					case "--get":
						val, ok := gitCfg[spec.Args[3]]
						if !ok {
							return execx.Result{ExitCode: 1}, errors.New("exit status 1")
						}
						return execx.Result{Stdout: val + "\n"}, nil
					default:
						gitCfg[spec.Args[2]] = spec.Args[3]
						return execx.Result{}, nil
					}

				case spec.Name == helperPath && slices.Equal(spec.Args, []string{"sign-in", "--json", auth.DefaultOrigin}):
					if spec.Stdin != nil {
						t.Fatal("unexpected sign-in input")
					}
					msg := privateDiagnostic + "\nApprove this Git sign-in in your browser using code: PLAY-2326\nhttps://r2ware.dev/auth/git/approve#PLAY-2326\n"
					_, _ = io.WriteString(spec.StderrWriter, msg)
					return execx.Result{Stdout: `{"signed_in":true}` + "\n", Stderr: msg}, nil

				case spec.Name == helperPath && len(spec.Args) == 3 && spec.Args[0] == "whoami" && spec.Args[1] == "--json":
					if !withWhoami {
						return execx.Result{Stderr: "unknown command: whoami\n", ExitCode: 2}, errors.New("exit status 2")
					}
					return execx.Result{
						Stdout: fmt.Sprintf(`{"origin":%q,"name":"Reid Ransom","email":"reid@example.com","scope":%q}`+"\n", spec.Args[2], scope),
					}, nil

				case spec.Name == helperPath && len(spec.Args) == 2 && spec.Args[0] == "sign-out":
					signOutCount++
					return execx.Result{}, nil

				default:
					return execx.Result{ExitCode: 1}, fmt.Errorf("unexpected command: %s %v", spec.Name, spec.Args)
				}
			},
		}

		var stdout, stderr bytes.Buffer
		env := []string{
			"HOME=" + tmp,
			"XDG_STATE_HOME=" + stateDir,
			"PATH=/usr/local/bin:/usr/bin",
			"DISPLAY=:0",
		}
		app := &App{
			Runner:  runner,
			Stdout:  &stdout,
			Stderr:  &stderr,
			GOOS:    "linux",
			Getenv:  func(k string) string { v, _ := execx.EnvValue(env, k); return v },
			Environ: func() []string { return env },
		}
		authFile := filepath.Join(stateDir, "pfly", "auth.json")
		return app, &stdout, &stderr, authFile, &signOutCount
	}

	t.Run("login human mode prints PRD terminology and surfaces stderr prompt without leaking helper diagnostics", func(t *testing.T) {
		app, stdout, stderr, authFile, _ := newTestApp(t, auth.ScopePreview, true)
		root := NewRootCommand(app)

		code := ExecuteCommand(root, app, []string{"login"})
		if code != 0 {
			t.Fatalf("exit code = %d, stderr=%q", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "✓ Connecting to your account") {
			t.Errorf("stdout missing step: %q", stdout.String())
		}
		if !strings.Contains(stdout.String(), "Signed in to https://r2ware.dev.") {
			t.Errorf("stdout missing confirmation: %q", stdout.String())
		}
		if !strings.Contains(stdout.String(), "Reid Ransom <reid@example.com>") {
			t.Errorf("stdout missing account identity: %q", stdout.String())
		}
		if !strings.Contains(stdout.String(), "Shared Preview") {
			t.Errorf("stdout missing PRD scope phrasing: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "PLAY-2326") {
			t.Errorf("stderr missing approval code: %q", stderr.String())
		}

		rawAuth, err := os.ReadFile(authFile)
		if err != nil {
			t.Fatalf("read auth.json: %v", err)
		}
		for label, text := range map[string]string{
			"stdout":    stdout.String(),
			"stderr":    stderr.String(),
			"auth.json": string(rawAuth),
		} {
			if strings.Contains(text, privateDiagnostic) {
				t.Errorf("%s leaked helper diagnostic", label)
			}
		}
	})

	t.Run("login --json -v --headless emits valid single JSON object and keeps diagnostics on stderr", func(t *testing.T) {
		app, stdout, stderr, authFile, _ := newTestApp(t, auth.ScopePublish, true)
		root := NewRootCommand(app)

		code := ExecuteCommand(root, app, []string{
			"login",
			"--json",
			"-v",
			"--headless",
			"--origin", "https://r2ware.dev/git/expfly.git",
			"--name", "Site Owner",
			"--email", "owner@example.com",
		})
		if code != 0 {
			t.Fatalf("exit code = %d, stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}

		var payload map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
			t.Fatalf("stdout invalid JSON: %v\nraw: %q", err, stdout.String())
		}
		if payload["ok"] != true || payload["command"] != "login" {
			t.Errorf("unexpected envelope: %+v", payload)
		}
		if payload["origin"] != "https://r2ware.dev" {
			t.Errorf("origin = %v", payload["origin"])
		}
		if payload["name"] != "Site Owner" || payload["email"] != "owner@example.com" {
			t.Errorf("identity = (%v, %v)", payload["name"], payload["email"])
		}
		if payload["scope"] != "publish" || payload["headless"] != true {
			t.Errorf("scope/headless = (%v, %v)", payload["scope"], payload["headless"])
		}
		if !strings.Contains(stderr.String(), "https://r2ware.dev/auth/git/approve#PLAY-2326") {
			t.Errorf("missing headless instructions: %q", stderr.String())
		}
		if !strings.Contains(stderr.String(), "[verbose]") {
			t.Errorf("expected verbose diagnostics on stderr, got %q", stderr.String())
		}

		rawAuth, err := os.ReadFile(authFile)
		if err != nil {
			t.Fatalf("read auth.json: %v", err)
		}
		for label, text := range map[string]string{
			"stdout":    stdout.String(),
			"stderr":    stderr.String(),
			"auth.json": string(rawAuth),
		} {
			if strings.Contains(text, privateDiagnostic) {
				t.Errorf("%s leaked helper diagnostic", label)
			}
		}
	})

	t.Run("logout invokes sign-out clears auth.json and succeeds idempotently twice", func(t *testing.T) {
		app, stdout, stderr, authFile, signOutCount := newTestApp(t, auth.ScopePreview, true)

		// First login to populate auth.json.
		if code := ExecuteCommand(NewRootCommand(app), app, []string{"login"}); code != 0 {
			t.Fatalf("login failed with code %d: %s", code, stderr.String())
		}

		// First logout in human mode.
		stdout.Reset()
		stderr.Reset()
		if code := ExecuteCommand(NewRootCommand(app), app, []string{"logout"}); code != 0 {
			t.Fatalf("first logout failed with code %d: %s", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "✓ Signing out of your account") {
			t.Errorf("stdout missing logout step: %q", stdout.String())
		}
		if *signOutCount != 1 {
			t.Errorf("sign-out count = %d, want 1", *signOutCount)
		}

		// Verify auth.json no longer contains https://r2ware.dev.
		data, err := auth.NewStore(authFile).Load()
		if err != nil {
			t.Fatalf("load auth.json: %v", err)
		}
		if _, exists := data.Accounts[auth.DefaultOrigin]; exists {
			t.Errorf("expected origin removed from auth.json")
		}

		// Second logout in --json mode succeeds idempotently.
		stdout.Reset()
		stderr.Reset()
		if code := ExecuteCommand(NewRootCommand(app), app, []string{"logout", "--json"}); code != 0 {
			t.Fatalf("second logout failed with code %d: stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if *signOutCount != 2 {
			t.Errorf("sign-out count = %d, want 2", *signOutCount)
		}

		var payload map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
			t.Fatalf("logout --json invalid JSON: %v\nraw: %q", err, stdout.String())
		}
		if payload["ok"] != true || payload["command"] != "logout" || payload["origin"] != auth.DefaultOrigin || payload["signed_out"] != true {
			t.Errorf("unexpected logout JSON payload: %+v", payload)
		}
	})

	t.Run("invalid origin returns invalid_origin JSON error envelope", func(t *testing.T) {
		app, stdout, stderr, _, _ := newTestApp(t, auth.ScopePreview, true)
		code := ExecuteCommand(NewRootCommand(app), app, []string{"login", "--origin", "http://r2ware.dev", "--json"})
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if stderr.Len() != 0 {
			t.Errorf("stderr should be empty in --json mode, got %q", stderr.String())
		}

		var env output.ErrorEnvelope
		if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
			t.Fatalf("invalid error JSON: %v\nraw: %q", err, stdout.String())
		}
		if env.OK || env.Command != "login" || env.Error.Code != "invalid_origin" {
			t.Errorf("unexpected error envelope: %+v", env)
		}

		// Also verify logout rejects invalid origin with invalid_origin.
		stdout.Reset()
		code = ExecuteCommand(NewRootCommand(app), app, []string{"logout", "--origin", "ftp://r2ware.dev", "--json"})
		if code != 1 {
			t.Fatalf("logout invalid origin exit code = %d, want 1", code)
		}
		env = output.ErrorEnvelope{}
		if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
			t.Fatalf("invalid logout error JSON: %v", err)
		}
		if env.OK || env.Command != "logout" || env.Error.Code != "invalid_origin" {
			t.Errorf("unexpected logout error envelope: %+v", env)
		}
	})
}
