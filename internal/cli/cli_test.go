package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/output"
)

func TestRootPersistentFlagsAndNoBrowser(t *testing.T) {
	env := map[string]string{}
	app := &App{
		Stdout: &bytes.Buffer{},
		Stderr: &bytes.Buffer{},
		Getenv: func(k string) string { return env[k] },
	}
	root := NewRootCommand(app)

	for _, name := range []string{"json", "verbose", "no-browser"} {
		if root.PersistentFlags().Lookup(name) == nil {
			t.Fatalf("missing persistent flag --%s", name)
		}
	}
	if root.PersistentFlags().ShorthandLookup("v") == nil {
		t.Fatalf("missing -v shorthand for --verbose")
	}

	if app.NoBrowser() {
		t.Fatalf("expected NoBrowser() == false by default")
	}

	env["R2WARE_GIT_NO_BROWSER"] = "1"
	if !app.NoBrowser() {
		t.Fatalf("expected NoBrowser() == true when R2WARE_GIT_NO_BROWSER=1")
	}

	env["R2WARE_GIT_NO_BROWSER"] = ""
	app.Flags.NoBrowser = true
	if !app.NoBrowser() {
		t.Fatalf("expected NoBrowser() == true when --no-browser is set")
	}
}

func TestExecuteHumanAndJSONWithVerbose(t *testing.T) {
	newTestCLI := func() (*App, *cobra.Command, *bytes.Buffer, *bytes.Buffer) {
		var stdout, stderr bytes.Buffer
		app := &App{
			Stdout: &stdout,
			Stderr: &stderr,
			Getenv: func(string) string { return "" },
		}
		root := NewRootCommand(app)
		root.AddCommand(&cobra.Command{
			Use: "sample",
			RunE: func(_ *cobra.Command, _ []string) error {
				app.Printer.Step("Starting Local Preview")
				app.Printer.Verbosef("running mise with Authorization: Bearer r2g_tok123")
				if app.Printer.IsJSON() {
					return app.Printer.SuccessJSON("sample", map[string]any{
						"local_preview_url":    "http://127.0.0.1:4000",
						"live_website_changed": false,
					})
				}
				app.Printer.Line("Local Preview: http://127.0.0.1:4000")
				return nil
			},
		})
		return app, root, &stdout, &stderr
	}

	t.Run("human default", func(t *testing.T) {
		app, root, stdout, stderr := newTestCLI()
		code := ExecuteCommand(root, app, []string{"sample"})
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		want := "✓ Starting Local Preview\nLocal Preview: http://127.0.0.1:4000\n"
		if stdout.String() != want {
			t.Fatalf("stdout = %q, want %q", stdout.String(), want)
		}
		if stderr.Len() != 0 {
			t.Fatalf("stderr = %q, want empty", stderr.String())
		}
	})

	t.Run("json and verbose combined keeps stdout valid JSON", func(t *testing.T) {
		app, root, stdout, stderr := newTestCLI()
		code := ExecuteCommand(root, app, []string{"sample", "--json", "-v"})
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}

		var payload map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
			t.Fatalf("stdout is not valid JSON: %v\nraw: %q", err, stdout.String())
		}
		if payload["ok"] != true || payload["command"] != "sample" {
			t.Fatalf("unexpected payload: %+v", payload)
		}
		if payload["local_preview_url"] != "http://127.0.0.1:4000" {
			t.Errorf("local_preview_url = %v", payload["local_preview_url"])
		}
		if !strings.Contains(stderr.String(), "[verbose] running mise with Authorization: Bearer [REDACTED]") {
			t.Errorf("stderr = %q, want redacted verbose output", stderr.String())
		}
		if strings.Contains(stderr.String(), "r2g_tok123") {
			t.Errorf("stderr leaked token: %q", stderr.String())
		}
	})
}

