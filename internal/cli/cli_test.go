package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/gitx"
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

func assertJSONError(t *testing.T, stdout, command, code, message, details string) {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	want := map[string]any{"code": code, "message": message}
	if details != "" {
		want["details"] = details
	}
	if env["ok"] != false || env["command"] != command || !reflect.DeepEqual(env["error"], want) {
		t.Fatalf("want %s error %#v, got %s", command, want, stdout)
	}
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

	const message = "Could not complete the sample."
	const detail = "stderr: password=[REDACTED]"
	cliErr := WrapError("sample_failed", message, sentinel).
		WithDetails("stderr: password=verysecret").WithExitCode(3)
	if !errors.Is(cliErr, sentinel) {
		t.Fatal("CLIError.Unwrap() did not expose wrapped sentinel")
	}
	for _, tc := range []struct {
		name   string
		flags  []string
		json   bool
		stderr string
	}{
		{"default", nil, false, "Error: " + message + "\n"},
		{"short verbose", []string{"-v"}, false, "Error: " + message + "\n" + detail + "\n"},
		{"verbose", []string{"--verbose"}, false, "Error: " + message + "\n" + detail + "\n"},
		{"json", []string{"--json"}, true, ""},
		{"json verbose", []string{"--json", "--verbose"}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, root, stdout, stderr := newFailingCLI(cliErr)
			code := ExecuteCommand(root, app, append([]string{"sample"}, tc.flags...))
			if code != 3 || stderr.String() != tc.stderr {
				t.Fatalf("exit %d, stderr %q; want 3, %q", code, stderr, tc.stderr)
			}
			if tc.json {
				assertJSONError(t, stdout.String(), "sample", "sample_failed", message, detail)
			} else if stdout.Len() != 0 {
				t.Fatalf("unexpected stdout: %q", stdout)
			}
		})
	}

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

func TestExecuteDeploymentError(t *testing.T) {
	const recovery = "Check the working version and your connection before running pfly share again."
	const diagnostic = "remote: password=verysecret"
	cause := &gitx.Error{Code: gitx.CodePushRejected, Message: "Origin rejected the push."}
	failure := WrapError(cause.Code, "Save failed.", cause).WithDetails(diagnostic).WithExitCode(4)
	for _, flags := range [][]string{nil, {"--verbose"}, {"--json"}, {"--json", "--verbose"}} {
		var stdout, stderr bytes.Buffer
		app := &App{Stdout: &stdout, Stderr: &stderr}
		root := NewRootCommand(app)
		root.AddCommand(&cobra.Command{
			Use: "sample",
			RunE: func(_ *cobra.Command, _ []string) error {
				r := newDeploymentReport()
				r.Push, r.Recovery = gitx.PushRejected, recovery
				return r.render(app.Printer, "share", failure)
			},
		})
		code := ExecuteCommand(root, app, append([]string{"sample"}, flags...))
		if code != 4 || failure.Silent || failure.Message != "Save failed." || failure.Details != diagnostic {
			t.Fatalf("%v: exit %d, original error %+v", flags, code, *failure)
		}
		if app.Flags.JSON {
			assertJSONError(t, stdout.String(), "share", "push_rejected", "Your online changes were rejected.", "")
			var report deploymentReport
			if json.Unmarshal(stdout.Bytes(), &report) != nil || report.Recovery != recovery || stderr.Len() != 0 {
				t.Fatalf("%v: stdout %q, stderr %q", flags, stdout, stderr)
			}
			continue
		}
		diag := stderr.String()
		if stdout.Len() != 0 || strings.Count(diag, "Error: ") != 1 || strings.Count(diag, recovery) != 1 ||
			strings.Contains(diag, "verysecret") || strings.Contains(diag, "remote:") != app.Flags.Verbose ||
			app.Flags.Verbose && strings.Count(diag, "remote: password=[REDACTED]") != 1 {
			t.Fatalf("%v: stdout %q, stderr %q", flags, stdout, stderr)
		}
	}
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
