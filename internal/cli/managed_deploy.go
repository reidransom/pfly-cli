package cli

import (
	"context"
	"errors"
	"time"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

func taskExchangeError(action string, err error) error {
	switch {
	case errors.Is(err, auth.ErrTaskSignedOut):
		return NewError("task_signed_out", "Sign in with pfly login before deploying this website.")
	case errors.Is(err, auth.ErrTaskDenied):
		return NewError("task_denied", "The server denied "+action+". Check the reviewed revision and your access.")
	case errors.Is(err, auth.ErrTaskUnknown), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return NewError("task_unverified", "Could not verify "+action+". Check the website status before starting a new deployment.")
	default:
		return NewError("task_unavailable", "Could not request "+action+". Check the Git credential helper and repository configuration.")
	}
}

// share and publish enter here only after verifying the pushed branch. Keep
// one deadline through the helper and all project commands, including waits.
func (w *lockedWorkspace) deploy(ctx context.Context, expected gitx.Snapshot, intent string, opts misex.DeployOptions) (misex.DeployResult, error) {
	var result misex.DeployResult
	ctx, stop := context.WithTimeout(ctx, opts.Timeout)
	defer stop()
	_, target, err := w.bind(ctx, expected)
	if err != nil {
		return result, err
	}
	if !w.contract.Managed {
		return w.mise.RunDeploy(ctx, w.root, opts)
	}
	if opts.Branch != expected.Branch || opts.Revision != expected.Revision {
		return result, approvalStale()
	}
	repository := "/git/" + target.Slug + ".git"
	grant, err := w.manager.TaskToken(ctx, target.Origin, auth.TaskRequest{
		Task: "deploy", RepositoryPath: repository, Branch: expected.Branch,
		Revision: expected.Revision, Environment: opts.Environment, TargetURL: opts.TargetURL, IntentID: intent,
	})
	if err != nil {
		return result, taskExchangeError("deployment access", err)
	}
	ctx, expire := context.WithDeadline(ctx, time.Unix(grant.ExpiresAt, 0))
	defer expire()
	phase := misex.ManagedOptions{DeployOptions: opts, Token: grant.Token, Origin: target.Origin, Site: target.Slug,
		Secrets: []string{grant.Token, grant.GrantID, intent}}
	if err = w.checkPhase(ctx, expected, false); err != nil {
		return result, err
	}
	phase.CDNURL, err = w.mise.RunPrepare(ctx, w.root, phase)
	if err != nil {
		return result, err
	}
	if err = w.checkPhase(ctx, expected, false); err != nil {
		return result, err
	}
	build := phase
	build.Token = ""
	if err = w.mise.RunBuild(ctx, w.root, build); err != nil {
		return result, err
	}
	if err = w.checkPhase(ctx, expected, false); err != nil {
		return result, err
	}
	result, err = w.mise.RunUpload(ctx, w.root, phase)
	if err != nil {
		return result, err
	}
	phase.UploadID = result.UploadID
	if err = w.checkPhase(ctx, expected, true); err != nil {
		return result, err
	}
	err = w.manager.ConfirmTask(ctx, target.Origin, auth.TaskConfirmation{
		GrantID: grant.GrantID, UploadID: phase.UploadID, RepositoryPath: repository,
		Branch: expected.Branch, Revision: expected.Revision,
	})
	if err != nil {
		return result, taskExchangeError("deployment confirmation", err)
	}
	if err = w.checkPhase(ctx, expected, false); err != nil {
		return result, err
	}
	final, err := w.mise.RunFinalize(ctx, w.root, phase)
	// Even a lost finalize response has a known, already confirmed upload.
	final.UploadID = phase.UploadID
	if err != nil {
		final.OperationID = firstNonEmpty(result.OperationID, final.OperationID)
		final.ManifestID = firstNonEmpty(result.ManifestID, final.ManifestID)
	}
	return final, err
}

func (w *lockedWorkspace) checkPhase(ctx context.Context, expected gitx.Snapshot, checkTip bool) error {
	if ctx.Err() != nil {
		return NewError("deployment_interrupted", "Deployment stopped or its authorization expired.")
	}
	if err := w.verifyContract(); err != nil {
		return err
	}
	if checkTip {
		if err := w.git.VerifyDeploy(ctx, w.root, expected); err != nil {
			return err
		}
		return w.verifyContract()
	}
	return w.git.VerifyLocal(ctx, w.root, expected)
}
