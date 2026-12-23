package misex

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

// DefaultDeployTimeout is the default for the share and publish flags.
const DefaultDeployTimeout = 10 * time.Minute

const (
	deployOutputLimit   = 64 << 10
	minAmbientSecretLen = 8
)

var ambientSecretName = regexp.MustCompile(`(^|_)(TOKEN|KEY|PASSWORD|PASSWD|SECRET|CREDENTIALS?|BEARER)$`)

type DeployOptions struct {
	Revision    string
	Branch      string
	Environment string
	TargetURL   string
	Timeout     time.Duration
}

type DeployResult struct {
	URL         string `json:"url"`
	Branch      string `json:"branch"`
	Environment string `json:"environment"`
	UploadID    string `json:"upload_id,omitempty"`
	OperationID string `json:"operation_id,omitempty"`
	ManifestID  string `json:"manifest_id,omitempty"`
}

func (opts DeployOptions) valid(root string) bool {
	return strings.TrimSpace(root) != "" && strings.TrimSpace(opts.Revision) != "" && strings.TrimSpace(opts.Branch) != "" &&
		(opts.Environment == "preview" || opts.Environment == "live") && (opts.Branch == "main") == (opts.Environment == "live")
}

func (opts DeployOptions) env() []string {
	env := []string{"PFLY_REVISION=" + opts.Revision, "PFLY_BRANCH=" + opts.Branch, "PFLY_ENVIRONMENT=" + opts.Environment}
	if opts.Environment == "live" {
		env = append(env, "PFLY_TARGET_URL="+opts.TargetURL)
	}
	return env
}

// RunDeploy runs the generic provider's single task. Never accept managed
// transfer identifiers from a generic provider.
func (c *Client) RunDeploy(ctx context.Context, repoRoot string, opts DeployOptions) (DeployResult, error) {
	if opts.Timeout <= 0 {
		return DeployResult{}, newError(CodeDeployFailed, ErrDeployFailed, "Deployment timeout must be positive.", "")
	}
	if !opts.valid(repoRoot) {
		return DeployResult{}, newError(CodeDeployFailed, ErrDeployFailed, "Invalid deployment target or revision.", "")
	}

	secrets := c.taskSecrets("", nil)
	res, err := c.runDeployTask(ctx, repoRoot, TaskDeploy, opts.Timeout, opts.env(), secrets)
	if err != nil {
		return DeployResult{}, err
	}
	// Generic providers may include additional metadata. Decode the exact
	// contract fields only, without accepting case-insensitive aliases.
	var fields map[string]json.RawMessage
	var result DeployResult
	if decodeStrictJSONObject(res.Stdout, &fields) != nil ||
		json.Unmarshal(fields["branch"], &result.Branch) != nil ||
		json.Unmarshal(fields["environment"], &result.Environment) != nil ||
		json.Unmarshal(fields["url"], &result.URL) != nil {
		return DeployResult{}, newError(CodeDeployUnverified, ErrDeployUnverified,
			"The deployment task did not return one JSON object.", "")
	}
	if result.Branch != opts.Branch || result.Environment != opts.Environment {
		return DeployResult{}, newError(CodeDeployUnverified, ErrDeployUnverified,
			"The deployment response did not match the expected branch and environment.", "")
	}
	u, err := ValidateHTTPURL(result.URL)
	if err != nil || u.User != nil || output.RedactWithSecrets(result.URL, secrets...) != result.URL {
		return DeployResult{}, newError(CodeDeployUnverified, ErrDeployUnverified,
			"The deployment task did not return a valid public website URL.", "")
	}
	return result, nil
}

// Redact both ambient credentials and grant material, including values
// deliberately withheld from this process. Require suffix-matched names and a
// minimum length for heuristic ambient variables so non-secret config flags
// (for example *_TOKEN_STORAGE=1) do not corrupt output or trigger false
// leak rejections.
func (c *Client) taskSecrets(token string, extra []string) []string {
	secrets := append([]string{token}, extra...)
	for _, entry := range c.env {
		name, value, _ := strings.Cut(entry, "=")
		if value == "" {
			continue
		}
		upper := strings.ToUpper(name)
		switch upper {
		case "PFLY_GRANT_ID", "R2WARE_PUBLISH_INTENT", "PFLY_API_TOKEN", "TAKEOFF_API_TOKEN", "DASH_API_TOKEN":
			secrets = append(secrets, value)
		default:
			if len(value) >= minAmbientSecretLen && ambientSecretName.MatchString(upper) {
				secrets = append(secrets, value)
			}
		}
	}
	return secrets
}

// Return bounded output even on interruption so the caller can recover
// identifiers. Never copy task stdout or opaque runner errors to diagnostics.
func (c *Client) runDeployTask(ctx context.Context, root, task string, timeout time.Duration, env, secrets []string) (execx.Result, error) {
	runCtx, cancel := withOptionalTimeout(ctx, timeout)
	defer cancel()
	if cause := runCtx.Err(); cause != nil {
		return execx.Result{}, interruptedDeploy(cause, "")
	}
	spec, err := c.workspaceSpec(root, "run", "--quiet", "--output", "interleave", task)
	if err != nil {
		return execx.Result{}, newError(CodeDeployFailed, ErrDeployFailed,
			"Could not start the deployment task.", output.RedactWithSecrets(err.Error(), secrets...))
	}
	spec.ExtraEnv = env
	spec.CaptureLimit = deployOutputLimit
	var notices *output.NoticeWriter
	if c.printer != nil {
		notices = output.NewNoticeWriter(c.printer, secrets...)
		spec.StderrWriter = notices
	}
	res, err := c.runner.Run(runCtx, spec)
	if len(res.Stdout) > deployOutputLimit {
		res.Stdout, res.StdoutTruncated = res.Stdout[:deployOutputLimit], true
	}
	if len(res.Stderr) > deployOutputLimit {
		res.Stderr, res.StderrTruncated = res.Stderr[:deployOutputLimit], true
	}
	if notices != nil {
		if !notices.WroteAny() && !res.StderrTruncated {
			// Some runners return diagnostics without streaming them.
			_, _ = notices.Write([]byte(res.Stderr))
		}
		notices.Flush()
	}

	// Never echo partial secrets or diagnostics already shown on stderr.
	detail := ""
	if notices == nil && !res.StderrTruncated {
		detail = output.RedactWithSecrets(res.Stderr, secrets...)
	}
	if cause := runCtx.Err(); cause != nil {
		return res, interruptedDeploy(cause, detail)
	}
	// A failed finalize may already have selected a release. Only a complete
	// success response can establish its outcome.
	if res.ExitCode > 0 && task != TaskDeployFinalize {
		return res, newError(CodeDeployFailed, ErrDeployFailed, "The deployment task failed.", detail)
	}
	if err != nil || res.ExitCode != 0 || (res.StdoutTruncated && task != TaskDeployBuild) {
		return res, newError(CodeDeployUnverified, ErrDeployUnverified,
			"The deployment response was incomplete. Check website status before retrying.", detail)
	}
	return res, nil
}

func interruptedDeploy(cause error, detail string) error {
	msg := "Deployment was interrupted. Check website status before retrying."
	if errors.Is(cause, context.DeadlineExceeded) {
		msg = "Deployment timed out. Check website status before retrying."
	}
	return newError(CodeDeployUnverified, errors.Join(ErrDeployUnverified, cause), msg, detail)
}
