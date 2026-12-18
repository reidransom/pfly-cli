package misex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

// DefaultTaskTimeout is the default timeout for mise preview/status tasks.
const DefaultTaskTimeout = 30 * time.Second

// Mise launches tasks in separate process groups. Let it forward SIGTERM
// to those groups before forcibly stopping the launcher on cancellation.
const miseCancelGrace = time.Second

// Options configures a misex Client with injectable command runner, printer, and environment.
type Options struct {
	Runner   execx.Runner
	Printer  *output.Printer
	MisePath string
	Env      []string
}

// Client executes mise workspace and task operations through execx.Runner.
type Client struct {
	runner   execx.Runner
	printer  *output.Printer
	misePath string
	env      []string
}

// Canonical mise task names for the pFly workflow contract.
const (
	TaskPreview      = "preview"
	TaskLocalStatus  = "local-status"
	TaskRemoteStatus = "remote-status"
	TaskDeploy       = "deploy"
)

// PreviewResult is the JSON contract emitted on stdout by `mise run preview`.
type PreviewResult struct {
	URL string `json:"url"`
}

// LocalPreviewStatus describes Local Preview state reported by `mise run local-status`.
type LocalPreviewStatus struct {
	Running bool   `json:"running"`
	URL     string `json:"url,omitempty"`
}

// RemoteEnvironmentStatus describes Shared Preview or Live Website state
// reported by `mise run remote-status`.
type RemoteEnvironmentStatus struct {
	Branch     string `json:"branch,omitempty"`
	URL        string `json:"url,omitempty"`
	Deployed   *bool  `json:"deployed"`
	State      string `json:"state,omitempty"`
	DeployedAt string `json:"deployed_at,omitempty"`
}

// Degraded reports when inspection cannot establish deployment status, even
// if the provider included a fallback deployed:false.
func (s *RemoteEnvironmentStatus) Degraded() bool {
	if s == nil || s.Deployed == nil {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(s.State)) {
	case "degraded", "unavailable", "error", "unknown", "inspection_failed":
		return true
	}
	return false
}

// RemoteStatusResult is the JSON contract emitted on stdout by `mise run remote-status`.
type RemoteStatusResult struct {
	SharedPreview *RemoteEnvironmentStatus `json:"shared_preview"`
	LiveWebsite   *RemoteEnvironmentStatus `json:"live_website"`
	Warnings      []string                 `json:"-"`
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

	misePath := strings.TrimSpace(opts.MisePath)
	if misePath == "" {
		misePath = "mise"
	}

	return &Client{
		runner:   runner,
		printer:  opts.Printer,
		misePath: misePath,
		env:      env,
	}
}

// CheckRootMiseTOML verifies that <repoRoot>/mise.toml exists as a regular file
// and returns its exact path.
func (c *Client) CheckRootMiseTOML(repoRoot string) (string, error) {
	trimmed := strings.TrimSpace(repoRoot)
	if trimmed == "" {
		return "", newError(CodeMissingMiseTOML, ErrMissingMiseTOML,
			"repository root path is required",
			"expected a root mise.toml file")
	}

	cleanRoot := filepath.Clean(trimmed)
	// A path-list separator would silently turn the ceiling into two paths,
	// allowing mise to discover and trust unrelated parent configurations.
	if strings.ContainsRune(filepath.Dir(cleanRoot), os.PathListSeparator) {
		return "", newError(CodeMiseTrustFailed, ErrMiseTrustFailed,
			"Could not isolate the website configuration.",
			"Choose a parent folder whose path does not contain a colon.")
	}
	miseTOML := filepath.Join(cleanRoot, "mise.toml")

	info, err := os.Lstat(miseTOML)
	if err != nil {
		if os.IsNotExist(err) {
			return "", newError(CodeMissingMiseTOML, ErrMissingMiseTOML,
				fmt.Sprintf("root mise.toml was not found in %s", cleanRoot),
				fmt.Sprintf("expected regular file at %s", miseTOML))
		}
		return "", wrapError(CodeMissingMiseTOML, ErrMissingMiseTOML, err,
			fmt.Sprintf("could not inspect %s", miseTOML), "")
	}

	if !info.Mode().IsRegular() {
		return "", newError(CodeMissingMiseTOML, ErrMissingMiseTOML,
			fmt.Sprintf("root mise.toml at %s is not a regular file", miseTOML), "")
	}

	return miseTOML, nil
}

