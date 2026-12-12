package auth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

const decisionID = "32317240-4c86-4a90-beb2-b2d5edf55617"

func TestPublishDecision(t *testing.T) {
	for _, s := range []string{
		"", "null", "[]", "{}", `{"mode":"once"}`, `{"mode":"preview"}`, `{"Mode":"publish"}`,
		`{"mode":"publish","intent_id":null}`, `{"mode":"publish"} {}`, `{"mode":"publish","token":"secret"}`,
		`{"mode":"once","intent_id":"bad"}`, `{"mode":"once","intent_id":"32317240-4c86-1a90-beb2-b2d5edf55617"}`,
		`{"mode":"once","\u006dode":"publish"}`, `{"mode":"publish","intent_id":"` + decisionID + `"}`,
	} {
		if id, err := parsePublishDecision(s); !errors.Is(err, ErrApprovalUnavailable) || id != "" {
			t.Fatalf("accepted invalid response %q", s)
		}
	}
}

func TestApprovePublishInstructions(t *testing.T) {
	const review = DefaultOrigin + "/auth/git/publish/" + decisionID
	var out, diag bytes.Buffer
	p := output.New(output.Options{JSON: true, Verbose: true, Stdout: &out, Stderr: &diag})
	r := newFakeRunner(map[string]string{credentialHelperBinary: "/bin/helper"}, func(spec execx.Spec, call recordedCall) (execx.Result, error) {
		if v, _ := execx.EnvValue(call.Env, envNoBrowser); v != "1" {
			t.Fatal("expected headless approval")
		}
		for _, fragment := range []string{"diagnostic secret\nhttps://evil.example/auth/git/publish/" + decisionID + "\n", review + "?secret\n" + review[:25], review[25:] + "\n"} {
			_, _ = io.WriteString(spec.StderrWriter, fragment)
		}
		if diag.String() != "Review this live publication in your browser\n"+review+"\n" {
			t.Fatalf("unexpected instructions while waiting: %q", diag.String())
		}
		return execx.Result{Stdout: `{"intent_id":"` + decisionID + `","mode":"once"}`}, nil
	})
	m := New(Options{Printer: p, Runner: r, GOOS: "linux", Env: []string{"HOME=" + t.TempDir()}})
	id, err := m.ApprovePublish(t.Context(), DefaultOrigin, PublishRequest{})
	if err != nil || id != decisionID || out.Len() != 0 || strings.Count(diag.String(), review) != 1 {
		t.Fatalf("approval failed: %v %s %s", err, out.String(), diag.String())
	}
}

func TestApprovePublishFailure(t *testing.T) {
	for _, tc := range []struct {
		name, diagnostic string
		want             error
	}{
		{"missing", "", ErrApprovalUnavailable},
		{"unsupported", "usage: secret", ErrApprovalUnavailable},
		{"expired", "r2ware: live publication approval expired", ErrApprovalExpired},
		{"denied", "r2ware: live publication denied", ErrApprovalDenied},
		{"signed out", "r2ware: sign in before requesting live publication", ErrApprovalUnavailable},
		{"truncated", "", ErrApprovalUnavailable},
		{"inconsistent", "", ErrApprovalUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newFakeRunner(map[string]string{credentialHelperBinary: "/bin/helper"}, func(spec execx.Spec, call recordedCall) (execx.Result, error) {
				if tc.name == "missing" {
					t.Fatal("ran missing helper")
				}
				res := execx.Result{Stdout: `{"mode":"publish"}`, Stderr: tc.diagnostic + "\n", ExitCode: 1}
				if tc.name == "inconsistent" {
					_, _ = io.WriteString(spec.StderrWriter, DefaultOrigin+"/auth/git/publish/"+decisionID+"\n")
					res.ExitCode = 0
				}
				if tc.name == "truncated" {
					res.ExitCode = 0
					res.StdoutTruncated = true
				}
				return res, nil
			})
			if tc.name == "missing" {
				r.paths = nil
			}
			m := New(Options{Runner: r, Printer: output.New(output.Options{Stderr: io.Discard}), Env: []string{"HOME=" + t.TempDir()}})
			if _, err := m.ApprovePublish(t.Context(), DefaultOrigin, PublishRequest{}); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

type cancelOnNotice struct{ cancel context.CancelFunc }

func (w cancelOnNotice) Write(p []byte) (int, error) { w.cancel(); return len(p), nil }

func TestApprovePublishCancelsPendingReview(t *testing.T) {
	home := t.TempDir()
	script := `#!/bin/sh
trap 'touch "$HOME/cancelled"; exit 1' TERM
echo 'https://r2ware.dev/auth/git/publish/` + decisionID + `' >&2
while :; do sleep 1; done
`
	if err := os.WriteFile(filepath.Join(home, credentialHelperBinary), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	p := output.New(output.Options{Stderr: cancelOnNotice{cancel}})
	m := New(Options{Printer: p, Env: []string{"HOME=" + home, "PATH=" + home + ":/usr/bin:/bin"}})
	if _, err := m.ApprovePublish(ctx, DefaultOrigin, PublishRequest{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "cancelled")); err != nil {
		t.Fatal("pending review was not cancelled", err)
	}
}
