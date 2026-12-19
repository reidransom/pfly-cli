package misex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

const deployJSON = `{"url":"https://site.test","branch":"edits","environment":"preview","extra":true}`

func deployOptions() DeployOptions {
	return DeployOptions{
		Revision: strings.Repeat("b", 40), Branch: "edits", Environment: "preview", Timeout: DefaultDeployTimeout,
	}
}

func TestRunDeployInvocation(t *testing.T) {
	dir := genericRoot(t)
	opts := deployOptions()
	runner := &fakeRunner{fn: func(ctx context.Context, spec execx.Spec) (execx.Result, error) {
		end, ok := ctx.Deadline()
		if !ok || time.Until(end) > 10*time.Minute || time.Until(end) < 9*time.Minute {
			t.Fatalf("unexpected deadline %v", end)
		}
		if spec.Name != "/bin/mise" || spec.Dir != dir || spec.CaptureLimit <= 0 ||
			!reflect.DeepEqual(spec.Args, []string{"run", "--quiet", "--output", "interleave", "deploy"}) {
			t.Fatalf("spec %+v", spec)
		}
		env := execx.MergeEnv(spec.Env, spec.ExtraEnv...)
		for name, want := range map[string]string{
			"PFLY_BRANCH": "edits", "PFLY_REVISION": opts.Revision, "PFLY_ENVIRONMENT": "preview", "KEEP": "yes",
		} {
			if got, _ := execx.EnvValue(env, name); got != want {
				t.Fatalf("%s=%q, want %q", name, got, want)
			}
		}
		return execx.Result{Stdout: deployJSON + "\n"}, nil
	}}
	client := New(Options{Runner: runner, MisePath: "/bin/mise", Env: []string{"KEEP=yes", "PFLY_BRANCH=other"}})
	result, err := client.RunDeploy(t.Context(), dir, opts)
	if err != nil || result != (DeployResult{URL: "https://site.test", Branch: "edits", Environment: "preview"}) {
		t.Fatalf("result %+v, %v", result, err)
	}
	for _, timeout := range []time.Duration{0, -1} {
		opts.Timeout = timeout
		if _, err := client.RunDeploy(t.Context(), dir, opts); !errors.Is(err, ErrDeployFailed) {
			t.Fatalf("timeout %s, err %v", timeout, err)
		}
	}
	if len(runner.calls) != 1 {
		t.Fatal("invalid timeout invoked mise")
	}
}

func TestRunDeployRejectsUnverifiedResponses(t *testing.T) {
	for name, stdout := range map[string]string{
		"missing": "", "invalid": "secret-stdout", "extra JSON": deployJSON + "{}",
		"extra text": deployJSON + " progress", "missing branch": `{"url":"https://site.test","environment":"preview"}`,
		"missing env":  `{"url":"https://site.test","branch":"edits"}`,
		"missing URL":  `{"environment":"preview","branch":"edits"}`,
		"wrong scheme": strings.ReplaceAll(deployJSON, "https", "ftp"),
		"credentials":  strings.ReplaceAll(deployJSON, "site.test", "user:secret-stdout@site.test"),
		"wrong branch": strings.ReplaceAll(deployJSON, "edits", "preview"),
		"wrong env":    strings.ReplaceAll(deployJSON, "preview", "live"),
		"truncated":    deployJSON,
	} {
		t.Run(name, func(t *testing.T) {
			runner := &fakeRunner{fn: func(context.Context, execx.Spec) (execx.Result, error) {
				return execx.Result{Stdout: stdout, StdoutTruncated: name == "truncated"}, nil
			}}
			result, err := New(Options{Runner: runner}).RunDeploy(t.Context(), genericRoot(t), deployOptions())
			var e *Error
			if result.URL != "" || !errors.Is(err, ErrDeployUnverified) || !errors.As(err, &e) ||
				e.Code != CodeDeployUnverified || strings.Contains(e.Error(), "secret-stdout") {
				t.Fatalf("result %+v, error %v", result, err)
			}
		})
	}
}

func TestRunDeployStreamsRedactedLinesOnceBeforeExit(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		t.Run(fmt.Sprint(jsonMode), func(t *testing.T) {
			var out, diag bytes.Buffer
			p := output.New(output.Options{Stdout: &out, Stderr: &diag, JSON: jsonMode, Verbose: true})
			runner := &fakeRunner{fn: func(_ context.Context, spec execx.Spec) (execx.Result, error) {
				for _, fragment := range []string{"Approve now\r\nAuthorization: Bea", "rer hidden-value\ngita", "t_hidden-value\nprivate-", "literal\n"} {
					_, _ = io.WriteString(spec.StderrWriter, fragment)
				}
				if !strings.Contains(diag.String(), "Approve now\n") {
					t.Fatal("approval prompt was buffered")
				}
				_, _ = io.WriteString(spec.StderrWriter, "password="+strings.Repeat("x", 128<<10))
				_, _ = io.WriteString(spec.StderrWriter, "hidden-value\nfinal partial")
				return execx.Result{Stdout: deployJSON, Stderr: "Approve now", ExitCode: 7}, errors.New("exit status 7")
			}}
			client := New(Options{Runner: runner, Printer: p, Env: []string{"DASH_API_TOKEN=private-literal"}})
			result, err := client.RunDeploy(t.Context(), genericRoot(t), deployOptions())
			var e *Error
			if result.URL != "" || !errors.Is(err, ErrDeployFailed) || !errors.As(err, &e) || e.Code != CodeDeployFailed {
				t.Fatalf("result %+v, error %v", result, err)
			}
			if err := p.Error("share", e.Code, e.Message, e.Details); err != nil {
				t.Fatal(err)
			}
			if jsonMode && !json.Valid(out.Bytes()) || !jsonMode && out.Len() != 0 {
				t.Fatalf("unexpected stdout %q", out.String())
			}
			got := out.String() + diag.String()
			if strings.Count(got, "Approve now") != 1 || strings.Count(got, "final partial") != 1 || len(got) > 1024 ||
				strings.Contains(got, "hidden-value") || strings.Contains(got, "private-literal") {
				t.Fatalf("unsafe or duplicated output (length %d)", len(got))
			}
		})
	}
}

func TestRunDeployInterrupted(t *testing.T) {
	root := genericRoot(t)
	script := filepath.Join(root, "mise")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 8 & wait\n"), 0755); err != nil {
		t.Fatal(err)
	}
	client := New(Options{MisePath: script})
	opts := deployOptions()
	opts.Timeout = 100 * time.Millisecond
	start := time.Now()
	_, err := client.RunDeploy(t.Context(), root, opts)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrDeployUnverified) || time.Since(start) > 2*time.Second {
		t.Fatalf("timeout after %s, error %v", time.Since(start), err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.RunDeploy(ctx, root, opts); !errors.Is(err, context.Canceled) || !errors.Is(err, ErrDeployUnverified) {
		t.Fatalf("cancellation error %v", err)
	}
}
