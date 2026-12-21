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

func TestResolveRemote(t *testing.T) {
	const (
		site  = "https://team.r2ware.dev/git/site.git"
		forge = "https://forge.example.com/site.git"
	)
	for _, tt := range []struct {
		name, origin, pfly, repository, want string
	}{
		{"unmanaged", forge, site, "", "origin"},
		{"origin only", site, "", site, "origin"},
		{"origin matches", site, forge, site, "origin"},
		{"fallback", forge, site, site, "pfly"},
		{"no origin", "", site, site, "pfly"},
		{"rewritten", forge, "dash:site.git", site, "pfly"},
		{"ambiguous", site, site, site, ""},
		{"neither", forge, site + "/", site, ""},
		{"missing", "", "", site, ""},
		{"non-https", forge, "http://team.r2ware.dev/git/site.git", site, ""},
		{"push mismatch", forge, site, site, ""},
		{"multiple push", forge, site, site, ""},
		{"multiple fetch", forge, site, site, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			g := newTestGitEnv(t)
			dir := t.TempDir()
			g.runGit(dir, "init")
			if tt.origin != "" {
				g.runGit(dir, "remote", "add", "origin", tt.origin)
			}
			if tt.pfly != "" {
				g.runGit(dir, "remote", "add", "pfly", tt.pfly)
			}
			switch tt.name {
			case "rewritten":
				g.runGit(dir, "config", "url.https://team.r2ware.dev/git/.insteadOf", "dash:")
			case "push mismatch":
				g.runGit(dir, "config", "url.https://secret@example.invalid/.pushInsteadOf", site)
			case "multiple push":
				g.runGit(dir, "config", "--add", "remote.pfly.pushurl", site)
				g.runGit(dir, "config", "--add", "remote.pfly.pushurl", site)
			case "multiple fetch":
				g.runGit(dir, "config", "--add", "remote.pfly.url", site)
			}
			got, err := g.client.ResolveRemote(t.Context(), dir, tt.repository)
			if got != tt.want || (tt.want != "" && err != nil) ||
				(tt.want == "" && (!errors.Is(err, ErrPushDestination) || strings.Contains(err.Error(), "secret"))) {
				t.Fatalf("got %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestManagedSnapshotPinsRemote(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	ctx := t.Context()
	bare := g.initBareRepo("site.git", "main", false)
	dir := g.snapshotDir(bare)
	g.runGit(dir, "remote", "rename", "origin", "pfly")
	g.runGit(dir, "remote", "add", "origin", "forge")
	s, err := g.client.SnapshotWithContract(ctx, dir, bare)
	if err != nil || s.Remote != "pfly" || s.ComparisonRef != "pfly/main" {
		t.Fatalf("unexpected managed snapshot: %+v, %v", s, err)
	}
	for _, remote := range []string{"", "--help", "elsewhere"} {
		invalid := s
		invalid.Remote = remote
		if _, err := g.client.VerifyDestination(ctx, dir, invalid); !errors.Is(err, ErrPushDestination) {
			t.Fatalf("invalid name %q: %v", remote, err)
		}
	}
	g.client.runner = destinationRunner{Runner: g.client.runner, t: t}
	g.runGit(dir, "remote", "set-url", "origin", bare)
	if err := g.client.VerifyLocal(ctx, dir, s); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("accepted ambiguous remote: %v", err)
	}
	g.runGit(dir, "remote", "set-url", "pfly", "forge")
	if _, err := g.client.VerifyDestination(ctx, dir, s); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("accepted new remote name for old destination: %v", err)
	}
}
