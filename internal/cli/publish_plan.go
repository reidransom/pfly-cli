package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/reidransom/pfly-cli/internal/bootstrap"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/hosting"
	"github.com/reidransom/pfly-cli/internal/misex"
	"github.com/reidransom/pfly-cli/internal/output"
)

type publishPlan struct {
	SourceBranch string `json:"source_branch,omitempty"`
	Revision     string `json:"revision"`
	Subject      string `json:"subject"`
	Summary      string `json:"summary"`
	Remote       string `json:"remote"`
	Repository   string `json:"repository,omitempty"`
	Site         string `json:"site,omitempty"`
	TargetURL    string `json:"target_url"`
	Generation   *int64 `json:"generation,omitempty"`

	contract    misex.Contract
	destination string
	source      gitx.Snapshot
	live        hosting.Selection
}

func approvalStale() error {
	return NewError("approval_stale", "The revision or publication target changed. Review the publication again.")
}

// Both prompt and --confirm consume one review under the writer lock. Neither
// permits a second save; an edit after the review requires a new review.
func (a *App) reviewPublish(ctx context.Context, w *lockedWorkspace, r *deploymentReport, confirm bool, message string) (*publishPlan, error) {
	if confirm {
		pending, err := w.takePendingPublish(ctx)
		if err != nil {
			return nil, err
		}
		if err := w.checkReview(ctx, pending); err != nil {
			return nil, err
		}
		return w.revalidatePublish(ctx, r, pending.Fingerprint)
	}
	if err := w.clearPendingPublish(ctx); err != nil {
		return nil, err
	}
	p, err := w.planPublish(ctx, r, message)
	if err != nil {
		return nil, err
	}
	if r.CommitCreated && !a.Printer.IsJSON() {
		a.Printer.Notice("Saved these changes locally. Cancelling will keep this revision.")
	}
	if err := a.confirmPublish(ctx, p); err != nil {
		var failure *CLIError
		if errors.As(err, &failure) && failure.Code == "authorization_required" {
			if saveErr := w.savePendingPublish(ctx, p); saveErr != nil {
				return nil, saveErr
			}
			r.Plan = p
		}
		return nil, err
	}
	return w.revalidatePublish(ctx, r, p.fingerprint())
}

func (w *lockedWorkspace) revalidatePublish(ctx context.Context, r *deploymentReport, fingerprint string) (*publishPlan, error) {
	p, err := w.planPublish(ctx, r, "")
	if err != nil {
		return nil, err
	}
	if p.fingerprint() != fingerprint {
		return nil, approvalStale()
	}
	return p, nil
}

func (w *lockedWorkspace) planPublish(ctx context.Context, r *deploymentReport, message string) (*publishPlan, error) {
	s, err := w.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	r.Branch, r.WorkspaceBranch, r.Revision = s.Branch, s.Branch, s.Revision
	if err = s.RequireCheckout(message == ""); err != nil {
		return nil, err
	}
	dest, _, err := w.bind(ctx, s)
	if err != nil {
		return nil, err
	}
	if w.mise == nil {
		return nil, NewError("mise_missing", "Run pfly open to prepare your website workspace.")
	}
	if s.Dirty {
		s, r.CommitCreated, err = w.git.SaveWorkingVersion(ctx, w.root, s, message)
		r.WorkspaceBranch, r.Revision = s.Branch, s.Revision
		if err != nil {
			r.recordSaveFailure(err, "publishing")
			return nil, err
		}
		if _, _, err := w.bind(ctx, s); err != nil {
			return nil, err
		}
	}
	subject, err := w.git.CommitSubject(ctx, w.root, s.Revision)
	if err != nil {
		return nil, err
	}
	summary, err := w.git.CommitSummary(ctx, w.root, s.Revision)
	if err != nil {
		return nil, err
	}
	token, _ := execx.EnvValue(w.env, "DASH_API_TOKEN")
	p := &publishPlan{SourceBranch: s.Branch, Revision: s.Revision, Remote: s.Remote,
		Subject: output.RedactWithSecrets(subject, token), Summary: output.RedactWithSecrets(summary, token),
		source: s, destination: dest, contract: w.contract}
	if w.contract.Managed {
		lookup, stop := context.WithTimeout(ctx, misex.DefaultTaskTimeout)
		defer stop()
		client, err := w.hostingClient(lookup, s)
		if err != nil {
			return nil, err
		}
		p.live, err = client.Selection(lookup, gitx.DefaultLiveBranch)
		if err == nil && p.live.State == "ready" {
			p.TargetURL, p.Site, p.Generation = p.live.URL, p.live.Site, &p.live.Generation
			p.Repository = w.contract.Repository
		}
	} else {
		if err := w.prepareDeploy(ctx); err != nil {
			return nil, err
		}
		status, err := w.mise.RunRemoteStatus(ctx, w.root, misex.DefaultTaskTimeout, misex.RemoteStatusOptions{Contract: w.contract, Branch: s.Branch})
		if err == nil {
			p.TargetURL = liveTarget(status)
		}
	}
	if p.TargetURL == "" || output.RedactWithSecrets(p.TargetURL, token) != p.TargetURL {
		return nil, NewError("live_target_unavailable", "Could not verify the Live Website address. Check pfly status before publishing.")
	}
	if err := w.git.VerifyLocal(ctx, w.root, s); err != nil {
		return nil, err
	}
	if _, _, err := w.bind(ctx, s); err != nil {
		return nil, err
	}
	return p, ctx.Err()
}

// Generic providers return a live URL rather than a Dash release snapshot.
func liveTarget(status misex.RemoteStatusResult) string {
	live := status.LiveWebsite
	if len(status.Warnings) != 0 || live.Degraded() || live.Branch != gitx.DefaultLiveBranch || strings.EqualFold(live.State, "disabled") {
		return ""
	}
	target := canonicalLiveURL(live.URL)
	if preview := status.SharedPreview; preview != nil && (preview.Branch == live.Branch || canonicalLiveURL(preview.URL) == target) {
		return ""
	}
	return target
}

// Preserve path semantics, including escaped separators. Credentials, queries
// and fragments have no place in a public deployment destination.
func canonicalLiveURL(raw string) string {
	u, err := misex.ValidateHTTPURL(raw)
	if err != nil || u.User != nil || strings.ContainsAny(raw, "?#") {
		return ""
	}
	origin, err := bootstrap.NormalizeOrigin(raw)
	if err != nil {
		return ""
	}
	if u.Path == "/" {
		return origin
	}
	return origin + u.EscapedPath()
}
