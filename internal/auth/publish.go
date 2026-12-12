package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

// PublishRequest is the complete, locally confirmed plan understood by the helper.
type PublishRequest struct {
	RepositoryPath string `json:"repository_path"`
	TargetBranch   string `json:"target_branch"`
	OldOID         string `json:"old_oid"`
	NewOID         string `json:"new_oid"`
	TargetURL      string `json:"target_url"`
}

var (
	ErrApprovalUnavailable = errors.New("could not verify publication approval")
	ErrApprovalDenied      = errors.New("publication approval denied")
	ErrApprovalExpired     = errors.New("publication approval expired")
	publishID              = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)
)

// ApprovePublish asks the existing helper about this plan only. An empty ID
// on success means the session already has publish scope. Never update auth.json.
func (m *Manager) ApprovePublish(ctx context.Context, origin string, plan PublishRequest) (string, error) {
	env := m.effectiveEnv()
	helper, err := m.lookPath(credentialHelperBinary, env)
	if err != nil || helper == "" {
		return "", ErrApprovalUnavailable
	}
	if ShouldDisableBrowser(m.goos, env, false, false) {
		env = execx.MergeEnv(env, envNoBrowser+"=1")
	}
	input, err := json.Marshal(plan)
	if err != nil {
		return "", ErrApprovalUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 11*time.Minute)
	defer cancel()
	notice := &publishNotice{printer: m.printer, prefix: origin + "/auth/git/publish/"}
	res, err := m.runner.Run(ctx, execx.Spec{
		Name: helper, Args: []string{"approve-publish", "--json", origin}, Env: env,
		Stdin: bytes.NewReader(input), StderrWriter: notice, CaptureLimit: 4096,
		CancelGrace: 3 * time.Second, // The helper has two seconds to cancel a pending review.
	})
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil || res.ExitCode != 0 {
		switch {
		case strings.HasSuffix(res.Stderr, "r2ware: live publication denied\n"):
			return "", ErrApprovalDenied
		case strings.HasSuffix(res.Stderr, "r2ware: live publication approval expired\n"):
			return "", ErrApprovalExpired
		}
		return "", ErrApprovalUnavailable
	}
	if res.StdoutTruncated {
		return "", ErrApprovalUnavailable
	}
	id, err := parsePublishDecision(res.Stdout)
	if notice.reviewID != "" && notice.reviewID != id {
		return "", ErrApprovalUnavailable
	}
	return id, err
}

// Require exactly one flat object with unique case-sensitive keys. A normal
// struct unmarshal would accept duplicate keys and case aliases.
func parsePublishDecision(raw string) (string, error) {
	d := json.NewDecoder(strings.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return "", ErrApprovalUnavailable
	}
	fields := map[string]string{}
	for d.More() {
		key, err := d.Token()
		if err != nil || (key != "mode" && key != "intent_id") {
			return "", ErrApprovalUnavailable
		}
		k := key.(string)
		var value string
		if _, seen := fields[k]; seen || d.Decode(&value) != nil || value == "" {
			return "", ErrApprovalUnavailable
		}
		fields[k] = value
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return "", ErrApprovalUnavailable
	}
	if fields["mode"] == "publish" && len(fields) == 1 {
		return "", nil
	}
	if id := fields["intent_id"]; fields["mode"] == "once" && publishID.MatchString(id) {
		return id, nil
	}
	return "", ErrApprovalUnavailable
}

// Only stream the exact same-origin review URL. Never echo helper diagnostics,
// including on failure. Keep buffering bounded even for an incompatible binary.
type publishNotice struct {
	printer  *output.Printer
	prefix   string
	line     []byte
	reviewID string
}

func (w *publishNotice) Write(p []byte) (int, error) {
	n := len(p)
	for _, b := range p {
		if b == '\n' {
			id, ok := strings.CutPrefix(string(w.line), w.prefix)
			if ok && publishID.MatchString(id) && w.printer != nil && w.reviewID == "" {
				w.reviewID = id
				w.printer.Notice("Review this live publication in your browser\n" + w.prefix + id)
			}
			w.line = w.line[:0]
		} else if len(w.line) <= len(w.prefix)+36 {
			w.line = append(w.line, b)
		}
	}
	return n, nil
}
