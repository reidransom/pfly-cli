package misex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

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
