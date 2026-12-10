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
	CheckGitRepo       = "git_repo"
	CheckMiseTOML      = "mise_toml"
	CheckMiseInstall   = "mise_install"
	CheckRequiredTasks = "required_tasks"
	CheckTaskPreview   = "task_preview"
	CheckTaskStatus    = "task_status"
)

// RequiredTasks lists the mise tasks required by the pFly repository contract.
var RequiredTasks = []string{"preview", "status", "deploy"}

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
}

// MiseClient is the narrow mise dependency used by Doctor.
// It intentionally excludes any deploy execution method.
type MiseClient interface {
	CheckRootMiseTOML(repoRoot string) (string, error)
	PrepareWorkspace(ctx context.Context, repoRoot string) error
	ListTasks(ctx context.Context, repoRoot string) ([]string, error)
	RunPreview(ctx context.Context, repoRoot string, timeout time.Duration) (misex.PreviewResult, error)
	RunStatus(ctx context.Context, repoRoot string, timeout time.Duration) (misex.StatusResult, error)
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

// Run executes the 6 repository contract checks in repoDir using default OS clients.
func Run(ctx context.Context, repoDir string, timeout time.Duration) Report {
	return New(Options{}).Run(ctx, repoDir, timeout)
}

// Run executes the 6 repository contract checks in order without modifying Git branches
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
		Checks: make([]Check, 0, 6),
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

	// 2. mise_toml
	miseTOML, err := d.mise.CheckRootMiseTOML(repoRoot)
	if err != nil {
		addCheck(Check{
			Name:    CheckMiseTOML,
			Passed:  false,
			Message: errorSummary(err, fmt.Sprintf("Root mise.toml was not found in %s.", repoRoot)),
			Hint:    "Add a mise.toml file at the repository root defining [tasks.preview], [tasks.status], and [tasks.deploy].",
		})
		return report
	}
	addCheck(Check{
		Name:    CheckMiseTOML,
		Passed:  true,
		Message: fmt.Sprintf("Root mise.toml found at %s.", miseTOML),
	})

	// 3. mise_install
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

	// 4. required_tasks
	tasks, err := d.mise.ListTasks(ctx, repoRoot)
	if err != nil {
		addCheck(Check{
			Name:    CheckRequiredTasks,
			Passed:  false,
			Message: errorSummary(err, "Could not list mise tasks."),
			Hint:    "Ensure `mise tasks --json` succeeds in the repository root and lists preview, status, and deploy.",
		})
		return report
	}

	taskSet := make(map[string]bool, len(tasks))
	for _, name := range tasks {
		taskSet[strings.TrimSpace(name)] = true
	}

	var missing []string
	for _, req := range RequiredTasks {
		if !taskSet[req] {
			missing = append(missing, req)
		}
	}
	if len(missing) > 0 {
		addCheck(Check{
			Name:    CheckRequiredTasks,
			Passed:  false,
			Message: fmt.Sprintf("Missing required mise tasks: %s.", strings.Join(missing, ", ")),
			Hint:    fmt.Sprintf("Define %s in root mise.toml.", formatTaskHeaders(missing)),
		})
	} else {
		addCheck(Check{
			Name:    CheckRequiredTasks,
			Passed:  true,
			Message: "Required tasks defined: preview, status, deploy.",
		})
	}

	// 5. task_preview
	if !taskSet["preview"] {
		addCheck(Check{
			Name:    CheckTaskPreview,
			Passed:  false,
			Message: "Task `preview` is not defined in root mise.toml.",
			Hint:    `Define [tasks.preview] in root mise.toml that starts Local Preview and prints {"url": "http://127.0.0.1:<port>"} JSON to stdout.`,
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

	// 6. task_status
	if !taskSet["status"] {
		addCheck(Check{
			Name:    CheckTaskStatus,
			Passed:  false,
			Message: "Task `status` is not defined in root mise.toml.",
			Hint:    `Define [tasks.status] in root mise.toml that prints status JSON containing {"local_preview": {"running": true, "url": "..."}} to stdout.`,
		})
	} else {
		statusRes, statusErr := d.mise.RunStatus(ctx, repoRoot, timeout)
		if statusErr != nil {
			addCheck(Check{
				Name:    CheckTaskStatus,
				Passed:  false,
				Message: errorSummary(statusErr, "Status task failed."),
				Hint:    `Ensure [tasks.status] exits 0, sends logs to stderr, and prints valid status JSON containing {"local_preview": {"running": true, "url": "..."}} to stdout.`,
			})
		} else if statusRes.LocalPreview == nil || !statusRes.LocalPreview.Running {
			addCheck(Check{
				Name:    CheckTaskStatus,
				Passed:  false,
				Message: "Status task reported local_preview.running == false after starting preview.",
				Hint:    "Ensure [tasks.preview] keeps the Local Preview server running and [tasks.status] detects it and reports local_preview.running = true.",
			})
		} else {
			msg := "Status task reported Local Preview running."
			if statusRes.LocalPreview.URL != "" {
				msg = fmt.Sprintf("Status task reported Local Preview running at %s.", statusRes.LocalPreview.URL)
			}
			addCheck(Check{
				Name:    CheckTaskStatus,
				Passed:  true,
				Message: msg,
			})
		}
	}

	allPassed := len(report.Checks) == 6
	for _, c := range report.Checks {
		if !c.Passed {
			allPassed = false
			break
		}
	}
	report.OK = allPassed
	return report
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

func formatTaskHeaders(tasks []string) string {
	headers := make([]string, len(tasks))
	for i, name := range tasks {
		headers[i] = fmt.Sprintf("[tasks.%s]", name)
	}
	switch len(headers) {
	case 0:
		return ""
	case 1:
		return headers[0]
	case 2:
		return headers[0] + " and " + headers[1]
	default:
		return strings.Join(headers[:len(headers)-1], ", ") + ", and " + headers[len(headers)-1]
	}
}
