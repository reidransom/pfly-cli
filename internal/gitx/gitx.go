package gitx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

// Options configures a gitx Client with injectable command runner, printer, and environment.
type Options struct {
	Runner  execx.Runner
	Printer *output.Printer
	GitPath string
	Env     []string
}

// Client executes Git workspace and branch operations through execx.Runner.
type Client struct {
	runner  execx.Runner
	printer *output.Printer
	gitPath string
	env     []string
}

// CloneResult reports the outcome of CloneOrReuse.
type CloneResult struct {
	Dir    string
	Cloned bool
}

// New constructs a Client with defaults for any omitted Options fields.
func New(opts Options) *Client {
	env := opts.Env
	if env == nil {
		if osRunner, ok := opts.Runner.(*execx.OSRunner); ok && osRunner != nil && osRunner.BaseEnv != nil {
			env = osRunner.BaseEnv
		} else {
			env = os.Environ()
		}
	}

	runner := opts.Runner
	if runner == nil {
		runner = execx.NewOSRunner(env)
	}

	gitPath := strings.TrimSpace(opts.GitPath)
	if gitPath == "" {
		gitPath = "git"
	}

	return &Client{
		runner:  runner,
		printer: opts.Printer,
		gitPath: gitPath,
		env:     env,
	}
}

// ResolveTargetDir resolves the target workspace directory matching `git clone` semantics:
//  1. explicitDir if provided (resolved against cwd when relative),
//  2. else the Git repository root if target is an existing local non-bare directory,
//  3. else ./<slug> relative to cwd.
func (c *Client) ResolveTargetDir(ctx context.Context, target RepoTarget, explicitDir, cwd string) (string, error) {
	baseDir, err := resolveBaseDir(cwd)
	if err != nil {
		return "", err
	}

	if trimmedDir := strings.TrimSpace(explicitDir); trimmedDir != "" {
		expanded := expandTilde(trimmedDir)
		if filepath.IsAbs(expanded) {
			return filepath.Clean(expanded), nil
		}
		return filepath.Clean(filepath.Join(baseDir, expanded)), nil
	}

	if target.Kind == TargetKindLocal && target.LocalPath != "" {
		info, statErr := os.Stat(target.LocalPath)
		if statErr == nil && info.IsDir() {
			isBare, bareErr := c.isBareRepository(ctx, target.LocalPath)
			if bareErr != nil {
				return "", bareErr
			}
			if !isBare {
				root, rootErr := c.RepoRoot(ctx, target.LocalPath)
				if rootErr != nil {
					return "", rootErr
				}
				return root, nil
			}
		}
	}

	if strings.TrimSpace(target.Slug) == "" {
		return "", newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, "cannot determine target directory name", "")
	}

	return filepath.Clean(filepath.Join(baseDir, target.Slug)), nil
}

