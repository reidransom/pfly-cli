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
	takeoffBinary execx.TrustedBinary
	runner        execx.Runner
	printer       *output.Printer
	misePath      string
	env           []string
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
	return rootMiseTOML(repoRoot)
}

func rootMiseTOML(repoRoot string) (string, error) {
	trimmed := strings.TrimSpace(repoRoot)
	if trimmed == "" {
		return "", newError(CodeMissingMiseTOML, ErrMissingMiseTOML,
			"repository root path is required",
			"expected a root mise.toml file")
	}

	cleanRoot := filepath.Clean(trimmed)
	// A path-list separator would silently turn the ceiling into two paths,
	// allowing mise to discover and trust unrelated parent configurations.
	if strings.ContainsRune(cleanRoot, os.PathListSeparator) {
		return "", newError(CodeMiseTrustFailed, ErrMiseTrustFailed,
			"Could not isolate the website configuration.",
			"Choose a website folder whose path does not contain a colon.")
	}
	miseTOML := filepath.Join(cleanRoot, "mise.toml")

	info, err := os.Lstat(miseTOML)
	if err != nil {
		if os.IsNotExist(err) {
			return "", newError(CodeMissingMiseTOML, errors.Join(ErrMissingMiseTOML, os.ErrNotExist),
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

func (c *Client) execMise(ctx context.Context, dir string, args ...string) (execx.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	spec, err := c.workspaceSpec(dir, args...)
	if err != nil {
		return execx.Result{Stderr: err.Error()}, err
	}
	spec.CaptureLimit = 64 << 10
	res, err := c.runner.Run(ctx, spec)
	if err == nil && (res.StdoutTruncated || res.StderrTruncated) && (args[0] == "run" || args[len(args)-1] == "--show") {
		return execx.Result{}, errors.New("mise response exceeded the size limit")
	}
	return res, err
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
	p, err := readProject(root)
	if err != nil {
		return execx.Spec{}, err
	}
	if len(args) > 0 && args[0] == "run" {
		task := args[len(args)-1]
		if p.Managed && task != TaskPreview && task != TaskLocalStatus && task != TaskDeployBuild {
			return execx.Spec{}, invalidContract("Hosting operations cannot run as website tasks.")
		}
		if !workflowTask(task) || p.tasks[task] == nil {
			return execx.Spec{}, invalidContract("Define the requested website task in the root file.")
		}
		if task == TaskDeploy {
			if err := p.requireContract(); err != nil {
				return execx.Spec{}, err
			}
		}
	}
	return execx.Spec{
		Name:        c.misePath,
		Args:        args,
		Dir:         dir,
		Env:         p.workspaceEnv(root, c.env),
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
	dec.UseNumber()
	if err := checkJSONKeys(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected trailing data after JSON object")
	}
	return json.Unmarshal([]byte(trimmed), dst)
}

// Go's struct unmarshaler accepts duplicate keys and case aliases. Check all
// objects, including nested status payloads, before decoding the result.
func checkJSONKeys(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok != json.Delim('{') && tok != json.Delim('[') {
		return nil
	}
	seen := make(map[string]bool)
	for dec.More() {
		if tok == json.Delim('{') {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[strings.ToUpper(name)] {
				return errors.New("invalid or duplicate JSON field")
			}
			seen[strings.ToUpper(name)] = true
		}
		if err := checkJSONKeys(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}
