package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/bootstrap"
	"github.com/reidransom/pfly-cli/internal/gitx"
)

// Use the effective HTTPS URL. The plan's comparison identity has already
// removed credentials, cleaned paths and stripped the required .git suffix.
func dashPublishTarget(dest string) (gitx.RepoTarget, error) {
	origin, err := bootstrap.NormalizeOrigin(dest)
	if err != nil || !needsR2wareAuth(gitx.RepoTarget{Kind: gitx.TargetKindHTTPS, Origin: origin}) {
		return gitx.RepoTarget{}, nil
	}
	path, exact := strings.CutPrefix(dest, origin)
	if !exact || !auth.ValidRepositoryPath(path) {
		return gitx.RepoTarget{}, NewError(gitx.CodePushDestination, "Ask the developer to configure the website's HTTPS repository URL as /git/<site>.git without credentials.")
	}
	return gitx.ParseRepoTarget(dest, "")
}

func managedDestinationMismatch() error {
	return NewError(gitx.CodePushDestination, "Use the HTTPS checkout that matches PFLY_REPOSITORY in the website's root mise.toml.")
}

// managedTarget requires the literal root assertion to match both effective
// URLs. An unsupported transport is never a generic fallback for a managed site.
func managedTarget(dest, repository string) (gitx.RepoTarget, error) {
	target, err := dashPublishTarget(dest)
	if err != nil || target.Origin == "" || dest != repository {
		return gitx.RepoTarget{}, managedDestinationMismatch()
	}
	return target, nil
}

func (a *App) approvePublish(ctx context.Context, w *lockedWorkspace, p *publishPlan) (string, error) {
	if p.dash.Origin == "" {
		return "", nil
	}
	_, target, err := w.bind(ctx, p.source)
	if err != nil {
		return "", err
	}
	if w.contract != p.contract || target.Raw != p.dash.Raw {
		return "", approvalStale()
	}
	manager := auth.New(auth.Options{Runner: a.Runner, Printer: a.Printer, GOOS: a.GOOS, Env: w.env})
	id, err := manager.ApprovePublish(ctx, target.Origin, auth.PublishRequest{
		RepositoryPath: "/git/" + target.Slug + ".git", TargetBranch: p.TargetBranch,
		OldOID: p.BaseRevision, NewOID: p.Revision, TargetURL: p.TargetURL,
	})
	switch {
	case err == nil:
		if _, _, err := w.bind(ctx, p.source); err != nil {
			return "", err
		}
		return id, nil
	case errors.Is(err, context.Canceled):
		return "", NewError("publish_cancelled", "Publication cancelled.")
	case errors.Is(err, auth.ErrApprovalDenied):
		return "", NewError("approval_denied", "Publication was denied. Review your permissions before trying again.")
	case errors.Is(err, auth.ErrApprovalExpired), errors.Is(err, context.DeadlineExceeded):
		return "", NewError("approval_expired", "Publication approval expired. Review the plan again.")
	default:
		return "", NewError("approval_unavailable", "Could not verify publication approval. Update git-credential-r2ware or sign in again with pfly login, then review the plan again.")
	}
}
