package gitx

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
)

type testGitEnv struct {
	t      *testing.T
	env    []string
	client *Client
}

func newTestGitEnv(t *testing.T) *testGitEnv {
	t.Helper()

	home := t.TempDir()
	globalCfg := filepath.Join(home, "gitconfig")
	if err := os.WriteFile(globalCfg, []byte("[user]\n\tname = Test User\n\temail = test@example.com\n[init]\n\tdefaultBranch = main\n"), 0o600); err != nil {
		t.Fatalf("write gitconfig: %v", err)
	}

	env := execx.MergeEnv(os.Environ(),
		"HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+globalCfg,
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)

	runner := execx.NewOSRunner(env)
	return &testGitEnv{
		t:      t,
		env:    env,
		client: New(Options{Runner: runner, Env: env}),
	}
}

func (g *testGitEnv) runGit(dir string, args ...string) string {
	g.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = g.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		g.t.Fatalf("git %v (dir=%s) failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

// initBareRepo creates a bare repo with an initial commit on defaultBranch (default "main").
// If withPreview is true, it also pushes a "preview" branch with an extra commit.
func (g *testGitEnv) initBareRepo(name, defaultBranch string, withPreview bool) string {
	g.t.Helper()
	if defaultBranch == "" {
		defaultBranch = "main"
	}

	root := g.t.TempDir()
	bareDir := filepath.Join(root, name)
	g.runGit(root, "init", "--bare", "--initial-branch="+defaultBranch, bareDir)

	seedDir := filepath.Join(root, "seed")
	g.runGit(root, "clone", bareDir, seedDir)
	g.runGit(seedDir, "checkout", "-B", defaultBranch)
	if err := os.WriteFile(filepath.Join(seedDir, "index.html"), []byte("<h1>Live v1</h1>\n"), 0o644); err != nil {
		g.t.Fatalf("write seed file: %v", err)
	}
	g.runGit(seedDir, "add", "index.html")
	g.runGit(seedDir, "commit", "-m", "Initial live commit")
	g.runGit(seedDir, "push", "-u", "origin", defaultBranch)

	if withPreview {
		g.runGit(seedDir, "checkout", "-b", "preview")
		if err := os.WriteFile(filepath.Join(seedDir, "index.html"), []byte("<h1>Preview v1</h1>\n"), 0o644); err != nil {
			g.t.Fatalf("write preview file: %v", err)
		}
		g.runGit(seedDir, "add", "index.html")
		g.runGit(seedDir, "commit", "-m", "Remote preview commit")
		g.runGit(seedDir, "push", "-u", "origin", "preview")
	}

	g.runGit(bareDir, "symbolic-ref", "HEAD", "refs/heads/"+defaultBranch)
	return bareDir
}

func (g *testGitEnv) commitFile(repoDir, relPath, content, msg string) string {
	g.t.Helper()
	full := filepath.Join(repoDir, relPath)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		g.t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		g.t.Fatalf("write %s: %v", full, err)
	}
	g.runGit(repoDir, "add", relPath)
	g.runGit(repoDir, "commit", "-m", msg)
	return g.runGit(repoDir, "rev-parse", "HEAD")
}

func TestFreshCloneWithoutOriginPreviewCreatesLocalPreview(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newTestGitEnv(t)

	bareDir := g.initBareRepo("expfly.git", "main", false)
	cwd := t.TempDir()

	target, err := ParseRepoTarget(bareDir, "")
	if err != nil {
		t.Fatalf("ParseRepoTarget: %v", err)
	}
	if target.Slug != "expfly" || !target.IsBare {
		t.Fatalf("unexpected target: %+v", target)
	}

	targetDir, err := g.client.ResolveTargetDir(ctx, target, "", cwd)
	if err != nil {
		t.Fatalf("ResolveTargetDir: %v", err)
	}
	wantDir := filepath.Join(cwd, "expfly")
	if targetDir != wantDir {
		t.Fatalf("targetDir = %q, want %q", targetDir, wantDir)
	}

	cloneRes, err := g.client.CloneOrReuse(ctx, target.RepoURL, targetDir)
	if err != nil {
		t.Fatalf("CloneOrReuse: %v", err)
	}
	if !cloneRes.Cloned {
		t.Fatalf("expected Cloned=true on fresh clone")
	}

	branchRes, err := g.client.EnsureWorkingBranch(ctx, cloneRes.Dir, "")
	if err != nil {
		t.Fatalf("EnsureWorkingBranch: %v", err)
	}
	if branchRes.Branch != "preview" || !branchRes.Switched || !branchRes.Created || branchRes.TrackedRemote {
		t.Fatalf("unexpected branchRes: %+v", branchRes)
	}

	cur, err := g.client.CurrentBranch(ctx, cloneRes.Dir)
	if err != nil || cur != "preview" {
		t.Fatalf("CurrentBranch = %q, err=%v; want preview", cur, err)
	}
	if g.runGit(cloneRes.Dir, "rev-parse", "preview") != g.runGit(cloneRes.Dir, "rev-parse", "main") {
		t.Fatalf("expected newly created preview to point to main")
	}
}

func TestFreshCloneWithOriginPreviewTracksRemotePreview(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newTestGitEnv(t)

	bareDir := g.initBareRepo("expfly.git", "main", true)
	cwd := t.TempDir()

	target, err := ParseRepoTarget(bareDir, "")
	if err != nil {
		t.Fatalf("ParseRepoTarget: %v", err)
	}
	targetDir, err := g.client.ResolveTargetDir(ctx, target, "", cwd)
	if err != nil {
		t.Fatalf("ResolveTargetDir: %v", err)
	}

	cloneRes, err := g.client.CloneOrReuse(ctx, target.RepoURL, targetDir)
	if err != nil {
		t.Fatalf("CloneOrReuse: %v", err)
	}

	branchRes, err := g.client.EnsureWorkingBranch(ctx, cloneRes.Dir, "")
	if err != nil {
		t.Fatalf("EnsureWorkingBranch: %v", err)
	}
	if branchRes.Branch != "preview" || !branchRes.Switched || !branchRes.Created || !branchRes.TrackedRemote {
		t.Fatalf("unexpected branchRes: %+v", branchRes)
	}

	upstream := g.runGit(cloneRes.Dir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}")
	if upstream != "origin/preview" {
		t.Fatalf("upstream = %q, want origin/preview", upstream)
	}

	data, err := os.ReadFile(filepath.Join(cloneRes.Dir, "index.html"))
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	if !strings.Contains(string(data), "Preview v1") {
		t.Fatalf("index.html = %q, want Preview v1", string(data))
	}
}

func TestCloneFromDifferentCWDCreatesIndependentWorkspace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newTestGitEnv(t)

	bareDir := g.initBareRepo("expfly.git", "main", false)
	cwdA := t.TempDir()
	cwdB := t.TempDir()

	target, err := ParseRepoTarget(bareDir, "")
	if err != nil {
		t.Fatalf("ParseRepoTarget: %v", err)
	}

	dirA, err := g.client.ResolveTargetDir(ctx, target, "", cwdA)
	if err != nil {
		t.Fatalf("ResolveTargetDir A: %v", err)
	}
	resA, err := g.client.CloneOrReuse(ctx, target.RepoURL, dirA)
	if err != nil || !resA.Cloned {
		t.Fatalf("CloneOrReuse A: res=%+v err=%v", resA, err)
	}

	dirB, err := g.client.ResolveTargetDir(ctx, target, "", cwdB)
	if err != nil {
		t.Fatalf("ResolveTargetDir B: %v", err)
	}
	if dirA == dirB {
		t.Fatalf("expected distinct workspaces across CWDs, both were %q", dirA)
	}
	resB, err := g.client.CloneOrReuse(ctx, target.RepoURL, dirB)
	if err != nil || !resB.Cloned {
		t.Fatalf("CloneOrReuse B: res=%+v err=%v", resB, err)
	}
}

