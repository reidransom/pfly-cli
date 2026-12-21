package cli

import (
	"context"
	"errors"
	"time"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

// Status, doctor and live planning all observe the working branch. Only the
// optional upload selector scopes historical inspection, including after a
// publication has restored an unrelated branch.
func remoteStatus(ctx context.Context, g *gitx.Client, m *misex.Client, manager *auth.Manager, root string, snapshot gitx.Snapshot, contract misex.Contract, uploadID string, timeout time.Duration) (misex.RemoteStatusResult, error) {
	var empty misex.RemoteStatusResult
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if uploadID != "" && (!contract.Managed || !misex.ValidUploadID(uploadID)) {
		return empty, NewError("invalid_upload_id", "Choose a valid managed upload to inspect.")
	}
	opts := misex.RemoteStatusOptions{Branch: snapshot.Branch, Contract: contract, UploadID: uploadID}
	if current, err := misex.ReadContract(root); err != nil || current != contract {
		return empty, NewError(gitx.CodeWorkspaceChanged, "The website configuration changed during the status check.")
	}
	if !contract.Managed {
		return m.RunRemoteStatus(ctx, root, timeout, opts)
	}

	// Recheck the effective URLs on both sides of the helper call. Never let
	// a local status task or a changed checkout redirect a read credential.
	verify := func() (gitx.RepoTarget, error) {
		branch, err := g.CurrentBranch(ctx, root)
		if (err != nil && !errors.Is(err, gitx.ErrDetachedHead)) || branch != snapshot.Branch {
			return gitx.RepoTarget{}, NewError(gitx.CodeWorkspaceChanged, "The working version changed during the status check.")
		}
		dest, err := g.VerifyDestination(ctx, root, snapshot)
		if err != nil {
			return gitx.RepoTarget{}, WrapError(gitx.CodePushDestination, "Check that the HTTPS fetch and push URLs for "+snapshot.Remote+" match PFLY_REPOSITORY.", err)
		}
		return managedTarget(dest, contract.Repository)
	}
	target, err := verify()
	if err != nil {
		return empty, err
	}
	grant, err := manager.TaskToken(ctx, target.Origin, auth.TaskRequest{
		Task: misex.TaskRemoteStatus, RepositoryPath: "/git/" + target.Slug + ".git", UploadID: uploadID,
	})
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrTaskSignedOut):
			return empty, NewError("task_signed_out", "Run pfly login to check hosted website status.")
		case errors.Is(err, auth.ErrTaskDenied):
			return empty, NewError("task_denied", "You do not have access to the requested hosted website status.")
		default:
			return empty, WrapError("task_unavailable", "Could not obtain read access to the hosted website. Check your sign-in and credential helper.", err)
		}
	}
	ctx, expire := context.WithDeadline(ctx, time.Unix(grant.ExpiresAt, 0))
	defer expire()
	if _, err := verify(); err != nil {
		return empty, err
	}
	opts.Origin, opts.Site, opts.Token = target.Origin, target.Slug, grant.Token
	opts.Secrets = []string{grant.GrantID}
	return m.RunRemoteStatus(ctx, root, timeout, opts)
}