// TrustRoot verifies <repoRoot>/mise.toml exists as a regular file and trusts
// only that exact root file via `mise trust <repoRoot>/mise.toml`.
func (c *Client) TrustRoot(ctx context.Context, repoRoot string) error {
	miseTOML, err := c.CheckRootMiseTOML(repoRoot)
	if err != nil {
		return err
	}

	cleanRoot := filepath.Dir(miseTOML)
	c.verbosef("trusting root mise config %s", miseTOML)

	res, err := c.execMise(ctx, cleanRoot, "trust", miseTOML)
	if err != nil {
		return wrapError(CodeMiseTrustFailed, ErrMiseTrustFailed, err,
			"Could not trust project configuration.",
			commandDetail(res))
	}

	c.logVerboseOutput("mise trust", res)
	return nil
}

// PrepareWorkspace verifies <repoRoot>/mise.toml exists as a regular file,
// trusts only that root mise.toml, and runs `mise install` in repoRoot.
// Routine stdout/stderr is hidden on success in default mode and surfaced on failure or --verbose.
func (c *Client) PrepareWorkspace(ctx context.Context, repoRoot string) error {
	if err := c.TrustRoot(ctx, repoRoot); err != nil {
		return err
	}

	cleanRoot := filepath.Clean(strings.TrimSpace(repoRoot))
	c.verbosef("installing project tools via mise install in %s", cleanRoot)

	res, err := c.execMise(ctx, cleanRoot, "install")
	if err != nil {
		return wrapError(CodeMiseInstall, ErrMiseInstall, err,
			"Could not install required tools.",
			commandDetail(res))
	}

	c.logVerboseOutput("mise install", res)
	return nil
}

type taskEntry struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

func (c *Client) taskEntries(ctx context.Context, repoRoot string) ([]taskEntry, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(repoRoot))
	c.verbosef("listing mise tasks in %s", cleanRoot)

	res, err := c.execMise(ctx, cleanRoot, "tasks", "--json")
	if err != nil {
		return nil, wrapError(CodeMiseTasksFailed, ErrMiseTasksFailed, err,
			"Could not list project tasks.",
			commandDetail(res))
	}

	// The task listing contains full scripts. Keep it out of diagnostics.
	var entries []taskEntry
	if err := decodeStrictJSONArray(res.Stdout, &entries); err != nil {
		return nil, wrapError(CodeMiseTasksFailed, ErrMiseTasksFailed, err,
			"Could not parse project tasks.",
			err.Error())
	}
	return entries, nil
}

// CheckDeployTask rejects a deploy task inherited from a parent or global config.
func (c *Client) CheckDeployTask(ctx context.Context, repoRoot string) error {
	entries, err := c.taskEntries(ctx, repoRoot)
	if err != nil {
		return err
	}
	for _, task := range entries {
		if task.Name == TaskDeploy && task.Source == filepath.Join(repoRoot, "mise.toml") {
			return nil
		}
	}
	return newError(CodeMiseTasksFailed, errors.Join(ErrMiseTasksFailed, ErrDeployTaskMissing),
		"Ask the developer to add a deployment task to the website configuration.", "")
}

// ListTasks runs `mise tasks --json` in repoRoot and returns the declared task names.
func (c *Client) ListTasks(ctx context.Context, repoRoot string) ([]string, error) {
	entries, err := c.taskEntries(ctx, repoRoot)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(entries))
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}

	return names, nil
}

// RunPreview runs `mise run --quiet --output interleave preview` in repoRoot with timeout,
// strictly parses stdout as a PreviewResult JSON object, and validates the returned HTTP(S) URL.
func (c *Client) RunPreview(ctx context.Context, repoRoot string, timeout time.Duration) (PreviewResult, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(repoRoot))
	runCtx, cancel := withOptionalTimeout(ctx, timeout)
	defer cancel()

	c.verbosef("running mise preview task in %s", cleanRoot)
	res, err := c.execMise(runCtx, cleanRoot, "run", "--quiet", "--output", "interleave", "preview")
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			reason := fmt.Sprintf("preview task timed out after %s", timeout)
			return PreviewResult{}, wrapError(CodePreviewFailed, ErrPreviewFailed, runCtx.Err(),
				"Could not start Local Preview.",
				formatTaskFailureDetail(reason, res))
		}
		return PreviewResult{}, wrapError(CodePreviewFailed, ErrPreviewFailed, err,
			"Could not start Local Preview.",
			commandDetail(res))
	}

	var result PreviewResult
	if err := decodeStrictJSONObject(res.Stdout, &result); err != nil {
		return PreviewResult{}, wrapError(CodePreviewFailed, ErrPreviewFailed, err,
			"Could not start Local Preview.",
			formatTaskFailureDetail("preview task did not return a valid JSON object on stdout: "+err.Error(), res))
	}

	if _, err := ValidateHTTPURL(result.URL); err != nil {
		return PreviewResult{}, wrapError(CodePreviewFailed, ErrPreviewFailed, err,
			"Could not start Local Preview.",
			formatTaskFailureDetail("preview task returned an invalid URL: "+err.Error(), res))
	}

	if stderr := strings.TrimSpace(res.Stderr); stderr != "" {
		c.verbosef("mise preview stderr: %s", stderr)
	}
	return result, nil
}

