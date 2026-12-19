package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
)

func TestEffectivePushDestination(t *testing.T) {
	const base = "https://team.r2ware.dev:8443/git/"
	for _, mode := range []string{"insteadOf", "pushInsteadOf", "multiple fetch", "multiple push", "embedded newline"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			g := newTestGitEnv(t)
			dir := t.TempDir()
			g.runGit(dir, "init")
			g.runGit(dir, "remote", "add", "origin", base+"site.git")
			switch mode {
			case "insteadOf":
				g.runGit(dir, "remote", "set-url", "origin", "alias:site.git")
				g.runGit(dir, "config", "url."+base+".insteadOf", "alias:")
			case "pushInsteadOf":
				g.runGit(dir, "config", "url.https://secret@example.invalid/.pushInsteadOf", base)
			case "multiple fetch":
				g.runGit(dir, "config", "--add", "remote.origin.url", base+"site.git")
			case "multiple push":
				g.runGit(dir, "config", "--add", "remote.origin.pushurl", base+"site.git")
				g.runGit(dir, "config", "--add", "remote.origin.pushurl", base+"site.git")
			case "embedded newline":
				g.runGit(dir, "config", "remote.origin.url", base+"site.git\nsecret")
			}
			got, err := g.client.PushDestination(t.Context(), dir)
			if mode == "insteadOf" {
				if err != nil || got != base+"site.git" {
					t.Fatalf("effective destination %q, %v", got, err)
				}
			} else if !errors.Is(err, ErrPushDestination) || got != "" || strings.Contains(err.Error(), "secret") {
				t.Fatalf("unexpected destination %q, %v", got, err)
			}
		})
	}
}

// Intercept the tip lookup to model a concurrent configuration change.
type destinationRunner struct {
	execx.Runner
	t      *testing.T
	lookup func(*execx.Result)
}

func (r destinationRunner) Run(ctx context.Context, spec execx.Spec) (execx.Result, error) {
	if slices.Contains(spec.Args, "push") || slices.Contains(spec.Args, "fetch") || (spec.Args[0] == "ls-remote" && r.lookup == nil) {
		r.t.Fatalf("unexpected network operation %v", spec.Args)
	}
	res, err := r.Runner.Run(ctx, spec)
	if spec.Args[0] == "ls-remote" {
		r.lookup(&res)
	}
	return res, err
}

func TestDestinationDriftBeforeSaveAndVerification(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	bare := g.initBareRepo("site.git", "main", false)
	dir := g.snapshotDir(bare)
	s := g.snapshot(dir)
	ctx := t.Context()
	g.client.runner = destinationRunner{Runner: g.client.runner, t: t}
	if err := g.client.VerifyLocal(ctx, dir, s); err != nil {
		t.Fatal(err)
	}
	g.runGit(dir, "remote", "set-url", "origin", "file://"+bare)
	if g.snapshot(dir).Origin != s.Origin {
		t.Fatal("fixture requires equivalent normalized URLs")
	}
	if err := g.client.VerifyLocal(ctx, dir, s); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("local verification: %v", err)
	}
	if err := g.client.VerifyDeploy(ctx, dir, s); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("remote verification: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "edit"), []byte("draft"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, created, err := g.client.SaveWorkingVersion(ctx, dir, s, "edit"); created || !errors.Is(err, ErrWorkspaceChanged) || g.runGit(dir, "diff", "--cached", "--name-only") != "" {
		t.Fatalf("save: created=%v err=%v", created, err)
	}
}

func TestRecheckAfterTipLookup(t *testing.T) {
	for _, mode := range []string{"share", "live", "verify", "duplicate tip"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			g := newTestGitEnv(t)
			bare := g.initBareRepo("site.git", "main", false)
			dir := g.snapshotDir(bare)
			if mode != "share" {
				g.runGit(dir, "switch", "main")
			}
			s := g.snapshot(dir)
			g.client.runner = destinationRunner{Runner: g.client.runner, t: t, lookup: func(res *execx.Result) {
				if mode == "duplicate tip" {
					res.Stdout += s.Revision + "\trefs/heads/main\n"
				} else {
					g.runGit(dir, "remote", "set-url", "origin", "file://"+bare)
				}
			}}
			state, want := PushNotAttempted, ErrWorkspaceChanged
			var err error
			switch mode {
			case "share":
				state, err = g.client.Push(t.Context(), dir, s, true)
			case "live":
				state, err = g.client.PushPublication(t.Context(), dir, s, bare, "")
			default:
				if mode == "duplicate tip" {
					want = ErrGitCommand
				}
				err = g.client.VerifyDeploy(t.Context(), dir, s)
			}
			if state != PushNotAttempted || !errors.Is(err, want) {
				t.Fatalf("unexpected result: %s %v", state, err)
			}
		})
	}
}