func TestResolveTargetDirRules(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newTestGitEnv(t)

	bareDir := g.initBareRepo("expfly.git", "main", false)
	cwd := t.TempDir()

	// Clone once to get a non-bare workspace with a subdirectory.
	workDir := filepath.Join(t.TempDir(), "existing-site")
	if _, err := g.client.CloneOrReuse(ctx, bareDir, workDir); err != nil {
		t.Fatalf("CloneOrReuse: %v", err)
	}
	subDir := filepath.Join(workDir, "content", "posts")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}

	// 1. Explicit relative --dir resolves against CWD.
	slugTarget, err := ParseRepoTarget("expfly", "")
	if err != nil {
		t.Fatalf("ParseRepoTarget slug: %v", err)
	}
	got, err := g.client.ResolveTargetDir(ctx, slugTarget, "custom/dir", cwd)
	if err != nil {
		t.Fatalf("ResolveTargetDir explicit relative: %v", err)
	}
	if got != filepath.Join(cwd, "custom", "dir") {
		t.Fatalf("got %q, want %q", got, filepath.Join(cwd, "custom", "dir"))
	}

	// 2. Explicit absolute --dir is preserved.
	absExplicit := filepath.Join(t.TempDir(), "abs-site")
	got, err = g.client.ResolveTargetDir(ctx, slugTarget, absExplicit, cwd)
	if err != nil {
		t.Fatalf("ResolveTargetDir explicit abs: %v", err)
	}
	if got != absExplicit {
		t.Fatalf("got %q, want %q", got, absExplicit)
	}

	// 3. Existing local non-bare repo subdirectory resolves to its repo root.
	subTarget, err := ParseRepoTarget(subDir, "")
	if err != nil {
		t.Fatalf("ParseRepoTarget subdir: %v", err)
	}
	got, err = g.client.ResolveTargetDir(ctx, subTarget, "", cwd)
	if err != nil {
		t.Fatalf("ResolveTargetDir subdir: %v", err)
	}
	if !samePath(got, workDir) {
		t.Fatalf("got %q, want repo root %q", got, workDir)
	}

	// 4. Reusing that local non-bare directory directly via CloneOrReuse succeeds without re-cloning.
	reuseRes, err := g.client.CloneOrReuse(ctx, subTarget.RepoURL, got)
	if err != nil {
		t.Fatalf("CloneOrReuse local worktree: %v", err)
	}
	if reuseRes.Cloned {
		t.Fatalf("expected Cloned=false when opening existing local workspace")
	}

	// 5. Existing local non-Git directory fails safely with ErrNotGitRepo.
	plainDir := t.TempDir()
	plainTarget, err := ParseRepoTarget(plainDir, "")
	if err != nil {
		t.Fatalf("ParseRepoTarget plain dir: %v", err)
	}
	if _, err := g.client.ResolveTargetDir(ctx, plainTarget, "", cwd); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("expected ErrNotGitRepo for non-Git local dir, got %v", err)
	}
}