// RunLocalStatus runs `mise run --quiet --output interleave local-status` in repoRoot with timeout,
// strictly parses stdout as LocalPreviewStatus JSON (matching `jigyll status --json`), and validates fields.
func (c *Client) RunLocalStatus(ctx context.Context, repoRoot string, timeout time.Duration) (LocalPreviewStatus, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(repoRoot))
	runCtx, cancel := withOptionalTimeout(ctx, timeout)
	defer cancel()

	c.verbosef("running mise %s task in %s", TaskLocalStatus, cleanRoot)
	res, err := c.execMise(runCtx, cleanRoot, "run", "--quiet", "--output", "interleave", TaskLocalStatus)
	token, _ := execx.EnvValue(c.env, "DASH_API_TOKEN")
	res.Stderr = output.RedactWithSecrets(res.Stderr, token, os.Getenv("DASH_API_TOKEN"))
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			reason := fmt.Sprintf("%s task timed out after %s", TaskLocalStatus, timeout)
			return LocalPreviewStatus{}, newError(CodeStatusFailed, errors.Join(ErrStatusFailed, runCtx.Err()),
				"Could not inspect Local Preview status.",
				formatTaskFailureDetail(reason, res))
		}
		return LocalPreviewStatus{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
			"Could not inspect Local Preview status.",
			commandDetail(res))
	}

	if stderr := strings.TrimSpace(res.Stderr); stderr != "" {
		c.verbosef("mise %s stderr: %s", TaskLocalStatus, stderr)
	}

	type rawLocalStatus struct {
		Running *bool  `json:"running"`
		URL     string `json:"url"`
	}

	var raw rawLocalStatus
	if err := decodeStrictJSONObject(res.Stdout, &raw); err != nil {
		return LocalPreviewStatus{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
			"Could not inspect Local Preview status.",
			formatTaskFailureDetail("local-status task did not return a valid JSON object on stdout: "+err.Error(), res))
	}

	if raw.Running == nil {
		return LocalPreviewStatus{}, newError(CodeStatusFailed, ErrStatusFailed,
			"Could not inspect Local Preview status.",
			formatTaskFailureDetail("local-status output is missing required running boolean", res))
	}
	if raw.URL != "" {
		if _, err := ValidateHTTPURL(raw.URL); err != nil {
			return LocalPreviewStatus{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
				"Could not inspect Local Preview status.",
				formatTaskFailureDetail("local-status output has invalid url: "+err.Error(), res))
		}
	}

	return LocalPreviewStatus{
		Running: *raw.Running,
		URL:     raw.URL,
	}, nil
}

// RunRemoteStatus runs `mise run --quiet --output interleave remote-status` in repoRoot with timeout,
// strictly parses stdout as RemoteStatusResult JSON (matching `takeoff site-status --json`), and validates URLs.
func (c *Client) RunRemoteStatus(ctx context.Context, repoRoot string, timeout time.Duration) (RemoteStatusResult, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(repoRoot))
	runCtx, cancel := withOptionalTimeout(ctx, timeout)
	defer cancel()

	c.verbosef("running mise %s task in %s", TaskRemoteStatus, cleanRoot)
	res, err := c.execMise(runCtx, cleanRoot, "run", "--quiet", "--output", "interleave", TaskRemoteStatus)
	token, _ := execx.EnvValue(c.env, "DASH_API_TOKEN")
	res.Stderr = output.RedactWithSecrets(res.Stderr, token, os.Getenv("DASH_API_TOKEN"))
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			reason := fmt.Sprintf("%s task timed out after %s", TaskRemoteStatus, timeout)
			return RemoteStatusResult{}, newError(CodeStatusFailed, errors.Join(ErrStatusFailed, runCtx.Err()),
				"Could not inspect remote website status.",
				formatTaskFailureDetail(reason, res))
		}
		return RemoteStatusResult{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
			"Could not inspect remote website status.",
			commandDetail(res))
	}

	var rawMap map[string]json.RawMessage
	if err := decodeStrictJSONObject(res.Stdout, &rawMap); err != nil {
		return RemoteStatusResult{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
			"Could not inspect remote website status.",
			formatTaskFailureDetail("remote-status task did not return a valid JSON object on stdout: "+err.Error(), res))
	}

	_, hasShared := rawMap["shared_preview"]
	_, hasLive := rawMap["live_website"]
	if !hasShared && !hasLive {
		return RemoteStatusResult{}, newError(CodeStatusFailed, ErrStatusFailed,
			"Could not inspect remote website status.",
			formatTaskFailureDetail("remote-status output must include shared_preview or live_website", res))
	}

	var result RemoteStatusResult
	if err := decodeStrictJSONObject(res.Stdout, &result); err != nil {
		return RemoteStatusResult{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
			"Could not inspect remote website status.",
			formatTaskFailureDetail("remote-status task returned malformed status JSON: "+err.Error(), res))
	}

	if result.SharedPreview != nil && result.SharedPreview.URL != "" {
		if _, err := ValidateHTTPURL(result.SharedPreview.URL); err != nil {
			return RemoteStatusResult{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
				"Could not inspect remote website status.",
				formatTaskFailureDetail("remote-status output has invalid shared_preview.url: "+err.Error(), res))
		}
	}
	if result.LiveWebsite != nil && result.LiveWebsite.URL != "" {
		if _, err := ValidateHTTPURL(result.LiveWebsite.URL); err != nil {
			return RemoteStatusResult{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
				"Could not inspect remote website status.",
				formatTaskFailureDetail("remote-status output has invalid live_website.url: "+err.Error(), res))
		}
	}

	for line := range strings.SplitSeq(res.Stderr, "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(strings.ToLower(line), "warning:") {
			result.Warnings = append(result.Warnings, line)
		} else if line != "" {
			c.verbosef("mise %s stderr: %s", TaskRemoteStatus, line)
		}
	}
	return result, nil
}