// CloneOrReuse clones repoURL into targetDir if absent or empty, reuses targetDir if it is
// already a valid Git workspace for repoURL, and fails safely without modifying files if
// targetDir is non-empty and belongs to a different repository or is not a Git repository.
func (c *Client) CloneOrReuse(ctx context.Context, repoURL, targetDir string) (CloneResult, error) {
	repoURL = strings.TrimSpace(repoURL)
	if repoURL == "" {
		return CloneResult{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, "repository URL is required", "")
	}

	targetDir = strings.TrimSpace(targetDir)
	if targetDir == "" {
		return CloneResult{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, "target directory is required", "")
	}

	absTarget, err := filepath.Abs(filepath.Clean(expandTilde(targetDir)))
	if err != nil {
		return CloneResult{}, wrapError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, err,
			fmt.Sprintf("invalid target directory %q", targetDir), "")
	}

	info, err := os.Stat(absTarget)
	if err != nil {
		if !os.IsNotExist(err) {
			return CloneResult{}, wrapError(CodeGitCommand, ErrGitCommand, err,
				fmt.Sprintf("inspect target directory %s", absTarget), "")
		}
		if err := c.cloneRepo(ctx, repoURL, absTarget); err != nil {
			return CloneResult{}, err
		}
		return CloneResult{Dir: absTarget, Cloned: true}, nil
	}

	if !info.IsDir() {
		return CloneResult{}, newError(CodeTargetNotEmpty, ErrTargetNotEmpty,
			fmt.Sprintf("target path %s already exists and is not a directory", absTarget), "")
	}

	empty, err := isDirEmpty(absTarget)
	if err != nil {
		return CloneResult{}, wrapError(CodeGitCommand, ErrGitCommand, err,
			fmt.Sprintf("inspect target directory %s", absTarget), "")
	}
	if empty {
		if err := c.cloneRepo(ctx, repoURL, absTarget); err != nil {
			return CloneResult{}, err
		}
		return CloneResult{Dir: absTarget, Cloned: true}, nil
	}

	// Non-empty existing directory: verify it is itself a Git repository root (not a
	// plain subdirectory inside an enclosing Git repository) and matches repoURL.
	root, rootErr := c.RepoRoot(ctx, absTarget)
	if rootErr != nil {
		return CloneResult{}, newError(CodeTargetNotEmpty, ErrTargetNotEmpty,
			fmt.Sprintf("target directory %s is not empty and is not a Git repository", absTarget), "")
	}
	if !samePath(root, absTarget) {
		return CloneResult{}, newError(CodeTargetNotEmpty, ErrTargetNotEmpty,
			fmt.Sprintf("target directory %s is not empty and is not a Git repository root", absTarget), "")
	}

	if c.isSameLocalRepo(ctx, repoURL, root) {
		c.verbosef("reusing existing local repository at %s", root)
		return CloneResult{Dir: root, Cloned: false}, nil
	}

	originURL, originErr := c.OriginURL(ctx, root)
	if originErr != nil {
		return CloneResult{}, newError(CodeRepoMismatch, ErrRepoMismatch,
			fmt.Sprintf("existing repository at %s has no matching origin remote", root),
			originErr.Error())
	}

	resolvedOrigin := resolveRelativeRemote(originURL, root)
	if !SameRepoURL(resolvedOrigin, repoURL) {
		return CloneResult{}, newError(CodeRepoMismatch, ErrRepoMismatch,
			fmt.Sprintf("target directory %s belongs to a different repository", root),
			fmt.Sprintf("existing origin is %s, expected %s", output.Redact(originURL), output.Redact(repoURL)))
	}

	c.verbosef("reusing existing workspace at %s (origin=%s)", root, output.Redact(originURL))
	return CloneResult{Dir: root, Cloned: false}, nil
}

// PreviewBranch observes Git's checkout without contacting a remote or
// refreshing the index. An empty branch is a valid detached checkout.
func (c *Client) PreviewBranch(ctx context.Context, dir string) (string, error) {
	res, err := c.execGit(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		if res.ExitCode == 1 {
			return "", newError(CodeUnbornHead, ErrUnbornHead, "No commit is checked out.",
				"Check out an existing revision with Git. Use pfly init only for a new, empty website.")
		}
		return "", classifyGitError("inspect current revision", res, err)
	}
	branch, err := c.CurrentBranch(ctx, dir)
	if errors.Is(err, ErrDetachedHead) {
		return "", nil
	}
	return branch, err
}

// RepoRoot returns the top-level working tree directory for the Git repository containing dir.
func (c *Client) RepoRoot(ctx context.Context, dir string) (string, error) {
	res, err := c.execGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", classifyGitError("resolve git repository root", res, err)
	}
	root := strings.TrimSpace(res.Stdout)
	if root == "" {
		return "", newError(CodeNotGitRepo, ErrNotGitRepo, fmt.Sprintf("%s is not a Git repository", dir), "")
	}
	return filepath.Clean(root), nil
}

// OriginURL returns the effective fetch URL for origin, preserving its exact bytes.
func (c *Client) OriginURL(ctx context.Context, repoDir string) (string, error) {
	return c.RemoteURL(ctx, repoDir, DefaultRemote)
}