func TestReopenExistingWorkspaceStaysOnNonMainBranchWithEdits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newTestGitEnv(t)

	bareDir := g.initBareRepo("expfly.git", "main", false)
	cwd := t.TempDir()
	workDir := filepath.Join(cwd, "expfly")

	if _, err := g.client.CloneOrReuse(ctx, bareDir, workDir); err != nil {
		t.Fatalf("initial clone: %v", err)
	}
	if _, err := g.client.EnsureWorkingBranch(ctx, workDir, ""); err != nil {
		t.Fatalf("initial EnsureWorkingBranch: %v", err)
	}

	// Add uncommitted edits (both modified tracked file and untracked draft) on preview.
	editContent := "<h1>Draft on preview</h1>\n"
	if err := os.WriteFile(filepath.Join(workDir, "index.html"), []byte(editContent), 0o644); err != nil {
		t.Fatalf("write edit: %v", err)
	}
	draftPath := filepath.Join(workDir, "draft.md")
	if err := os.WriteFile(draftPath, []byte("untracked draft\n"), 0o644); err != nil {
		t.Fatalf("write draft: %v", err)
	}

	// Re-open matching repo: must reuse dir and stay on preview with edits intact.
	reopenRes, err := g.client.CloneOrReuse(ctx, bareDir, workDir)
	if err != nil {
		t.Fatalf("reopen CloneOrReuse: %v", err)
	}
	if reopenRes.Cloned {
		t.Fatalf("expected Cloned=false on reuse")
	}

	brRes, err := g.client.EnsureWorkingBranch(ctx, reopenRes.Dir, "")
	if err != nil {
		t.Fatalf("EnsureWorkingBranch on dirty preview: %v", err)
	}
	if brRes.Branch != "preview" || brRes.Switched {
		t.Fatalf("expected to stay on preview, got %+v", brRes)
	}

	// Also test custom non-main branch ("holiday") with uncommitted edits.
	g.runGit(workDir, "checkout", "-b", "holiday")
	brRes, err = g.client.EnsureWorkingBranch(ctx, workDir, "")
	if err != nil {
		t.Fatalf("EnsureWorkingBranch on dirty holiday: %v", err)
	}
	if brRes.Branch != "holiday" || brRes.Switched {
		t.Fatalf("expected to stay on holiday, got %+v", brRes)
	}

	// Explicitly requesting the same branch ("holiday") while dirty also stays without error.
	brRes, err = g.client.EnsureWorkingBranch(ctx, workDir, "holiday")
	if err != nil {
		t.Fatalf("EnsureWorkingBranch explicit same branch on dirty holiday: %v", err)
	}
	if brRes.Branch != "holiday" || brRes.Switched {
		t.Fatalf("expected to stay on holiday, got %+v", brRes)
	}

	// Verify edits were untouched.
	gotIndex, err := os.ReadFile(filepath.Join(workDir, "index.html"))
	if err != nil || string(gotIndex) != editContent {
		t.Fatalf("index.html modified or unreadable: %q, err=%v", string(gotIndex), err)
	}
	if _, err := os.Stat(draftPath); err != nil {
		t.Fatalf("untracked draft missing: %v", err)
	}
}

