package misex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/output"
)

const statusOutputLimit = 64 << 10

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

// UploadOutcome describes one original publication, independent of the
// working branch and the current deployment at either website address.
type UploadOutcome struct {
	UploadID    string  `json:"upload_id"`
	Branch      string  `json:"branch,omitempty"`
	OperationID *string `json:"operation_id"`
	State       string  `json:"state"`
	Result      string  `json:"result"`
}

// RemoteStatusResult is the JSON contract emitted on stdout by `mise run remote-status`.
type RemoteStatusResult struct {
	SharedPreview *RemoteEnvironmentStatus `json:"shared_preview"`
	LiveWebsite   *RemoteEnvironmentStatus `json:"live_website"`
	Outcome       *UploadOutcome           `json:"outcome,omitempty"`
	Warnings      []string                 `json:"-"`
}

type RemoteStatusOptions struct {
	Contract Contract
	Branch   string
	Origin   string
	Site     string
	Token    string `json:"-"`
	UploadID string
	Secrets  []string `json:"-"` // Used only for redaction.
}

// RunRemoteStatus runs one read-only task with just its branch and, for a
// verified managed checkout, one fresh grant and any requested upload selector.
func (c *Client) RunRemoteStatus(ctx context.Context, root string, timeout time.Duration, opts RemoteStatusOptions) (RemoteStatusResult, error) {
	ctx, cancel := withOptionalTimeout(ctx, timeout)
	defer cancel()
	spec, err := c.workspaceSpec(root, "run", "--quiet", "--output", "interleave", TaskRemoteStatus)
	if err != nil {
		return RemoteStatusResult{}, err
	}
	spec.CaptureLimit = statusOutputLimit
	if opts.Branch != "" {
		spec.ExtraEnv = append(spec.ExtraEnv, "PFLY_BRANCH="+opts.Branch)
	}
	if opts.Contract.Managed || opts.Token != "" || opts.UploadID != "" {
		contract, err := ReadContract(root)
		if err != nil || contract != opts.Contract || !contract.Managed ||
			!auth.ValidTaskToken(opts.Token) || !auth.ValidTaskOrigin(opts.Origin) ||
			contract.Repository != opts.Origin+"/git/"+opts.Site+".git" ||
			(opts.UploadID != "" && !ValidUploadID(opts.UploadID)) {
			return RemoteStatusResult{}, newError(CodeStatusFailed, ErrStatusFailed, "Could not verify the remote status task.", "")
		}
		spec.ExtraEnv = append(spec.ExtraEnv, "PFLY_API_TOKEN="+opts.Token, "PFLY_API_ORIGIN="+opts.Origin, "PFLY_SITE="+opts.Site)
		if opts.UploadID != "" {
			spec.ExtraEnv = append(spec.ExtraEnv, "PFLY_UPLOAD_ID="+opts.UploadID)
		}
	}

	if err := ctx.Err(); err != nil {
		return RemoteStatusResult{}, err
	}
	c.verbosef("running mise %s task in %s", TaskRemoteStatus, root)
	res, err := c.runner.Run(ctx, spec)
	if ctx.Err() != nil {
		return RemoteStatusResult{}, newError(CodeStatusFailed, errors.Join(ErrStatusFailed, ctx.Err()),
			"Could not inspect remote website status.", "The remote status check was interrupted or timed out.")
	}
	failed := func(reason string) (RemoteStatusResult, error) {
		return RemoteStatusResult{}, newError(CodeStatusFailed, ErrStatusFailed, "Could not inspect remote website status.", reason)
	}
	if res.StdoutTruncated || res.StderrTruncated || len(res.Stdout) > statusOutputLimit || len(res.Stderr) > statusOutputLimit {
		return failed("The remote status response exceeded the size limit.")
	}
	secrets := c.taskSecrets(opts.Token, opts.Secrets)
	stderr := output.RedactWithSecrets(res.Stderr, secrets...)
	// Never use stdout, parser errors or arbitrary runner errors in diagnostics.
	if err != nil || res.ExitCode != 0 {
		return failed(stderr)
	}
	result, err := parseRemoteStatus(res.Stdout, opts.Contract.Managed, opts.UploadID)
	if err != nil {
		return failed(strings.TrimSpace(err.Error() + "\n" + stderr))
	}
	// Check decoded values as well as literal strings. In particular, escaped
	// JSON sequences must not allow a credential into a URL or review.
	for _, s := range []*RemoteEnvironmentStatus{result.LiveWebsite, result.SharedPreview} {
		if s == nil {
			continue
		}
		for _, value := range []string{s.Branch, s.URL, s.State, s.DeployedAt} {
			if output.RedactWithSecrets(value, secrets...) != value || strings.IndexFunc(value, unicode.IsControl) >= 0 {
				return failed("The remote status response contains unsafe values.")
			}
		}
	}
	if out := result.Outcome; out != nil {
		if output.RedactWithSecrets(out.Branch, secrets...) != out.Branch ||
			(out.OperationID != nil && output.RedactWithSecrets(*out.OperationID, secrets...) != *out.OperationID) {
			return failed("The upload outcome contains unsafe values.")
		}
	}
	for line := range strings.SplitSeq(stderr, "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(strings.ToLower(line), "warning:") {
			result.Warnings = append(result.Warnings, line)
		} else if line != "" {
			c.verbosef("mise %s stderr: %s", TaskRemoteStatus, line)
		}
	}
	return result, nil
}

