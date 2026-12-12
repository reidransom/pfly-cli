package cli

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/bootstrap"
	"github.com/reidransom/pfly-cli/internal/gitx"
)

var dashRepository = regexp.MustCompile(`^/git/[a-z0-9][a-z0-9-]{0,63}\.git$`)

// Use the effective HTTPS URL. The plan's comparison identity has already
// removed credentials, cleaned paths and stripped the required .git suffix.
func dashPublishTarget(dest string) (gitx.RepoTarget, error) {
	origin, err := bootstrap.NormalizeOrigin(dest)
	if err != nil || !strings.HasPrefix(origin, "https://") || !needsR2wareAuth(gitx.RepoTarget{Kind: gitx.TargetKindHTTPS, Origin: origin}) {
		return gitx.RepoTarget{}, nil
	}
	u, err := url.Parse(dest)
	if err != nil || u.User != nil || strings.ContainsAny(dest, "?#") || !dashRepository.MatchString(u.EscapedPath()) {
		return gitx.RepoTarget{}, NewError(gitx.CodePushDestination, "Ask the developer to configure the website's HTTPS repository URL as /git/<site>.git without credentials.")
	}
	return gitx.ParseRepoTarget(dest, "")
}

func (a *App) approvePublish(ctx context.Context, w *lockedWorkspace, p *publishPlan) (string, error) {
	if p.dash.Origin == "" {
		return "", nil
	}
	manager := auth.New(auth.Options{Runner: a.Runner, Printer: a.Printer, GOOS: a.GOOS, Env: w.env})
	id, err := manager.ApprovePublish(ctx, p.dash.Origin, auth.PublishRequest{
		RepositoryPath: "/git/" + p.dash.Slug + ".git", TargetBranch: p.TargetBranch,
		OldOID: p.BaseRevision, NewOID: p.Revision, TargetURL: p.TargetURL,
	})
	switch {
	case err == nil:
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
