package browser

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

type fakeRunner struct {
	calls []execx.Spec
	fn    func(ctx context.Context, spec execx.Spec) (execx.Result, error)
}

func (f *fakeRunner) Run(ctx context.Context, spec execx.Spec) (execx.Result, error) {
	specCopy := spec
	if spec.Args != nil {
		specCopy.Args = append([]string(nil), spec.Args...)
	}
	f.calls = append(f.calls, specCopy)
	if f.fn != nil {
		return f.fn(ctx, specCopy)
	}
	return execx.Result{}, nil
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	return file, nil
}

func TestOSOpener_PlatformDispatch(t *testing.T) {
	cases := []struct {
		name    string
		goos    string
		wantCmd string
	}{
		{name: "darwin uses open", goos: "darwin", wantCmd: "open"},
		{name: "linux uses xdg-open", goos: "linux", wantCmd: "xdg-open"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{}
			opener := New(Options{
				Runner: runner,
				GOOS:   tc.goos,
				Getenv: func(string) string { return "" },
			})

			targetURL := "http://127.0.0.1:4000"
			if err := opener.Open(context.Background(), targetURL); err != nil {
				t.Fatalf("Open returned unexpected error: %v", err)
			}

			if len(runner.calls) != 1 {
				t.Fatalf("expected 1 runner call, got %d", len(runner.calls))
			}
			call := runner.calls[0]
			if call.Name != tc.wantCmd {
				t.Fatalf("expected command %q, got %q", tc.wantCmd, call.Name)
			}
			if !reflect.DeepEqual(call.Args, []string{targetURL}) {
				t.Fatalf("expected args [%s], got %v", targetURL, call.Args)
			}
		})
	}
}

func TestOSOpener_UnsupportedGOOS(t *testing.T) {
	runner := &fakeRunner{}
	opener := &OSOpener{
		Runner: runner,
		GOOS:   "plan9",
		Getenv: func(string) string { return "" },
	}

	err := opener.Open(context.Background(), "http://127.0.0.1:4000")
	if err == nil {
		t.Fatal("expected error for unsupported GOOS, got nil")
	}
	if len(runner.calls) != 0 {
		t.Fatalf("expected no runner calls for unsupported GOOS, got %d", len(runner.calls))
	}
}

