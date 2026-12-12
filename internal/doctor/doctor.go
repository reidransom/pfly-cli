package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
	"github.com/reidransom/pfly-cli/internal/output"
)

// Contract check identifiers executed in order by Doctor.Run.
const (
	CheckGitRepo          = "git_repo"
	CheckRemoteMain       = "remote_main"
	CheckMiseTOML         = "mise_toml"
	CheckMiseInstall      = "mise_install"
	CheckRequiredTasks    = "required_tasks"
	CheckTaskPreview      = "task_preview"
	CheckTaskLocalStatus  = "task_local_status"
	CheckTaskRemoteStatus = "task_remote_status"
)

var requiredTaskNames = []string{
	misex.TaskPreview,
	misex.TaskLocalStatus,
	misex.TaskRemoteStatus,
	misex.TaskDeploy,
}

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
	RemoteHead(ctx context.Context, repoDir, branch string) (string, bool, error)
}

// MiseClient is the narrow mise dependency used by Doctor.
// It intentionally excludes any deploy execution method.
type MiseClient interface {
	CheckRootMiseTOML(repoRoot string) (string, error)
	PrepareWorkspace(ctx context.Context, repoRoot string) error
	ListTasks(ctx context.Context, repoRoot string) ([]string, error)
	RunPreview(ctx context.Context, repoRoot string, timeout time.Duration) (misex.PreviewResult, error)
	RunLocalStatus(ctx context.Context, repoRoot string, timeout time.Duration) (misex.LocalPreviewStatus, error)
	RunRemoteStatus(ctx context.Context, repoRoot string, timeout time.Duration) (misex.RemoteStatusResult, error)
}

// ReachabilityFunc probes whether a preview URL is reachable within timeout.
type ReachabilityFunc func(ctx context.Context, rawURL string, timeout time.Duration) bool

// Options configures a Doctor with injectable dependencies.
type Options struct {
	Runner      execx.Runner
	Printer     *output.Printer
	Git         GitClient
	Mise        MiseClient
	GitPath     string
	MisePath    string
	Env         []string
	IsReachable ReachabilityFunc
}

// Doctor validates a website repository against the pFly mise.toml contract without
// mutating remote environments or Git branches.
type Doctor struct {
	git         GitClient
	mise        MiseClient
	isReachable ReachabilityFunc
	printer     *output.Printer
}

// New constructs a Doctor with defaults for any omitted Options fields.
func New(opts Options) *Doctor {
	gitClient := opts.Git
	if gitClient == nil {
		gitClient = gitx.New(gitx.Options{
			Runner:  opts.Runner,
			Printer: opts.Printer,
			GitPath: opts.GitPath,
			Env:     opts.Env,
		})
	}

	miseClient := opts.Mise
	if miseClient == nil {
		miseClient = misex.New(misex.Options{
			Runner:   opts.Runner,
			Printer:  opts.Printer,
			MisePath: opts.MisePath,
			Env:      opts.Env,
		})
	}

	reachFn := opts.IsReachable
	if reachFn == nil {
		reachFn = misex.IsURLReachable
	}

	return &Doctor{
		git:         gitClient,
		mise:        miseClient,
		isReachable: reachFn,
		printer:     opts.Printer,
	}
}

