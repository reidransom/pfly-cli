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

// PreviewResult is the JSON contract emitted on stdout by `mise run preview`.
type PreviewResult struct {
	URL string `json:"url"`
}

// LocalPreviewStatus describes Local Preview state reported by `mise run status`.
type LocalPreviewStatus struct {
	Running bool   `json:"running"`
	URL     string `json:"url,omitempty"`
}

// RemoteEnvironmentStatus describes a remote deployment environment (Shared Preview or Live Website)
// reported by `mise run status`.
type RemoteEnvironmentStatus struct {
	Branch     string `json:"branch,omitempty"`
	URL        string `json:"url,omitempty"`
	Deployed   bool   `json:"deployed"`
	State      string `json:"state,omitempty"`
	DeployedAt string `json:"deployed_at,omitempty"`
}

// StatusResult is the JSON contract emitted on stdout by `mise run status`.
type StatusResult struct {
	LocalPreview  *LocalPreviewStatus      `json:"local_preview"`
	SharedPreview *RemoteEnvironmentStatus `json:"shared_preview,omitempty"`
	LiveWebsite   *RemoteEnvironmentStatus `json:"live_website,omitempty"`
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
	miseTOML := filepath.Join(cleanRoot, "mise.toml")

	info, err := os.Stat(miseTOML)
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

// ListTasks runs `mise tasks --json` in repoRoot and returns the declared task names.
func (c *Client) ListTasks(ctx context.Context, repoRoot string) ([]string, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(repoRoot))
	c.verbosef("listing mise tasks in %s", cleanRoot)

	res, err := c.execMise(ctx, cleanRoot, "tasks", "--json")
	if err != nil {
		return nil, wrapError(CodeMiseTasksFailed, ErrMiseTasksFailed, err,
			"Could not list project tasks.",
			commandDetail(res))
	}

	c.logVerboseOutput("mise tasks", res)

	type taskEntry struct {
		Name string `json:"name"`
	}

	var entries []taskEntry
	if err := decodeStrictJSONArray(res.Stdout, &entries); err != nil {
		return nil, wrapError(CodeMiseTasksFailed, ErrMiseTasksFailed, err,
			"Could not parse project tasks.",
			formatTaskFailureDetail(err.Error(), res))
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

	if stderr := strings.TrimSpace(res.Stderr); stderr != "" {
		c.verbosef("mise preview stderr: %s", stderr)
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

	return result, nil
}

// RunStatus runs `mise run --quiet --output interleave status` in repoRoot with timeout,
// strictly parses stdout as a StatusResult JSON object, and validates required fields.
func (c *Client) RunStatus(ctx context.Context, repoRoot string, timeout time.Duration) (StatusResult, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(repoRoot))
	runCtx, cancel := withOptionalTimeout(ctx, timeout)
	defer cancel()

	c.verbosef("running mise status task in %s", cleanRoot)
	res, err := c.execMise(runCtx, cleanRoot, "run", "--quiet", "--output", "interleave", "status")
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			reason := fmt.Sprintf("status task timed out after %s", timeout)
			return StatusResult{}, wrapError(CodeStatusFailed, ErrStatusFailed, runCtx.Err(),
				"Could not inspect website status.",
				formatTaskFailureDetail(reason, res))
		}
		return StatusResult{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
			"Could not inspect website status.",
			commandDetail(res))
	}

	if stderr := strings.TrimSpace(res.Stderr); stderr != "" {
		c.verbosef("mise status stderr: %s", stderr)
	}

	type rawLocalPreview struct {
		Running *bool  `json:"running"`
		URL     string `json:"url"`
	}
	type rawStatus struct {
		LocalPreview  *rawLocalPreview         `json:"local_preview"`
		SharedPreview *RemoteEnvironmentStatus `json:"shared_preview"`
		LiveWebsite   *RemoteEnvironmentStatus `json:"live_website"`
	}

	var raw rawStatus
	if err := decodeStrictJSONObject(res.Stdout, &raw); err != nil {
		return StatusResult{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
			"Could not inspect website status.",
			formatTaskFailureDetail("status task did not return a valid JSON object on stdout: "+err.Error(), res))
	}

	if raw.LocalPreview == nil {
		return StatusResult{}, newError(CodeStatusFailed, ErrStatusFailed,
			"Could not inspect website status.",
			formatTaskFailureDetail("status output is missing required local_preview object", res))
	}
	if raw.LocalPreview.Running == nil {
		return StatusResult{}, newError(CodeStatusFailed, ErrStatusFailed,
			"Could not inspect website status.",
			formatTaskFailureDetail("status output is missing required local_preview.running boolean", res))
	}
	if raw.LocalPreview.URL != "" {
		if _, err := ValidateHTTPURL(raw.LocalPreview.URL); err != nil {
			return StatusResult{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
				"Could not inspect website status.",
				formatTaskFailureDetail("status output has invalid local_preview.url: "+err.Error(), res))
		}
	}

	if raw.SharedPreview != nil && raw.SharedPreview.URL != "" {
		if _, err := ValidateHTTPURL(raw.SharedPreview.URL); err != nil {
			return StatusResult{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
				"Could not inspect website status.",
				formatTaskFailureDetail("status output has invalid shared_preview.url: "+err.Error(), res))
		}
	}
	if raw.LiveWebsite != nil && raw.LiveWebsite.URL != "" {
		if _, err := ValidateHTTPURL(raw.LiveWebsite.URL); err != nil {
			return StatusResult{}, wrapError(CodeStatusFailed, ErrStatusFailed, err,
				"Could not inspect website status.",
				formatTaskFailureDetail("status output has invalid live_website.url: "+err.Error(), res))
		}
	}

	return StatusResult{
		LocalPreview: &LocalPreviewStatus{
			Running: *raw.LocalPreview.Running,
			URL:     raw.LocalPreview.URL,
		},
		SharedPreview: raw.SharedPreview,
		LiveWebsite:   raw.LiveWebsite,
	}, nil
}

func (c *Client) execMise(ctx context.Context, dir string, args ...string) (execx.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return c.runner.Run(ctx, execx.Spec{
		Name: c.misePath,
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