func TestMainCleanWithStalePreviewFastForwardsCleanly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newTestGitEnv(t)

	bareDir := g.initBareRepo("expfly.git", "main", false)
	workDir := filepath.Join(t.TempDir(), "expfly")
	if _, err := g.client.CloneOrReuse(ctx, bareDir, workDir); err != nil {
		t.Fatalf("clone: %v", err)
	}

	// Create local preview at initial commit, then advance main by 2 commits.
	g.runGit(workDir, "branch", "preview")
	g.commitFile(workDir, "index.html", "<h1>Live v2</h1>\n", "Advance main v2")
	mainSHA := g.commitFile(workDir, "index.html", "<h1>Live v3</h1>\n", "Advance main v3")

	brRes, err := g.client.EnsureWorkingBranch(ctx, workDir, "")
	if err != nil {
		t.Fatalf("EnsureWorkingBranch: %v", err)
	}
	if brRes.Branch != "preview" || !brRes.Switched || brRes.Created || !brRes.FastForwarded {
		t.Fatalf("unexpected branchRes: %+v", brRes)
	}
	if gotSHA := g.runGit(workDir, "rev-parse", "HEAD"); gotSHA != mainSHA {
		t.Fatalf("HEAD = %s, want fast-forwarded main SHA %s", gotSHA, mainSHA)
	}
}

func TestMainCleanWithDivergedPreviewKeepsDivergedCommits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newTestGitEnv(t)

	bareDir := g.initBareRepo("expfly.git", "main", false)
	workDir := filepath.Join(t.TempDir(), "expfly")
	if _, err := g.client.CloneOrReuse(ctx, bareDir, workDir); err != nil {
		t.Fatalf("clone: %v", err)
	}

	// Create local preview with a unique commit, then switch to main and commit there too.
	g.runGit(workDir, "checkout", "-b", "preview")
	previewSHA := g.commitFile(workDir, "preview-only.txt", "keep me\n", "Diverged preview work")
	g.runGit(workDir, "checkout", "main")
	g.commitFile(workDir, "main-only.txt", "live update\n", "Advance main")

	brRes, err := g.client.EnsureWorkingBranch(ctx, workDir, "")
	if err != nil {
		t.Fatalf("EnsureWorkingBranch: %v", err)
	}
	if brRes.Branch != "preview" || !brRes.Switched || brRes.FastForwarded {
		t.Fatalf("unexpected branchRes: %+v", brRes)
	}
	if gotSHA := g.runGit(workDir, "rev-parse", "HEAD"); gotSHA != previewSHA {
		t.Fatalf("HEAD = %s, want untouched diverged preview SHA %s", gotSHA, previewSHA)
	}
	if _, err := os.Stat(filepath.Join(workDir, "preview-only.txt")); err != nil {
		t.Fatalf("diverged preview file lost: %v", err)
	}
}

