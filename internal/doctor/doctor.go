package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
	"github.com/reidransom/pfly-cli/internal/output"
)

// Contract check identifiers executed in order by Doctor.Run.
const (
	CheckGitRepo          = "git_repo"
	CheckRemoteBranch     = "remote_branch"
	CheckMiseTOML         = "mise_toml"
	CheckRequiredTasks    = "required_tasks"
	CheckMiseInstall      = "mise_install"
	CheckTaskPreview      = "task_preview"
	CheckTaskLocalStatus  = "task_local_status"
	CheckTaskRemoteStatus = "task_remote_status"
)

// Check describes the outcome of a single repository contract check.
type Check struct {
	Name    string `json:"name"`
	Passed  bool   `json:"passed"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// Report aggregates all check outcomes from a Doctor.Run invocation.
type Report struct {
	OK              bool    `json:"ok"`
	RepoRoot        string  `json:"repo_root,omitempty"`
	LocalPreviewURL string  `json:"local_preview_url,omitempty"`
	Checks          []Check `json:"checks"`
}

// GitClient is the narrow read-only Git dependency used by Doctor.
type GitClient interface {
	RepoRoot(ctx context.Context, dir string) (string, error)
	RemoteHeadFor(ctx context.Context, repoDir, remote, branch string) (string, bool, error)
	SnapshotWithContract(ctx context.Context, dir, repository string) (gitx.Snapshot, error)
}

// MiseClient is the narrow mise dependency used by Doctor.
// It intentionally excludes any deploy execution method.
type MiseClient interface {
	CheckRootMiseTOML(repoRoot string) (string, error)
	PrepareWorkspace(ctx context.Context, repoRoot string) error
	RunPreview(ctx context.Context, repoRoot string, timeout time.Duration) (misex.PreviewResult, error)
	RunLocalStatus(ctx context.Context, repoRoot string, timeout time.Duration) (misex.LocalPreviewStatus, error)
}

// ReachabilityFunc probes whether a preview URL is reachable within timeout.
type ReachabilityFunc func(ctx context.Context, rawURL string, timeout time.Duration) bool

// RemoteStatusFunc checks the same branch and binding as status and live planning.
type RemoteStatusFunc func(context.Context, string, gitx.Snapshot, misex.Contract, time.Duration) (misex.RemoteStatusResult, error)

// Options supplies the workspace clients and the CLI's read-only status check.
type Options struct {
	Git          GitClient
	Mise         MiseClient
	RemoteStatus RemoteStatusFunc
	IsReachable  ReachabilityFunc
}

// Doctor verifies the repository without mutating remote environments or Git branches.
type Doctor struct {
	git          GitClient
	mise         MiseClient
	remoteStatus RemoteStatusFunc
	isReachable  ReachabilityFunc
}

func New(opts Options) *Doctor {
	if opts.IsReachable == nil {
		opts.IsReachable = misex.IsURLReachable
	}
	return &Doctor{git: opts.Git, mise: opts.Mise, remoteStatus: opts.RemoteStatus, isReachable: opts.IsReachable}
}

// Run executes repository contract checks in order without modifying Git branches
// or invoking `mise run deploy`.
func (d *Doctor) Run(ctx context.Context, repoDir string, timeout time.Duration) Report {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = misex.DefaultTaskTimeout
	}

	dir := strings.TrimSpace(repoDir)
	if dir == "" {
		if wd, err := os.Getwd(); err == nil && wd != "" {
			dir = wd
		} else {
			dir = "."
		}
	}
	dir = filepath.Clean(dir)

	report := Report{
		Checks: make([]Check, 0, 8),
	}

	addCheck := func(c Check) {
		c.Message = output.Redact(strings.TrimSpace(c.Message))
		c.Hint = output.Redact(strings.TrimSpace(c.Hint))
		report.Checks = append(report.Checks, c)
	}

	// 1. git_repo
	repoRoot, err := d.git.RepoRoot(ctx, dir)
	if err != nil {
		addCheck(Check{
			Name:    CheckGitRepo,
			Passed:  false,
			Message: errorSummary(err, fmt.Sprintf("%s is not a valid Git repository.", dir)),
			Hint:    "Run pfly doctor inside a Git repository or pass --dir <path> pointing to one.",
		})
		return report
	}
	report.RepoRoot = repoRoot
	addCheck(Check{
		Name:    CheckGitRepo,
		Passed:  true,
		Message: fmt.Sprintf("Git repository found at %s.", repoRoot),
	})

	// 2. Probe the current branch independently of missing tasks on unmanaged sites.
	contract, contractErr := misex.ReadContract(repoRoot)
	var snapshot gitx.Snapshot
	var snapshotErr error
	if contractErr == nil || misex.IsUnmanaged(repoRoot) {
		snapshot, snapshotErr = d.git.SnapshotWithContract(ctx, repoRoot, contract.Repository)
	} else {
		snapshotErr = contractErr
	}
	if snapshotErr != nil {
		addCheck(Check{
			Name:    CheckRemoteBranch,
			Message: "Could not determine the website remote.",
			Hint:    errorSummary(snapshotErr, "Check the root mise.toml and website remote configuration."),
		})
	} else {
		addCheck(d.checkRemoteBranch(ctx, repoRoot, snapshot.Remote, snapshot.Branch, timeout))
	}

	// 3. mise_toml
	miseTOML, err := d.mise.CheckRootMiseTOML(repoRoot)
	if err != nil {
		addCheck(Check{
			Name:    CheckMiseTOML,
			Passed:  false,
			Message: errorSummary(err, fmt.Sprintf("Root mise.toml was not found in %s.", repoRoot)),
			Hint:    "Define the website tasks in a regular mise.toml file at the repository root.",
		})
		return report
	}
	addCheck(Check{
		Name:    CheckMiseTOML,
		Passed:  true,
		Message: fmt.Sprintf("Root mise.toml found at %s.", miseTOML),
	})

	// 4. Discover the complete contract before any project execution.
	if contractErr != nil {
		addCheck(Check{
			Name:    CheckRequiredTasks,
			Message: errorSummary(contractErr, "Could not validate the website tasks."),
			Hint:    "Define [tasks.preview], [tasks.local-status] and [tasks.remote-status] in root mise.toml. Add [tasks.deploy] for a generic provider. For a managed website, replace remote-status and deploy with PFLY_REPOSITORY, [tasks.deploy-build] and a matching project.toml.",
		})
		return report
	}
	message := "Required tasks (preview, local-status, remote-status, deploy) are defined."
	if contract.Managed {
		message = "PFLY_REPOSITORY, project.toml and the preview, local-status and deploy-build tasks are configured."
	}
	addCheck(Check{Name: CheckRequiredTasks, Passed: true, Message: message})

	// 5. mise_install
	if err := d.mise.PrepareWorkspace(ctx, repoRoot); err != nil {
		addCheck(Check{
			Name:    CheckMiseInstall,
			Passed:  false,
			Message: errorSummary(err, "Could not trust root mise.toml or install tools."),
			Hint:    "Verify root mise.toml syntax and tool versions by running `mise trust mise.toml && mise install`.",
		})
		return report
	}
	addCheck(Check{
		Name:    CheckMiseInstall,
		Passed:  true,
		Message: "Root mise.toml trusted and tools installed.",
	})

	// 6. task_preview
	previewRes, previewErr := d.mise.RunPreview(ctx, repoRoot, timeout)
	if previewErr != nil {
		addCheck(Check{
			Name:    CheckTaskPreview,
			Passed:  false,
			Message: errorSummary(previewErr, "Preview task failed."),
			Hint:    `Ensure [tasks.preview] exits 0, sends logs to stderr, and prints only a single JSON object {"url": "http(s)://..."} to stdout.`,
		})
	} else {
		probeTimeout := misex.DefaultReachabilityTimeout
		if timeout < probeTimeout {
			probeTimeout = timeout
		}
		if !d.isReachable(ctx, previewRes.URL, probeTimeout) {
			addCheck(Check{
				Name:    CheckTaskPreview,
				Passed:  false,
				Message: fmt.Sprintf("Preview task returned %s, but the URL is not reachable.", previewRes.URL),
				Hint:    "Ensure [tasks.preview] waits until the Local Preview server is listening on the reported URL before exiting.",
			})
		} else {
			report.LocalPreviewURL = previewRes.URL
			addCheck(Check{
				Name:    CheckTaskPreview,
				Passed:  true,
				Message: fmt.Sprintf("Preview task returned reachable URL %s.", previewRes.URL),
			})
		}
	}

	// 7. task_local_status
	localRes, localErr := d.mise.RunLocalStatus(ctx, repoRoot, timeout)
	if localErr != nil {
		addCheck(Check{
			Name:    CheckTaskLocalStatus,
			Passed:  false,
			Message: errorSummary(localErr, "Local status task failed."),
			Hint:    `Ensure [tasks.local-status] exits 0, sends logs to stderr, and prints valid JSON {"running": true, "url": "..."} to stdout.`,
		})
	} else if !localRes.Running {
		addCheck(Check{
			Name:    CheckTaskLocalStatus,
			Passed:  false,
			Message: "Local status task reported running == false after starting preview.",
			Hint:    "Ensure [tasks.preview] keeps the Local Preview server running and [tasks.local-status] detects it and reports running = true.",
		})
	} else {
		msg := "Local status task reported Local Preview running."
		if localRes.URL != "" {
			msg = fmt.Sprintf("Local status task reported Local Preview running at %s.", localRes.URL)
		}
		addCheck(Check{
			Name:    CheckTaskLocalStatus,
			Passed:  true,
			Message: msg,
		})
	}

	// 8. task_remote_status
	var remoteRes misex.RemoteStatusResult
	remoteErr := snapshotErr
	if remoteErr == nil {
		remoteRes, remoteErr = d.remoteStatus(ctx, repoRoot, snapshot, contract, timeout)
	}
	if remoteErr != nil {
		hint := `Ensure [tasks.remote-status] exits 0, sends logs to stderr, and prints valid JSON {"shared_preview": ..., "live_website": ...} to stdout.`
		if contract.Managed {
			hint = "Check your website remote and run pfly login to inspect hosted selections."
		}
		addCheck(Check{
			Name:    CheckTaskRemoteStatus,
			Passed:  false,
			Message: errorSummary(remoteErr, "Could not inspect hosted website status."),
			Hint:    hint,
		})
	} else {
		addCheck(Check{
			Name:    CheckTaskRemoteStatus,
			Passed:  true,
			Message: summarizeRemoteStatus(remoteRes),
		})
	}

	allPassed := len(report.Checks) > 0
	for _, c := range report.Checks {
		if !c.Passed {
			allPassed = false
			break
		}
	}
	report.OK = allPassed
	return report
}

func (d *Doctor) checkRemoteBranch(ctx context.Context, repoRoot, remote, branch string, timeout time.Duration) Check {
	check := Check{Name: CheckRemoteBranch}
	if branch == "" {
		check.Passed = true
		check.Message = "Detached HEAD has no branch to sync. Use Git to check out a branch to sync changes."
		return check
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, exists, err := d.git.RemoteHeadFor(ctx, repoRoot, remote, branch)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		check.Message = "Timed out checking " + branch + " on " + remote + "."
		check.Hint = "Check your connection or retry with a longer --timeout."
	case errors.Is(err, gitx.ErrNoOrigin):
		check.Message = "The repository has no " + remote + " remote."
		check.Hint = "Connect the website repository with git remote add " + remote + " <url>."
	case err != nil:
		check.Message = "Could not inspect " + branch + " on " + remote + "."
		check.Hint = "Check the " + remote + " URL, network connection and repository access with git ls-remote --heads " + remote + "."
	case !exists:
		check.Message = "The branch " + branch + " is missing on " + remote + "."
		check.Hint = "To create its online counterpart, review your work and run git push " + remote + " HEAD."
	default:
		check.Passed = true
		check.Message = "The branch " + branch + " exists on " + remote + "."
	}
	return check
}

func summarizeRemoteStatus(res misex.RemoteStatusResult) string {
	var parts []string
	if !res.SharedPreview.Degraded() && *res.SharedPreview.Deployed {
		parts = append(parts, "shared_preview")
	}
	if !res.LiveWebsite.Degraded() && *res.LiveWebsite.Deployed {
		parts = append(parts, "live_website")
	}
	message := "Remote status task returned valid JSON"
	if res.LiveWebsite != nil && res.LiveWebsite.Generation != nil {
		message = "Read the current hosting selections"
	}
	if len(parts) > 0 {
		message += fmt.Sprintf(" (%s deployed)", strings.Join(parts, ", "))
	}
	message += "."
	if len(res.Warnings) > 0 {
		message += " " + strings.Join(res.Warnings, " ")
	}
	return message
}

func errorSummary(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	var miseErr *misex.Error
	if errors.As(err, &miseErr) {
		if d := strings.TrimSpace(miseErr.Details); d != "" {
			if firstLine, _, _ := strings.Cut(d, "\n"); strings.TrimSpace(firstLine) != "" {
				return firstLine
			}
		}
		if m := strings.TrimSpace(miseErr.Message); m != "" {
			return m
		}
	}
	var gitErr *gitx.Error
	if errors.As(err, &gitErr) {
		if m := strings.TrimSpace(gitErr.Message); m != "" {
			return m
		}
	}
	if s := strings.TrimSpace(err.Error()); s != "" {
		return s
	}
	return fallback
}
