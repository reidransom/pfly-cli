package cli

import (
	"context"
	"strings"

	"github.com/reidransom/pfly-cli/internal/bootstrap"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
	"github.com/reidransom/pfly-cli/internal/output"
)

type publishPlan struct {
	SourceBranch string `json:"source_branch"`
	Revision     string `json:"revision"`
	Subject      string `json:"subject"`
	BaseRevision string `json:"base_revision"`
	TargetBranch string `json:"target_branch"`
	TargetURL    string `json:"target_url"`

	contract    misex.Contract
	destination string
	dash        gitx.RepoTarget
	source      gitx.Snapshot // Original checkout and local main for safe application and recovery.
}

func approvalStale() error {
	return NewError("approval_stale", "The revision or publication target changed. Review the publication again.")
}

// reviewPublish and revalidatePublish run under the same writer lock as application.
// Confirmation identifies the desired action. Hosting permission is checked separately.
func (a *App) reviewPublish(ctx context.Context, w *lockedWorkspace, r *deploymentReport, confirm bool, message string) (*publishPlan, error) {
	var pending *pendingPublish
	if confirm {
		var err error
		pending, err = w.takePendingPublish(ctx)
		if err == nil {
			err = w.checkReview(ctx, pending)
		}
		if err != nil {
			return nil, err
		}
	}
	var preparedDestination string
	if !confirm {
		var err error
		preparedDestination, err = w.savePendingChanges(ctx, r, message)
		if err != nil {
			return nil, err
		}
	}
	p, err := w.planPublishWithPrepared(ctx, r, nil, preparedDestination)
	if err != nil {
		return nil, err
	}
	if pending != nil {
		if pending.Fingerprint != p.fingerprint() {
			return nil, approvalStale()
		}
		return p, nil
	}
	if err := a.confirmPublish(ctx, p); err != nil {
		if failure, ok := err.(*CLIError); ok && failure.Code == "authorization_required" {
			if saveErr := w.savePendingPublish(ctx, p); saveErr != nil {
				return nil, saveErr
			}
			r.Plan = p
		}
		return nil, err
	}
	if err := w.clearPendingPublish(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

// savePendingChanges commits dirty edits on the working branch prior to review
// so users can publish directly after Local Preview without running pfly share.
// Return the destination prepared for saving, or empty if no setup was needed.
func (w *lockedWorkspace) savePendingChanges(ctx context.Context, r *deploymentReport, message string) (string, error) {
	start, err := w.git.Snapshot(ctx, w.root)
	r.Branch, r.WorkspaceBranch, r.Revision = gitx.DefaultLiveBranch, start.Branch, start.Revision
	if err != nil {
		return "", err
	}
	if !start.Dirty {
		return "", nil
	}
	if strings.TrimSpace(message) == "" {
		return "", NewError("invalid_message", "Provide a nonempty revision message or omit --message.")
	}
	if err := start.RequireWorkingBranch(false); err != nil {
		return "", err
	}
	if err := w.git.CheckMainAvailable(ctx, w.root); err != nil {
		return "", err
	}
	dest, _, err := w.bind(ctx, start)
	if err != nil {
		return "", err
	}
	if err := w.prepareDeploy(ctx); err != nil {
		return "", err
	}
	if _, _, err := w.bind(ctx, start); err != nil {
		return "", err
	}
	saved, created, err := w.git.SaveWorkingVersion(ctx, w.root, start, message)
	r.WorkspaceBranch, r.CommitCreated = saved.Branch, created
	if created {
		r.Revision = saved.Revision
	}
	if err != nil {
		r.recordSaveFailure(err, "publishing")
		return "", err
	}
	return dest, nil
}

// Recompute the plan immediately before switching, including after any browser approval.
func (w *lockedWorkspace) revalidatePublish(ctx context.Context, approved *publishPlan) error {
	_, err := w.planPublish(ctx, &deploymentReport{}, approved)
	return err
}

func (w *lockedWorkspace) planPublish(ctx context.Context, r *deploymentReport, approved *publishPlan) (*publishPlan, error) {
	return w.planPublishWithPrepared(ctx, r, approved, "")
}

func (w *lockedWorkspace) planPublishWithPrepared(ctx context.Context, r *deploymentReport, approved *publishPlan, preparedDestination string) (*publishPlan, error) {
	s, err := w.git.Snapshot(ctx, w.root)
	r.Branch, r.WorkspaceBranch, r.Revision = gitx.DefaultLiveBranch, s.Branch, s.Revision
	if err != nil {
		return nil, err
	}
	if approved != nil && !approved.sameCheckout(s) {
		return nil, approvalStale()
	}
	if err := s.RequireWorkingBranch(true); err != nil {
		return nil, err
	}
	if err := w.git.CheckMainAvailable(ctx, w.root); err != nil {
		return nil, err
	}
	dest, dash, err := w.bind(ctx, s)
	if err != nil {
		return nil, err
	}
	if (preparedDestination != "" && preparedDestination != dest) || (approved != nil && dest != approved.destination) {
		return nil, approvalStale()
	}
	heads, err := w.git.Fetch(ctx, w.root, gitx.DefaultLiveBranch)
	if err != nil {
		return nil, err
	}
	if approved != nil && approved.BaseRevision != heads.Main {
		return nil, approvalStale()
	}
	if s.LocalMain != "" && s.LocalMain != heads.Main {
		behind, err := w.git.IsAncestor(ctx, w.root, s.LocalMain, heads.Main)
		if err != nil {
			return nil, err
		}
		if !behind {
			return nil, NewError("local_main_diverged", "The local live version has unpublished changes. Ask the developer to review them before publishing.")
		}
	}
	contained, err := w.git.IsAncestor(ctx, w.root, heads.Main, s.Revision)
	if err != nil {
		return nil, err
	}
	if !contained {
		r.Recovery = "Run pfly sync and review your working version before publishing."
		return nil, NewError(gitx.CodeSyncRequired, "Your working version is missing changes from the Live Website.")
	}
	subject, err := w.git.CommitSubject(ctx, w.root, s.Revision)
	if err != nil {
		return nil, err
	}
	if approved == nil && preparedDestination == "" {
		if _, err := w.git.VerifyDestination(ctx, w.root, s); err != nil {
			return nil, err
		}
		if err := w.prepareDeploy(ctx); err != nil {
			return nil, err
		}
	}
	if _, err := w.git.VerifyDestination(ctx, w.root, s); err != nil {
		return nil, err
	}
	if err := w.verifyContract(); err != nil {
		return nil, err
	}
	status, err := remoteStatus(ctx, w.git, w.mise, w.manager, w.root, s, w.contract, "", misex.DefaultTaskTimeout)
	target := liveTarget(status)
	token, _ := execx.EnvValue(w.env, "DASH_API_TOKEN")
	if err != nil || target == "" || w.contract.Managed && !misex.ValidManagedURL(target) || output.RedactWithSecrets(target, token) != target {
		// Do not repeat raw status output, which could include credentials.
		return nil, WrapError("live_target_unavailable", "Could not verify the Live Website address. Check pfly status before publishing.", err)
	}

	p := &publishPlan{
		SourceBranch: s.Branch, Revision: s.Revision, Subject: output.RedactWithSecrets(subject, token),
		BaseRevision: heads.Main, TargetBranch: gitx.DefaultLiveBranch, TargetURL: target, source: s, dash: dash, destination: dest, contract: w.contract,
	}
	if approved != nil && approved.TargetURL != target {
		return nil, approvalStale()
	}

	// A status task or another client may have changed the checkout or live tip.
	if _, err := w.git.VerifyDestination(ctx, w.root, s); err != nil {
		return nil, err
	}
	base, exists, err := w.git.RemoteHead(ctx, w.root, p.TargetBranch)
	if err != nil {
		return nil, err
	}
	current, err := w.git.Snapshot(ctx, w.root)
	if err != nil {
		return nil, err
	}
	r.WorkspaceBranch = current.Branch
	if !exists || base != p.BaseRevision || !p.sameCheckout(current) {
		return nil, approvalStale()
	}
	if err := current.RequireWorkingBranch(true); err != nil {
		return nil, err
	}
	finalDest, _, err := w.bind(ctx, current)
	if err != nil {
		return nil, err
	}
	if finalDest != dest {
		return nil, approvalStale()
	}
	p.source = current
	return p, ctx.Err()
}

func (p *publishPlan) sameCheckout(s gitx.Snapshot) bool {
	return s.Origin == p.source.Origin && s.LocalMain == p.source.LocalMain &&
		s.Branch == p.SourceBranch && s.Revision == p.Revision
}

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
