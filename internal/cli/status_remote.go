package cli

import (
	"context"
	"errors"
	"time"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/hosting"
	"github.com/reidransom/pfly-cli/internal/misex"
)

// Never let a changed checkout redirect a credential. The helper may take
// time to refresh the session, so verify both effective URLs again afterwards.
func (w *lockedWorkspace) hostingClient(ctx context.Context, s gitx.Snapshot) (*hosting.Client, error) {
	_, target, err := w.bind(ctx, s)
	if err != nil {
		return nil, err
	}
	token, err := w.manager.HostingToken(ctx, target.Origin)
	if err != nil {
		return nil, NewError("hosting_unavailable", "Could not get hosting access. Check your connection and sign in with pfly login.")
	}
	if _, _, err := w.bind(ctx, s); err != nil {
		return nil, err
	}
	return &hosting.Client{Origin: target.Origin, Site: target.Slug, Token: token, Transport: w.transport}, nil
}

func selectedStatus(s hosting.Selection) *misex.RemoteEnvironmentStatus {
	deployed := s.ReleaseID != nil
	return &misex.RemoteEnvironmentStatus{
		Branch: s.Branch, URL: s.URL, Name: s.Name, State: s.State, Deployed: &deployed,
		Generation: &s.Generation, ReleaseID: s.ReleaseID, UploadID: s.UploadID, Source: s.Source,
	}
}

func (a *App) remoteStatus(ctx context.Context, g *gitx.Client, m *misex.Client, manager *auth.Manager, root string, snapshot gitx.Snapshot, contract misex.Contract, name, uploadID string, timeout time.Duration) (misex.RemoteStatusResult, error) {
	var result misex.RemoteStatusResult
	if current, err := misex.ReadContract(root); err != nil || current != contract {
		return result, NewError(gitx.CodeWorkspaceChanged, "The website configuration changed during the status check.")
	}
	if !contract.Managed {
		return m.RunRemoteStatus(ctx, root, timeout, misex.RemoteStatusOptions{Branch: snapshot.Branch, Contract: contract})
	}
	w := lockedWorkspace{root: root, git: g, manager: manager, contract: contract, transport: a.hostingTransport}
	lookup, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, err := w.hostingClient(lookup, snapshot)
	if err != nil {
		return result, err
	}
	branch, err := g.CurrentBranch(lookup, root)
	if (err != nil && !errors.Is(err, gitx.ErrDetachedHead)) || branch != snapshot.Branch {
		return result, NewError(gitx.CodeWorkspaceChanged, "The working version changed during the status check.")
	}
	if name == "" && hosting.ValidPreviewName(client.Site, snapshot.Branch) {
		name = snapshot.Branch
	}
	if name != "" && !hosting.ValidPreviewName(client.Site, name) {
		return result, NewError("invalid_preview_name", "Choose a valid Shared Preview name with --name.")
	}
	live, liveErr := client.Selection(lookup, gitx.DefaultLiveBranch)
	if liveErr == nil {
		result.LiveWebsite = selectedStatus(live)
	}
	if name != "" {
		previewCtx, stop := context.WithTimeout(ctx, timeout)
		preview, err := client.Preview(previewCtx, name, false)
		stop()
		switch {
		case err == nil:
			result.SharedPreview = selectedStatus(preview)
		case !errors.Is(err, hosting.ErrPreviewNotFound):
			result.Warnings = append(result.Warnings, "Could not check the requested Shared Preview.")
		}
	}
	// Historical evidence is independent of both current selections. Never
	// consume site-status's fallback preview, even when the lookup failed.
	if uploadID != "" {
		inspect, stop := context.WithTimeout(ctx, timeout)
		defer stop()
		if client, err := w.hostingClient(inspect, snapshot); err == nil {
			outcome, err := m.RunRemoteStatus(inspect, root, timeout, misex.RemoteStatusOptions{
				Contract: contract, Origin: client.Origin, Site: client.Site, Token: client.Token, UploadID: uploadID,
			})
			if err == nil {
				result.Outcome = outcome.Outcome
			}
		}
	}
	if liveErr != nil {
		return result, NewError(misex.CodeStatusFailed, "Could not check the Live Website.")
	}
	return result, nil
}