// RemoteURL reads the effective fetch URL without normalizing it.
func (c *Client) RemoteURL(ctx context.Context, repoDir, remote string) (string, error) {
	if err := validateRemote(remote); err != nil {
		return "", err
	}
	res, err := c.execGit(ctx, repoDir, "remote", "get-url", remote)
	if err != nil {
		lower := strings.ToLower(res.Stderr)
		if res.ExitCode == 2 || strings.Contains(lower, "no such remote") {
			return "", newError(CodeNoOrigin, ErrNoOrigin,
				fmt.Sprintf("repository at %s has no %s remote", repoDir, remote), "")
		}
		return "", newError(CodeGitCommand, ErrGitCommand, "Cannot read the "+remote+" URL.", "")
	}
	return strings.TrimSuffix(res.Stdout, "\n"), nil
}

// CurrentBranch returns the active branch name in repoDir, or ErrDetachedHead if HEAD is detached.
func (c *Client) CurrentBranch(ctx context.Context, repoDir string) (string, error) {
	res, err := c.execGit(ctx, repoDir, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		if res.ExitCode == 1 {
			return "", newError(CodeDetachedHead, ErrDetachedHead,
				"repository is in a detached HEAD state",
				"check out a branch before continuing")
		}
		return "", classifyGitError("determine current git branch", res, err)
	}
	branch, ok := strings.CutPrefix(strings.TrimSuffix(res.Stdout, "\n"), "refs/heads/")
	if !ok || branch == "" {
		return "", newError(CodeDetachedHead, ErrDetachedHead,
			"repository is in a detached HEAD state",
			"check out a branch before continuing")
	}
	return branch, nil
}

// DefaultBranch returns the repository's default/live branch name by checking
// refs/remotes/origin/HEAD and falling back to "main".
func (c *Client) DefaultBranch(ctx context.Context, repoDir string) (string, error) {
	return c.defaultBranch(ctx, repoDir, DefaultRemote)
}

func (c *Client) defaultBranch(ctx context.Context, repoDir, remote string) (string, error) {
	res, err := c.execGit(ctx, repoDir, "symbolic-ref", "-q", trackingRef(remote, "HEAD"))
	if err != nil {
		if res.ExitCode == 1 {
			return DefaultLiveBranch, nil
		}
		return "", classifyGitError("determine default git branch", res, err)
	}
	ref := strings.TrimSpace(res.Stdout)
	branch := strings.TrimPrefix(ref, trackingRef(remote, ""))
	if branch == "" {
		return DefaultLiveBranch, nil
	}
	return branch, nil
}

// IsClean reports whether the Git working tree at repoDir has no staged, unstaged, or untracked changes.
func (c *Client) IsClean(ctx context.Context, repoDir string) (bool, error) {
	res, err := c.execGit(ctx, repoDir, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return false, classifyGitError("check git status", res, err)
	}
	return strings.TrimSpace(res.Stdout) == "", nil
}

func (c *Client) cloneRepo(ctx context.Context, repoURL, targetDir string) error {
	parentDir := filepath.Dir(targetDir)
	if parentDir != "" && parentDir != "." {
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			return wrapError(CodeGitCommand, ErrGitCommand, err,
				fmt.Sprintf("create parent directory %s", parentDir), "")
		}
	}

	c.verbosef("cloning %s into %s", output.Redact(repoURL), targetDir)
	res, err := c.execGit(ctx, "", "clone", "--", repoURL, targetDir)
	if err != nil {
		return classifyGitError("clone repository", res, err)
	}
	return nil
}

func (c *Client) isBareRepository(ctx context.Context, dir string) (bool, error) {
	res, err := c.execGit(ctx, dir, "rev-parse", "--is-bare-repository")
	if err != nil {
		return false, classifyGitError("inspect git repository", res, err)
	}
	return strings.TrimSpace(res.Stdout) == "true", nil
}

func (c *Client) revParse(ctx context.Context, repoDir, ref string) (string, error) {
	res, err := c.runGit(ctx, repoDir, "rev-parse", "--verify", ref)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(res.Stdout), nil
}