func TestMainCleanWithPreviewAheadOfMainDoesNotModifyPreview(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newTestGitEnv(t)

	bareDir := g.initBareRepo("expfly.git", "main", false)
	workDir := filepath.Join(t.TempDir(), "expfly")
	if _, err := g.client.CloneOrReuse(ctx, bareDir, workDir); err != nil {
		t.Fatalf("clone: %v", err)
	}

	g.runGit(workDir, "checkout", "-b", "preview")
	previewSHA := g.commitFile(workDir, "ahead.txt", "ahead of main\n", "Preview ahead commit")
	g.runGit(workDir, "checkout", "main")

	brRes, err := g.client.EnsureWorkingBranch(ctx, workDir, "")
	if err != nil {
		t.Fatalf("EnsureWorkingBranch: %v", err)
	}
	if brRes.Branch != "preview" || !brRes.Switched || brRes.FastForwarded {
		t.Fatalf("unexpected branchRes: %+v", brRes)
	}
	if gotSHA := g.runGit(workDir, "rev-parse", "HEAD"); gotSHA != previewSHA {
		t.Fatalf("HEAD = %s, want preview SHA %s", gotSHA, previewSHA)
	}
}

func TestMainDirtyWorktreeAndDetachedHeadFailSafelyWithoutMutations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newTestGitEnv(t)

	t.Run("dirty tracked file on main", func(t *testing.T) {
		t.Parallel()
		bareDir := g.initBareRepo("expfly.git", "main", false)
		workDir := filepath.Join(t.TempDir(), "expfly")
		if _, err := g.client.CloneOrReuse(ctx, bareDir, workDir); err != nil {
			t.Fatalf("clone: %v", err)
		}

		dirtyText := "<h1>Dirty edit on main</h1>\n"
		if err := os.WriteFile(filepath.Join(workDir, "index.html"), []byte(dirtyText), 0o644); err != nil {
			t.Fatalf("write dirty file: %v", err)
		}

		_, err := g.client.EnsureWorkingBranch(ctx, workDir, "")
		if !errors.Is(err, ErrDirtyWorktree) {
			t.Fatalf("expected ErrDirtyWorktree, got %v", err)
		}
		var gErr *Error
		if !errors.As(err, &gErr) || gErr.Code != CodeDirtyWorktree {
			t.Fatalf("expected code %q, got %#v", CodeDirtyWorktree, err)
		}

		// Verify zero repo mutations: still on main, no preview branch created, edit intact.
		if cur, _ := g.client.CurrentBranch(ctx, workDir); cur != "main" {
			t.Fatalf("branch mutated to %q", cur)
		}
		exists, _ := g.client.refExists(ctx, workDir, "refs/heads/preview")
		if exists {
			t.Fatalf("preview branch should not have been created")
		}
		data, _ := os.ReadFile(filepath.Join(workDir, "index.html"))
		if string(data) != dirtyText {
			t.Fatalf("dirty file mutated: %q", string(data))
		}
	})

	t.Run("untracked file on main", func(t *testing.T) {
		t.Parallel()
		bareDir := g.initBareRepo("expfly.git", "main", false)
		workDir := filepath.Join(t.TempDir(), "expfly")
		if _, err := g.client.CloneOrReuse(ctx, bareDir, workDir); err != nil {
			t.Fatalf("clone: %v", err)
		}

		untracked := filepath.Join(workDir, "new-file.txt")
		if err := os.WriteFile(untracked, []byte("untracked\n"), 0o644); err != nil {
			t.Fatalf("write untracked: %v", err)
		}

		_, err := g.client.EnsureWorkingBranch(ctx, workDir, "")
		if !errors.Is(err, ErrDirtyWorktree) {
			t.Fatalf("expected ErrDirtyWorktree for untracked file, got %v", err)
		}
		if cur, _ := g.client.CurrentBranch(ctx, workDir); cur != "main" {
			t.Fatalf("branch mutated to %q", cur)
		}
	})

	t.Run("detached HEAD", func(t *testing.T) {
		t.Parallel()
		bareDir := g.initBareRepo("expfly.git", "main", false)
		workDir := filepath.Join(t.TempDir(), "expfly")
		if _, err := g.client.CloneOrReuse(ctx, bareDir, workDir); err != nil {
			t.Fatalf("clone: %v", err)
		}

		headSHA := g.runGit(workDir, "rev-parse", "HEAD")
		g.runGit(workDir, "checkout", "--detach", headSHA)

		_, err := g.client.EnsureWorkingBranch(ctx, workDir, "")
		if !errors.Is(err, ErrDetachedHead) {
			t.Fatalf("expected ErrDetachedHead, got %v", err)
		}
		var gErr *Error
		if !errors.As(err, &gErr) || gErr.Code != CodeDetachedHead {
			t.Fatalf("expected code %q, got %#v", CodeDetachedHead, err)
		}

		// Verify still detached at the exact same SHA and no preview branch created.
		if _, curErr := g.client.CurrentBranch(ctx, workDir); !errors.Is(curErr, ErrDetachedHead) {
			t.Fatalf("expected repo to remain in detached HEAD, got err=%v", curErr)
		}
		if gotSHA := g.runGit(workDir, "rev-parse", "HEAD"); gotSHA != headSHA {
			t.Fatalf("HEAD SHA changed from %s to %s", headSHA, gotSHA)
		}
		exists, _ := g.client.refExists(ctx, workDir, "refs/heads/preview")
		if exists {
			t.Fatalf("preview branch should not have been created")
		}
	})
}