func parseRemoteStatus(raw string, managed bool, uploadID string) (RemoteStatusResult, error) {
	var fields map[string]json.RawMessage
	if !utf8.ValidString(raw) || decodeStrictJSONObject(raw, &fields) != nil {
		return RemoteStatusResult{}, errors.New("remote-status task did not return a valid JSON object on stdout")
	}
	if fields["shared_preview"] == nil && fields["live_website"] == nil {
		return RemoteStatusResult{}, errors.New("remote-status output must include shared_preview or live_website")
	}
	for key := range fields {
		switch key {
		case "shared_preview", "live_website", "local_preview":
		case "outcome":
			if uploadID == "" {
				return RemoteStatusResult{}, errors.New("remote-status returned an unrequested upload outcome")
			}
		default:
			return RemoteStatusResult{}, errors.New("remote-status returned an unexpected field")
		}
	}

	var result RemoteStatusResult
	for key, target := range map[string]**RemoteEnvironmentStatus{
		"shared_preview": &result.SharedPreview, "live_website": &result.LiveWebsite,
	} {
		if fields[key] == nil && !managed {
			continue
		}
		var env map[string]json.RawMessage
		if json.Unmarshal(fields[key], &env) != nil || json.Unmarshal(fields[key], target) != nil {
			return RemoteStatusResult{}, errors.New("remote-status task returned malformed status JSON")
		}
		for field := range env {
			switch field {
			case "branch", "url", "deployed", "state", "deployed_at":
			default:
				return RemoteStatusResult{}, fmt.Errorf("unexpected field in %s", key)
			}
		}
		s := *target
		if s == nil {
			continue
		}
		if managed {
			if key == "live_website" && s.Branch != gitx.DefaultLiveBranch ||
				key == "shared_preview" && gitx.ValidateBranchName(s.Branch) != nil {
				return RemoteStatusResult{}, fmt.Errorf("invalid %s.branch", key)
			}
			if !ValidManagedURL(s.URL) {
				return RemoteStatusResult{}, fmt.Errorf("invalid %s.url", key)
			}
		} else if s.URL != "" {
			if u, err := ValidateHTTPURL(s.URL); err != nil || u.User != nil {
				return RemoteStatusResult{}, fmt.Errorf("invalid %s.url", key)
			}
		}
	}
	if uploadID != "" {
		// Unavailable or mismatched evidence never obscures valid current state.
		result.Outcome = parseUploadOutcome(fields["outcome"], uploadID)
	}
	return result, nil
}

func parseUploadOutcome(raw json.RawMessage, uploadID string) *UploadOutcome {
	var fields map[string]json.RawMessage
	var o UploadOutcome
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 5 || json.Unmarshal(raw, &o) != nil {
		return nil
	}
	for _, key := range []string{"upload_id", "branch", "operation_id", "state", "result"} {
		if fields[key] == nil {
			return nil
		}
	}
	if !ValidUploadID(uploadID) || o.UploadID != uploadID || (o.Branch != gitx.DefaultLiveBranch && gitx.ValidateBranchName(o.Branch) != nil) ||
		(o.OperationID != nil && (!auth.ValidTaskID(*o.OperationID) || *o.OperationID == uploadID)) ||
		(o.OperationID == nil && o.State != "unknown") {
		return nil
	}
	switch o.State {
	case "committed":
		if o.Result == "succeeded" {
			return &o
		}
	case "conflicted", "rejected":
		if o.Result == "failed" {
			return &o
		}
	case "prepared", "admitted", "activating":
		if o.Result == "unknown" || o.Result == "pending" || o.Result == "failed" {
			return &o
		}
	case "unknown":
		if o.Result == "unknown" {
			return &o
		}
	}
	return nil
}
