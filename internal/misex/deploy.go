package misex

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

// DefaultDeployTimeout is the default for the share and publish flags.
const DefaultDeployTimeout = 10 * time.Minute

type DeployOptions struct {
	Revision      string
	Branch        string
	Environment   string
	TargetURL     string
	PublishIntent string
	Timeout       time.Duration
}

type DeployResult struct {
	URL         string `json:"url"`
	Branch      string `json:"branch"`
	Environment string `json:"environment"`
}

// RunDeploy runs the prepared root task after the caller verifies the local
// and remote tips. Only a successful exit with a matching result returns a URL.
func (c *Client) RunDeploy(ctx context.Context, repoRoot string, opts DeployOptions) (DeployResult, error) {
	if opts.Timeout <= 0 {
		return DeployResult{}, newError(CodeDeployFailed, ErrDeployFailed, "Deployment timeout must be positive.", "")
	}
	if strings.TrimSpace(repoRoot) == "" || strings.TrimSpace(opts.Revision) == "" || strings.TrimSpace(opts.Branch) == "" ||
		(opts.Environment != "preview" && opts.Environment != "live") || (opts.Branch == "main") != (opts.Environment == "live") {
		return DeployResult{}, newError(CodeDeployFailed, ErrDeployFailed, "Invalid deployment target or revision.", "")
	}

	runCtx, cancel := withOptionalTimeout(ctx, opts.Timeout)
	defer cancel()
	spec, err := c.workspaceSpec(repoRoot, "run", "--quiet", "--output", "interleave", TaskDeploy)
	if err != nil {
		return DeployResult{}, wrapError(CodeDeployFailed, ErrDeployFailed, err, "Could not start the deployment task.", err.Error())
	}
	spec.ExtraEnv = []string{"PFLY_REVISION=" + opts.Revision, "PFLY_BRANCH=" + opts.Branch, "PFLY_ENVIRONMENT=" + opts.Environment}
	spec.CaptureLimit = 64 << 10
	if opts.Environment == "live" {
		spec.ExtraEnv = append(spec.ExtraEnv, "PFLY_TARGET_URL="+opts.TargetURL)
		if opts.PublishIntent != "" {
			spec.ExtraEnv = append(spec.ExtraEnv, "R2WARE_PUBLISH_INTENT="+opts.PublishIntent)
		}
	}
	token, _ := execx.EnvValue(c.env, "DASH_API_TOKEN")
	var notices *output.NoticeWriter
	if c.printer != nil {
		notices = output.NewNoticeWriter(c.printer, token, opts.PublishIntent)
		spec.StderrWriter = notices
	}
	res, err := c.runner.Run(runCtx, spec)
	if notices != nil {
		if !notices.WroteAny() && !res.StderrTruncated {
			// Some runners return diagnostics without streaming them.
			_, _ = notices.Write([]byte(res.Stderr))
		}
		notices.Flush()
	}

	// Never echo task stdout (including invalid responses), partial secrets,
	// or diagnostics already shown on stderr.
	detail := ""
	if notices == nil && !res.StderrTruncated {
		detail = output.RedactWithSecrets(res.Stderr, token, opts.PublishIntent)
	}
	if cause := runCtx.Err(); cause != nil {
		msg := "Deployment was interrupted. Check website status before retrying."
		if errors.Is(cause, context.DeadlineExceeded) {
			msg = fmt.Sprintf("Deployment timed out after %s. Check website status before retrying.", opts.Timeout)
		}
		return DeployResult{}, newError(CodeDeployUnverified, errors.Join(ErrDeployUnverified, cause), msg, detail)
	}
	if res.ExitCode > 0 {
		return DeployResult{}, newError(CodeDeployFailed, ErrDeployFailed, "The deployment task failed.", detail)
	}
	if err != nil || res.ExitCode < 0 || res.StdoutTruncated {
		return DeployResult{}, newError(CodeDeployUnverified, ErrDeployUnverified,
			"The deployment response was incomplete. Check website status before retrying.", detail)
	}

	var result DeployResult
	if err := decodeStrictJSONObject(res.Stdout, &result); err != nil {
		return DeployResult{}, newError(CodeDeployUnverified, ErrDeployUnverified,
			"The deployment task did not return one JSON object.", detail)
	}
	if result.Branch != opts.Branch || result.Environment != opts.Environment {
		return DeployResult{}, newError(CodeDeployUnverified, ErrDeployUnverified,
			"The deployment response did not match the expected branch and environment.", detail)
	}
	u, err := ValidateHTTPURL(result.URL)
	if err != nil || u.User != nil || output.RedactWithSecrets(result.URL, token, opts.PublishIntent) != result.URL {
		return DeployResult{}, newError(CodeDeployUnverified, ErrDeployUnverified,
			"The deployment task did not return a valid public website URL.", detail)
	}
	return result, nil
}