func TestExplicitRequestedBranchSemantics(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newTestGitEnv(t)

	bareDir := g.initBareRepo("expfly.git", "main", false)
	workDir := filepath.Join(t.TempDir(), "expfly")
	if _, err := g.client.CloneOrReuse(ctx, bareDir, workDir); err != nil {
		t.Fatalf("clone: %v", err)
	}
	mainSHA := g.runGit(workDir, "rev-parse", "main")

	// Reject reserved or invalid branch names without mutating repo.
	for _, bad := range []string{"main", "live", "feat/slash", "1bad", "bad-"} {
		if _, err := g.client.EnsureWorkingBranch(ctx, workDir, bad); !errors.Is(err, ErrInvalidBranchName) {
			t.Fatalf("EnsureWorkingBranch(%q) = %v, want ErrInvalidBranchName", bad, err)
		}
	}

	// Create "holiday" from main and add a commit on holiday.
	brRes, err := g.client.EnsureWorkingBranch(ctx, workDir, "holiday")
	if err != nil {
		t.Fatalf("EnsureWorkingBranch holiday: %v", err)
	}
	if brRes.Branch != "holiday" || !brRes.Switched || !brRes.Created {
		t.Fatalf("unexpected branchRes: %+v", brRes)
	}
	g.commitFile(workDir, "holiday.txt", "snow\n", "Holiday edit")

	// Switching from clean "holiday" to a new branch "summer" creates "summer" from main (not holiday).
	brRes, err = g.client.EnsureWorkingBranch(ctx, workDir, "summer")
	if err != nil {
		t.Fatalf("EnsureWorkingBranch summer: %v", err)
	}
	if brRes.Branch != "summer" || !brRes.Switched || !brRes.Created {
		t.Fatalf("unexpected branchRes: %+v", brRes)
	}
	if gotSHA := g.runGit(workDir, "rev-parse", "HEAD"); gotSHA != mainSHA {
		t.Fatalf("summer branch SHA = %s, want main SHA %s", gotSHA, mainSHA)
	}

	// Dirty worktree blocks switching to another explicit branch.
	if err := os.WriteFile(filepath.Join(workDir, "summer-draft.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatalf("write draft: %v", err)
	}
	if _, err := g.client.EnsureWorkingBranch(ctx, workDir, "holiday"); !errors.Is(err, ErrDirtyWorktree) {
		t.Fatalf("expected ErrDirtyWorktree switching dirty summer->holiday, got %v", err)
	}
}

func TestCloneOrReuseExistingNonEmptyDirectorySafety(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newTestGitEnv(t)

	bareA := g.initBareRepo("site-a.git", "main", false)
	bareB := g.initBareRepo("site-b.git", "main", false)

	t.Run("mismatched origin fails safely without modifying files", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "site")
		if _, err := g.client.CloneOrReuse(ctx, bareA, dir); err != nil {
			t.Fatalf("clone bareA: %v", err)
		}
		marker := filepath.Join(dir, "local-note.txt")
		if err := os.WriteFile(marker, []byte("precious\n"), 0o644); err != nil {
			t.Fatalf("write marker: %v", err)
		}

		_, err := g.client.CloneOrReuse(ctx, bareB, dir)
		if !errors.Is(err, ErrRepoMismatch) {
			t.Fatalf("expected ErrRepoMismatch, got %v", err)
		}
		var gErr *Error
		if !errors.As(err, &gErr) || gErr.Code != CodeRepoMismatch {
			t.Fatalf("expected code %q, got %#v", CodeRepoMismatch, err)
		}

		data, readErr := os.ReadFile(marker)
		if readErr != nil || string(data) != "precious\n" {
			t.Fatalf("marker file touched: data=%q err=%v", string(data), readErr)
		}
		origin, _ := g.client.OriginURL(ctx, dir)
		if !SameRepoURL(origin, bareA) {
			t.Fatalf("origin mutated to %q", origin)
		}
	})

	t.Run("non-empty non-git directory fails safely", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "non-git")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		keep := filepath.Join(dir, "keep.txt")
		if err := os.WriteFile(keep, []byte("do not touch\n"), 0o644); err != nil {
			t.Fatalf("write keep: %v", err)
		}

		_, err := g.client.CloneOrReuse(ctx, bareA, dir)
		if !errors.Is(err, ErrTargetNotEmpty) {
			t.Fatalf("expected ErrTargetNotEmpty, got %v", err)
		}
		var gErr *Error
		if !errors.As(err, &gErr) || gErr.Code != CodeTargetNotEmpty {
			t.Fatalf("expected code %q, got %#v", CodeTargetNotEmpty, err)
		}
		data, readErr := os.ReadFile(keep)
		if readErr != nil || string(data) != "do not touch\n" {
			t.Fatalf("keep file touched: data=%q err=%v", string(data), readErr)
		}
	})

	t.Run("non-empty subdirectory inside enclosing git repo fails safely", func(t *testing.T) {
		t.Parallel()
		parentRepo := filepath.Join(t.TempDir(), "parent")
		if _, err := g.client.CloneOrReuse(ctx, bareA, parentRepo); err != nil {
			t.Fatalf("clone parent: %v", err)
		}
		subDir := filepath.Join(parentRepo, "nested")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatalf("mkdir nested: %v", err)
		}
		if err := os.WriteFile(filepath.Join(subDir, "file.txt"), []byte("nested\n"), 0o644); err != nil {
			t.Fatalf("write nested file: %v", err)
		}

		// Even though bareA matches parentRepo's origin, subDir is NOT its own repo root.
		_, err := g.client.CloneOrReuse(ctx, bareA, subDir)
		if !errors.Is(err, ErrTargetNotEmpty) {
			t.Fatalf("expected ErrTargetNotEmpty for non-empty subdir of parent repo, got %v", err)
		}
	})

	t.Run("existing regular file at target path fails safely", func(t *testing.T) {
		t.Parallel()
		filePath := filepath.Join(t.TempDir(), "regular-file")
		if err := os.WriteFile(filePath, []byte("hello\n"), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}

		_, err := g.client.CloneOrReuse(ctx, bareA, filePath)
		if !errors.Is(err, ErrTargetNotEmpty) {
			t.Fatalf("expected ErrTargetNotEmpty for existing file, got %v", err)
		}
	})

	t.Run("existing empty directory is cloned cleanly", func(t *testing.T) {
		t.Parallel()
		emptyDir := filepath.Join(t.TempDir(), "empty-dir")
		if err := os.MkdirAll(emptyDir, 0o755); err != nil {
			t.Fatalf("mkdir empty: %v", err)
		}

		res, err := g.client.CloneOrReuse(ctx, bareA, emptyDir)
		if err != nil {
			t.Fatalf("CloneOrReuse into empty dir: %v", err)
		}
		if !res.Cloned {
			t.Fatalf("expected Cloned=true when cloning into empty directory")
		}
		origin, err := g.client.OriginURL(ctx, res.Dir)
		if err != nil || !SameRepoURL(origin, bareA) {
			t.Fatalf("origin = %q, err=%v; want %q", origin, err, bareA)
		}
	})
}