func (c *Client) execMise(ctx context.Context, dir string, args ...string) (execx.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	spec, err := c.workspaceSpec(dir, args...)
	if err != nil {
		return execx.Result{Stderr: err.Error()}, err
	}
	return c.runner.Run(ctx, spec)
}

func (c *Client) workspaceSpec(dir string, args ...string) (execx.Spec, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return execx.Spec{}, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return execx.Spec{}, err
	}
	// mise install and run automatically trust their active project configs.
	// Stop discovery before the repository's parent, even from a symlinked path.
	// Ignore local task overrides and alternate tool version files.
	env := execx.MergeEnv(c.env,
		"MISE_OVERRIDE_CONFIG_FILENAMES=mise.toml",
		"MISE_OVERRIDE_TOOL_VERSIONS_FILENAMES=none",
	)
	if parent := filepath.Dir(root); parent != root {
		if strings.ContainsRune(parent, os.PathListSeparator) {
			return execx.Spec{}, errors.New("move the workspace to a path without a path-list separator to restrict mise configuration discovery")
		}
		ceiling, _ := execx.EnvValue(env, "MISE_CEILING_PATHS")
		paths := append(filepath.SplitList(ceiling), parent)
		env = execx.MergeEnv(env, "MISE_CEILING_PATHS="+strings.Join(paths, string(os.PathListSeparator)))
	}
	return execx.Spec{
		Name:        c.misePath,
		Args:        args,
		Dir:         dir,
		Env:         env,
		CancelGrace: miseCancelGrace,
	}, nil
}

func (c *Client) verbosef(format string, args ...any) {
	if c.printer != nil {
		c.printer.Verbosef(format, args...)
	}
}

func (c *Client) logVerboseOutput(label string, res execx.Result) {
	if c.printer == nil || !c.printer.IsVerbose() {
		return
	}
	if out := strings.TrimSpace(res.Stdout); out != "" {
		c.printer.Verbosef("%s stdout: %s", label, out)
	}
	if errOut := strings.TrimSpace(res.Stderr); errOut != "" {
		c.printer.Verbosef("%s stderr: %s", label, errOut)
	}
}

func withOptionalTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout > 0 {
		return context.WithTimeout(ctx, timeout)
	}
	return ctx, func() {}
}

func commandDetail(res execx.Result) string {
	detail := strings.TrimSpace(res.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(res.Stdout)
	}
	return output.Redact(detail)
}

func formatTaskFailureDetail(reason string, res execx.Result) string {
	reason = output.Redact(strings.TrimSpace(reason))
	captured := commandDetail(res)
	switch {
	case reason != "" && captured != "":
		return fmt.Sprintf("%s\n%s", reason, captured)
	case captured != "":
		return captured
	default:
		return reason
	}
}

func decodeStrictJSONObject(raw string, dst any) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("stdout was empty")
	}
	if !strings.HasPrefix(trimmed, "{") {
		return errors.New("stdout must be a JSON object")
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected trailing data after JSON object")
	}
	return nil
}

func decodeStrictJSONArray(raw string, dst any) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("stdout was empty")
	}
	if !strings.HasPrefix(trimmed, "[") {
		return errors.New("stdout must be a JSON array")
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected trailing data after JSON array")
	}
	return nil
}