func TestOSOpener_DisabledNoOps(t *testing.T) {
	t.Run("Disabled flag", func(t *testing.T) {
		runner := &fakeRunner{}
		opener := &OSOpener{
			Runner:   runner,
			GOOS:     "darwin",
			Disabled: true,
			Getenv:   func(string) string { return "" },
		}
		if err := opener.Open(context.Background(), "http://127.0.0.1:4000"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(runner.calls) != 0 {
			t.Fatalf("expected no runner calls when Disabled=true, got %d", len(runner.calls))
		}
	})

	t.Run("--no-browser option", func(t *testing.T) {
		runner := &fakeRunner{}
		opener := New(Options{
			Runner:    runner,
			GOOS:      "linux",
			NoBrowser: true,
			Getenv:    func(string) string { return "" },
		})
		if err := opener.Open(context.Background(), "http://127.0.0.1:4000"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(runner.calls) != 0 {
			t.Fatalf("expected no runner calls when NoBrowser=true, got %d", len(runner.calls))
		}
	})

	t.Run("--json option", func(t *testing.T) {
		runner := &fakeRunner{}
		opener := New(Options{
			Runner: runner,
			GOOS:   "darwin",
			JSON:   true,
			Getenv: func(string) string { return "" },
		})
		if err := opener.Open(context.Background(), "http://127.0.0.1:4000"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(runner.calls) != 0 {
			t.Fatalf("expected no runner calls when JSON=true, got %d", len(runner.calls))
		}
	})

	t.Run("printer in JSON mode", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		printer := output.New(output.Options{Stdout: &stdout, Stderr: &stderr, JSON: true})
		runner := &fakeRunner{}
		opener := &OSOpener{
			Runner:  runner,
			Printer: printer,
			GOOS:    "linux",
			Getenv:  func(string) string { return "" },
		}
		if err := opener.Open(context.Background(), "http://127.0.0.1:4000"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(runner.calls) != 0 {
			t.Fatalf("expected no runner calls when printer is JSON mode, got %d", len(runner.calls))
		}
	})

	t.Run("R2WARE_GIT_NO_BROWSER=1 via Getenv", func(t *testing.T) {
		runner := &fakeRunner{}
		opener := New(Options{
			Runner: runner,
			GOOS:   "linux",
			Getenv: func(k string) string {
				if k == EnvNoBrowser {
					return "1"
				}
				return ""
			},
		})
		if err := opener.Open(context.Background(), "http://127.0.0.1:4000"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(runner.calls) != 0 {
			t.Fatalf("expected no runner calls when R2WARE_GIT_NO_BROWSER=1, got %d", len(runner.calls))
		}
	})

	t.Run("R2WARE_GIT_NO_BROWSER=1 via Env slice", func(t *testing.T) {
		runner := &fakeRunner{}
		opener := New(Options{
			Runner: runner,
			GOOS:   "darwin",
			Env:    []string{"PATH=/usr/bin", EnvNoBrowser + "=1"},
		})
		if err := opener.Open(context.Background(), "http://127.0.0.1:4000"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(runner.calls) != 0 {
			t.Fatalf("expected no runner calls when Env has R2WARE_GIT_NO_BROWSER=1, got %d", len(runner.calls))
		}
	})

	t.Run("R2WARE_GIT_NO_BROWSER=1 via process environment", func(t *testing.T) {
		t.Setenv(EnvNoBrowser, "1")
		runner := &fakeRunner{}
		opener := New(Options{
			Runner: runner,
			GOOS:   "darwin",
		})
		if err := opener.Open(context.Background(), "http://127.0.0.1:4000"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(runner.calls) != 0 {
			t.Fatalf("expected no runner calls when process env sets R2WARE_GIT_NO_BROWSER=1, got %d", len(runner.calls))
		}
	})

	t.Run("R2WARE_GIT_NO_BROWSER=0 still opens", func(t *testing.T) {
		runner := &fakeRunner{}
		opener := New(Options{
			Runner: runner,
			GOOS:   "linux",
			Getenv: func(k string) string {
				if k == EnvNoBrowser {
					return "0"
				}
				return ""
			},
		})
		if err := opener.Open(context.Background(), "http://127.0.0.1:4000"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(runner.calls) != 1 || runner.calls[0].Name != "xdg-open" {
			t.Fatalf("expected xdg-open invocation when R2WARE_GIT_NO_BROWSER=0, got %+v", runner.calls)
		}
	})
}

func TestOSOpener_InvalidURL(t *testing.T) {
	runner := &fakeRunner{}
	opener := New(Options{
		Runner: runner,
		GOOS:   "linux",
		Getenv: func(string) string { return "" },
	})

	for _, bad := range []string{
		"",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"http://",
		"http://127.0.0.1:4000 with space",
	} {
		if err := opener.Open(context.Background(), bad); err == nil {
			t.Errorf("expected error for invalid URL %q, got nil", bad)
		}
	}
	if len(runner.calls) != 0 {
		t.Fatalf("expected zero runner calls for invalid URLs, got %d", len(runner.calls))
	}
}

func TestOSOpener_CommandErrorRedacted(t *testing.T) {
	runner := &fakeRunner{
		fn: func(_ context.Context, _ execx.Spec) (execx.Result, error) {
			return execx.Result{
				ExitCode: 1,
				Stderr:   "xdg-open failed Authorization: Bearer browser_secret_123",
			}, errors.New("exit status 1")
		},
	}

	opener := New(Options{
		Runner: runner,
		GOOS:   "linux",
		Getenv: func(string) string { return "" },
	})

	err := opener.Open(context.Background(), "http://127.0.0.1:4000")
	if err == nil {
		t.Fatal("expected error when launcher fails, got nil")
	}
	if strings.Contains(err.Error(), "browser_secret_123") {
		t.Fatalf("expected secret to be redacted, got %q", err.Error())
	}
	if !strings.Contains(err.Error(), output.RedactedPlaceholder) {
		t.Fatalf("expected redacted placeholder in error, got %q", err.Error())
	}
}

func TestShouldDisable(t *testing.T) {
	noEnv := func(string) string { return "" }
	envOne := func(k string) string {
		if k == EnvNoBrowser {
			return "1"
		}
		return ""
	}

	if ShouldDisable(false, false, noEnv) {
		t.Fatal("expected false when no flags or env set")
	}
	if !ShouldDisable(true, false, noEnv) {
		t.Fatal("expected true when noBrowser=true")
	}
	if !ShouldDisable(false, true, noEnv) {
		t.Fatal("expected true when jsonMode=true")
	}
	if !ShouldDisable(false, false, envOne) {
		t.Fatal("expected true when R2WARE_GIT_NO_BROWSER=1")
	}
}