func TestHelpers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newTestGitEnv(t)

	bareMaster := g.initBareRepo("legacy.git", "master", false)
	workDir := filepath.Join(t.TempDir(), "legacy")
	if _, err := g.client.CloneOrReuse(ctx, bareMaster, workDir); err != nil {
		t.Fatalf("clone: %v", err)
	}

	// DefaultBranch reads refs/remotes/origin/HEAD -> "master".
	defBranch, err := g.client.DefaultBranch(ctx, workDir)
	if err != nil || defBranch != "master" {
		t.Fatalf("DefaultBranch = %q, err=%v; want master", defBranch, err)
	}

	// EnsureWorkingBranch moves off non-main default branch ("master") to "preview".
	brRes, err := g.client.EnsureWorkingBranch(ctx, workDir, "")
	if err != nil {
		t.Fatalf("EnsureWorkingBranch on master repo: %v", err)
	}
	if brRes.Branch != "preview" || brRes.DefaultBranch != "master" || !brRes.Switched {
		t.Fatalf("unexpected branchRes: %+v", brRes)
	}

	// Removing origin/HEAD falls back to "main".
	g.runGit(workDir, "remote", "set-head", "origin", "-d")
	defBranch, err = g.client.DefaultBranch(ctx, workDir)
	if err != nil || defBranch != "main" {
		t.Fatalf("DefaultBranch without origin/HEAD = %q, err=%v; want main", defBranch, err)
	}

	// IsClean true when clean, false when untracked file exists.
	clean, err := g.client.IsClean(ctx, workDir)
	if err != nil || !clean {
		t.Fatalf("IsClean = %v, err=%v; want true", clean, err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "dirty.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatalf("write dirty: %v", err)
	}
	clean, err = g.client.IsClean(ctx, workDir)
	if err != nil || clean {
		t.Fatalf("IsClean = %v, err=%v; want false", clean, err)
	}

	// RepoRoot from nested subdir.
	nested := filepath.Join(workDir, "a", "b")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	root, err := g.client.RepoRoot(ctx, nested)
	if err != nil || !samePath(root, workDir) {
		t.Fatalf("RepoRoot = %q, err=%v; want %q", root, err, workDir)
	}

	// OriginURL returns ErrNoOrigin if origin remote is removed.
	g.runGit(workDir, "remote", "remove", "origin")
	if _, err := g.client.OriginURL(ctx, workDir); !errors.Is(err, ErrNoOrigin) {
		t.Fatalf("OriginURL without origin = %v, want ErrNoOrigin", err)
	}

	// Helpers return ErrNotGitRepo on a non-Git directory.
	nonGit := t.TempDir()
	if _, err := g.client.RepoRoot(ctx, nonGit); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("RepoRoot(nonGit) = %v, want ErrNotGitRepo", err)
	}
	if _, err := g.client.CurrentBranch(ctx, nonGit); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("CurrentBranch(nonGit) = %v, want ErrNotGitRepo", err)
	}
	if _, err := g.client.DefaultBranch(ctx, nonGit); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("DefaultBranch(nonGit) = %v, want ErrNotGitRepo", err)
	}
	if _, err := g.client.IsClean(ctx, nonGit); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("IsClean(nonGit) = %v, want ErrNotGitRepo", err)
	}
}

type remoteHeadRunner struct {
	execx.Runner
	response string
}

func (r remoteHeadRunner) Run(ctx context.Context, spec execx.Spec) (execx.Result, error) {
	switch strings.Join(spec.Args, " ") {
	case "remote get-url origin":
		return execx.Result{Stdout: "https://example.com/site.git\n"}, nil
	case "ls-remote --exit-code --heads origin refs/heads/main":
		return execx.Result{Stdout: r.response}, nil
	default:
		return execx.Result{}, errors.New("unexpected git invocation")
	}
}

func TestRemoteHeadRequiresExactRefAndFullOID(t *testing.T) {
	oid := strings.Repeat("a", 40)
	for _, response := range []string{
		"", "abc\trefs/heads/main\n", strings.Repeat("0", 40) + "\trefs/heads/main\n",
		strings.Repeat("z", 40) + "\trefs/heads/main\n", oid + "\trefs/heads/other\n",
		strings.Repeat(oid+"\trefs/heads/main\n", 2),
	} {
		client := New(Options{Runner: remoteHeadRunner{response: response}})
		if _, exists, err := client.RemoteHead(t.Context(), ".", "main"); err == nil || exists {
			t.Errorf("accepted invalid response %q", response)
		}
	}
}
