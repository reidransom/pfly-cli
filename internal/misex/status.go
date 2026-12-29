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

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/hosting"
	"github.com/reidransom/pfly-cli/internal/output"
)

const statusOutputLimit = 64 << 10

// RemoteEnvironmentStatus describes a provider's current website selection.
type RemoteEnvironmentStatus struct {
	Branch     string          `json:"branch,omitempty"`
	URL        string          `json:"url,omitempty"`
	Deployed   *bool           `json:"deployed"`
	State      string          `json:"state,omitempty"`
	DeployedAt string          `json:"deployed_at,omitempty"`
	Name       string          `json:"name,omitempty"`
	Generation *int64          `json:"generation,omitempty"`
	ReleaseID  *int64          `json:"release_id,omitempty"`
	UploadID   string          `json:"upload_id,omitempty"`
	Source     *hosting.Source `json:"source,omitempty"`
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

// RemoteStatusResult contains generic provider status or a managed upload inspection.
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

// RunRemoteStatus inspects managed uploads directly. Only a generic provider
// may run a remote-status task, and never with a pFly credential.
func (c *Client) RunRemoteStatus(ctx context.Context, root string, timeout time.Duration, opts RemoteStatusOptions) (RemoteStatusResult, error) {
	ctx, cancel := withOptionalTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return RemoteStatusResult{}, err
	}
	var spec execx.Spec
	var err error
	if opts.Contract.Managed || opts.Token != "" || opts.UploadID != "" {
		contract, readErr := ReadContract(root)
		if readErr != nil || contract != opts.Contract || !contract.Managed || !ValidUploadID(opts.UploadID) {
			return RemoteStatusResult{}, newError(CodeStatusFailed, ErrStatusFailed, "Could not verify the upload request.", "")
		}
		spec, err = c.takeoff(root, contract, "site-status", opts.Origin, opts.Site, opts.Token, "", opts.UploadID)
		if err != nil {
			return RemoteStatusResult{}, newError(CodeStatusFailed, ErrStatusFailed, "Could not inspect this upload.", err.Error())
		}
	} else {
		spec, err = c.workspaceSpec(root, "run", "--quiet", "--output", "interleave", TaskRemoteStatus)
		if err != nil {
			return RemoteStatusResult{}, err
		}
		if opts.Branch != "" {
			spec.ExtraEnv = []string{"PFLY_BRANCH=" + opts.Branch}
		}
		c.verbosef("running mise %s task in %s", TaskRemoteStatus, root)
	}
	spec.CaptureLimit = statusOutputLimit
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
	if opts.Contract.Managed {
		// Takeoff can choose an arbitrary fallback preview. Its projections
		// are not evidence of the currently selected website or preview.
		var fields map[string]json.RawMessage
		if err != nil || res.ExitCode != 0 || !utf8.ValidString(res.Stdout) || decodeStrictJSONObject(res.Stdout, &fields) != nil {
			return failed("Could not verify the Takeoff response.")
		}
		outcome := parseUploadOutcome(fields["outcome"], opts.UploadID)
		if outcome == nil {
			return failed("The original upload outcome is unknown.")
		}
		return RemoteStatusResult{Outcome: outcome}, nil
	}
	secrets := c.taskSecrets(opts.Token, opts.Secrets)
	stderr := output.RedactWithSecrets(res.Stderr, secrets...)
	// Never use stdout, parser errors or arbitrary runner errors in diagnostics.
	if err != nil || res.ExitCode != 0 {
		return failed(stderr)
	}
	result, err := parseRemoteStatus(res.Stdout)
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

func parseRemoteStatus(raw string) (RemoteStatusResult, error) {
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
		default:
			return RemoteStatusResult{}, errors.New("remote-status returned an unexpected field")
		}
	}

	var result RemoteStatusResult
	for key, target := range map[string]**RemoteEnvironmentStatus{
		"shared_preview": &result.SharedPreview, "live_website": &result.LiveWebsite,
	} {
		if fields[key] == nil {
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
		if s.URL != "" {
			if u, err := ValidateHTTPURL(s.URL); err != nil || u.User != nil {
				return RemoteStatusResult{}, fmt.Errorf("invalid %s.url", key)
			}
		}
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
	if !ValidUploadID(uploadID) || o.UploadID != uploadID || !hosting.ValidBranch(o.Branch) ||
		(o.OperationID != nil && (!ValidUploadID(*o.OperationID) || *o.OperationID == uploadID)) ||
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