// Run executes repository contract checks in repoDir using default OS clients.
func Run(ctx context.Context, repoDir string, timeout time.Duration) Report {
	return New(Options{}).Run(ctx, repoDir, timeout)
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

	// 2. remote_main
	addCheck(d.checkRemoteMain(ctx, repoRoot, timeout))

	// 3. mise_toml
	miseTOML, err := d.mise.CheckRootMiseTOML(repoRoot)
	if err != nil {
		addCheck(Check{
			Name:    CheckMiseTOML,
			Passed:  false,
			Message: errorSummary(err, fmt.Sprintf("Root mise.toml was not found in %s.", repoRoot)),
			Hint:    "Add a mise.toml file at the repository root defining [tasks.preview], [tasks.local-status], [tasks.remote-status], and [tasks.deploy].",
		})
		return report
	}
	addCheck(Check{
		Name:    CheckMiseTOML,
		Passed:  true,
		Message: fmt.Sprintf("Root mise.toml found at %s.", miseTOML),
	})

	// 4. mise_install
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

	// 5. required_tasks
	tasks, err := d.mise.ListTasks(ctx, repoRoot)
	if err != nil {
		addCheck(Check{
			Name:    CheckRequiredTasks,
			Passed:  false,
			Message: errorSummary(err, "Could not list mise tasks."),
			Hint:    "Ensure `mise tasks --json` succeeds in the repository root.",
		})
		return report
	}

	taskSet := make(map[string]bool, len(tasks))
	for _, name := range tasks {
		taskSet[strings.TrimSpace(name)] = true
	}

	var missing []string
	for _, req := range requiredTaskNames {
		if !taskSet[req] {
			missing = append(missing, req)
		}
	}
	if len(missing) > 0 {
		sections := make([]string, len(missing))
		for i, name := range missing {
			sections[i] = fmt.Sprintf("[tasks.%s]", name)
		}
		addCheck(Check{
			Name:    CheckRequiredTasks,
			Passed:  false,
			Message: fmt.Sprintf("Missing required mise task(s): %s.", strings.Join(missing, ", ")),
			Hint:    fmt.Sprintf("Define %s in root mise.toml.", strings.Join(sections, ", ")),
		})
	} else {
		addCheck(Check{
			Name:    CheckRequiredTasks,
			Passed:  true,
			Message: "Required tasks (preview, local-status, remote-status, deploy) are defined.",
		})
	}

	// 6. task_preview
	if !taskSet[misex.TaskPreview] {
		addCheck(Check{
			Name:    CheckTaskPreview,
			Passed:  false,
			Message: "Cannot verify preview task because `preview` is not defined.",
			Hint:    `Add [tasks.preview] to root mise.toml so it starts Local Preview and prints {"url": "http://..."} to stdout.`,
		})
	} else {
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
	}

	// 7. task_local_status
	if !taskSet[misex.TaskLocalStatus] {
		addCheck(Check{
			Name:    CheckTaskLocalStatus,
			Passed:  false,
			Message: "Cannot verify local-status task because `local-status` is not defined.",
			Hint:    `Add [tasks.local-status] to root mise.toml (for example, jigyll status --json) printing {"running": true, "url": "..."} to stdout.`,
		})
	} else {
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
	}

	// 8. task_remote_status
	if !taskSet[misex.TaskRemoteStatus] {
		addCheck(Check{
			Name:    CheckTaskRemoteStatus,
			Passed:  false,
			Message: "Cannot verify remote-status task because `remote-status` is not defined.",
			Hint:    `Add [tasks.remote-status] to root mise.toml (for example, takeoff site-status --json) printing {"shared_preview": ..., "live_website": ...} to stdout.`,
		})
	} else {
		remoteRes, remoteErr := d.mise.RunRemoteStatus(ctx, repoRoot, timeout)
		if remoteErr != nil {
			addCheck(Check{
				Name:    CheckTaskRemoteStatus,
				Passed:  false,
				Message: errorSummary(remoteErr, "Remote status task failed."),
				Hint:    `Ensure [tasks.remote-status] exits 0, sends logs to stderr, and prints valid JSON {"shared_preview": ..., "live_website": ...} to stdout.`,
			})
		} else {
			addCheck(Check{
				Name:    CheckTaskRemoteStatus,
				Passed:  true,
				Message: summarizeRemoteStatus(remoteRes),
			})
		}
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

func (d *Doctor) checkRemoteMain(ctx context.Context, repoRoot string, timeout time.Duration) Check {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, exists, err := d.git.RemoteHead(ctx, repoRoot, gitx.DefaultLiveBranch)
	check := Check{Name: CheckRemoteMain}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		check.Message = "Timed out checking main on origin."
		check.Hint = "Check your connection or retry with a longer --timeout."
	case errors.Is(err, gitx.ErrNoOrigin):
		check.Message = "The repository has no origin remote."
		check.Hint = "Connect the website repository with git remote add origin <url>."
	case err != nil:
		check.Message = "Could not inspect main on origin."
		check.Hint = "Check the origin URL, network connection and repository access with git ls-remote --heads origin."
	case !exists:
		check.Message = "The main branch is missing on origin."
		check.Hint = "Commit the website and root mise.toml, then run git push -u origin main."
	default:
		check.Passed = true
		check.Message = "The main branch exists on origin."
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
	message := "Remote status task returned valid JSON."
	if len(parts) > 0 {
		message = fmt.Sprintf("Remote status task returned valid JSON (%s deployed).", strings.Join(parts, ", "))
	}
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