// IsAncestor reports whether the first revision is contained in the second.
func (c *Client) IsAncestor(ctx context.Context, repoDir, ancestorRef, descendantRef string) (bool, error) {
	res, err := c.execGit(ctx, repoDir, "merge-base", "--is-ancestor", ancestorRef, descendantRef)
	if err != nil {
		if res.ExitCode == 1 {
			return false, nil
		}
		return false, classifyGitError("compare git branches", res, err)
	}
	return true, nil
}

func (c *Client) isSameLocalRepo(ctx context.Context, repoURL, targetRoot string) bool {
	if strings.Contains(repoURL, "://") {
		if !strings.HasPrefix(strings.ToLower(repoURL), "file://") {
			return false
		}
	} else if !looksLikeExplicitLocalPath(repoURL) && !pathExists(repoURL) {
		return false
	}

	parsed, err := ParseRepoTarget(repoURL, DefaultOrigin)
	if err != nil || parsed.Kind != TargetKindLocal || parsed.LocalPath == "" {
		return false
	}
	if samePath(parsed.LocalPath, targetRoot) {
		return true
	}
	if repoRoot, err := c.RepoRoot(ctx, parsed.LocalPath); err == nil {
		return samePath(repoRoot, targetRoot)
	}
	return false
}

func (c *Client) runGit(ctx context.Context, dir string, args ...string) (execx.Result, error) {
	res, err := c.execGit(ctx, dir, args...)
	if err != nil {
		action := "git"
		if len(args) > 0 {
			action = "git " + args[0]
		}
		return res, classifyGitError(action, res, err)
	}
	return res, nil
}

func (c *Client) execGit(ctx context.Context, dir string, args ...string) (execx.Result, error) {
	return c.runner.Run(ctx, execx.Spec{
		Name: c.gitPath,
		Args: args,
		Dir:  dir,
		Env:  c.env,
	})
}

func (c *Client) verbosef(format string, args ...any) {
	if c.printer != nil {
		c.printer.Verbosef(format, args...)
	}
}

func classifyGitError(action string, res execx.Result, err error) error {
	detail := strings.TrimSpace(res.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(res.Stdout)
	}
	detail = output.Redact(detail)
	lower := strings.ToLower(detail)

	if strings.Contains(lower, "not a git repository") ||
		strings.Contains(lower, "must be run in a work tree") {
		return wrapError(CodeNotGitRepo, ErrNotGitRepo, err, action, detail)
	}

	return wrapError(CodeGitCommand, ErrGitCommand, err, action, detail)
}

func resolveBaseDir(cwd string) (string, error) {
	if trimmed := strings.TrimSpace(cwd); trimmed != "" {
		abs, err := filepath.Abs(filepath.Clean(expandTilde(trimmed)))
		if err != nil {
			return "", wrapError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, err,
				fmt.Sprintf("invalid working directory %q", cwd), "")
		}
		return abs, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", wrapError(CodeGitCommand, ErrGitCommand, err, "determine current working directory", "")
	}
	return filepath.Clean(wd), nil
}

func isDirEmpty(dir string) (bool, error) {
	f, err := os.Open(dir)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()

	_, err = f.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, nil
}

func samePath(a, b string) bool {
	return canonicalLocalPath(a) == canonicalLocalPath(b)
}

func resolveRelativeRemote(remoteURL, repoDir string) string {
	trimmed := strings.TrimSpace(remoteURL)
	if trimmed == "" || strings.Contains(trimmed, "://") {
		return trimmed
	}
	if !startsWithLocalPathPrefix(trimmed) && !pathExists(trimmed) {
		if _, _, ok := splitSCPTarget(trimmed); ok {
			return trimmed
		}
	}
	expanded := expandTilde(trimmed)
	if filepath.IsAbs(expanded) {
		return filepath.Clean(expanded)
	}
	return filepath.Clean(filepath.Join(repoDir, expanded))
}