func TestExecuteErrorPropagationAndJSONEnvelope(t *testing.T) {
	sentinel := errors.New("underlying failure")

	newFailingCLI := func(errToReturn error) (*App, *cobra.Command, *bytes.Buffer, *bytes.Buffer) {
		var stdout, stderr bytes.Buffer
		app := &App{
			Stdout: &stdout,
			Stderr: &stderr,
			Getenv: func(string) string { return "" },
		}
		root := NewRootCommand(app)
		root.AddCommand(&cobra.Command{
			Use: "sample",
			RunE: func(_ *cobra.Command, _ []string) error {
				return errToReturn
			},
		})
		return app, root, &stdout, &stderr
	}

	t.Run("CLIError in JSON mode propagates custom exit code", func(t *testing.T) {
		cliErr := WrapError("preview_failed", "Could not start Local Preview.", sentinel).
			WithDetails("stderr: password=verysecret").
			WithExitCode(2)
		if !errors.Is(cliErr, sentinel) {
			t.Fatalf("CLIError.Unwrap() did not expose wrapped sentinel")
		}

		app, root, stdout, stderr := newFailingCLI(cliErr)
		code := ExecuteCommand(root, app, []string{"sample", "--json"})
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		if stderr.Len() != 0 {
			t.Fatalf("stderr should be empty in --json mode, got %q", stderr.String())
		}

		var env output.ErrorEnvelope
		if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
			t.Fatalf("stdout invalid JSON: %v\nraw: %q", err, stdout.String())
		}
		if env.OK {
			t.Errorf("env.OK = true, want false")
		}
		if env.Command != "sample" {
			t.Errorf("env.Command = %q, want sample", env.Command)
		}
		if env.Error.Code != "preview_failed" {
			t.Errorf("env.Error.Code = %q, want preview_failed", env.Error.Code)
		}
		if env.Error.Message != "Could not start Local Preview." {
			t.Errorf("env.Error.Message = %q", env.Error.Message)
		}
		if env.Error.Details != "stderr: password=[REDACTED]" {
			t.Errorf("env.Error.Details = %q, want redacted details", env.Error.Details)
		}
	})

	t.Run("CLIError in human mode writes redacted stderr and propagates exit code", func(t *testing.T) {
		cliErr := NewError("dirty_worktree", "Your website has unsaved changes.").
			WithDetails("token r2r_hidden99").
			WithExitCode(3)

		app, root, stdout, stderr := newFailingCLI(cliErr)
		code := ExecuteCommand(root, app, []string{"sample"})
		if code != 3 {
			t.Fatalf("exit code = %d, want 3", code)
		}
		if stdout.Len() != 0 {
			t.Fatalf("stdout = %q, want empty", stdout.String())
		}
		if !strings.Contains(stderr.String(), "Error: Your website has unsaved changes.") {
			t.Errorf("stderr missing message: %q", stderr.String())
		}
		if !strings.Contains(stderr.String(), "token [REDACTED]") {
			t.Errorf("stderr missing redacted details: %q", stderr.String())
		}
		if strings.Contains(stderr.String(), "r2r_hidden99") {
			t.Errorf("stderr leaked token: %q", stderr.String())
		}
	})

	t.Run("flag parse error with --json emits JSON error envelope", func(t *testing.T) {
		app, root, stdout, stderr := newFailingCLI(nil)
		code := ExecuteCommand(root, app, []string{"--unknown-flag", "--json"})
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if stderr.Len() != 0 {
			t.Fatalf("stderr = %q, want empty", stderr.String())
		}
		var env output.ErrorEnvelope
		if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
			t.Fatalf("stdout invalid JSON: %v\nraw: %q", err, stdout.String())
		}
		if env.OK || env.Error.Code != "cli_error" {
			t.Fatalf("unexpected error envelope: %+v", env)
		}
	})
}

func TestVersionFlagDoesNotConflictWithVerbose(t *testing.T) {
	orig := Version
	Version = "1.2.3"
	t.Cleanup(func() { Version = orig })

	var stdout, stderr bytes.Buffer
	app := &App{
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: func(string) string { return "" },
	}
	root := NewRootCommand(app)

	if root.Flags().ShorthandLookup("v") != nil {
		t.Fatalf("local flags should not claim -v shorthand")
	}

	code := ExecuteCommand(root, app, []string{"--version"})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "1.2.3") {
		t.Fatalf("stdout = %q, want version 1.2.3", stdout.String())
	}
}
