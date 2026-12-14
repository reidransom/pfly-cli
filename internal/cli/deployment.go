package cli

import (
	"context"
	"errors"

	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
	"github.com/reidransom/pfly-cli/internal/output"
)

type deploymentReport struct {
	Branch             string              `json:"branch"`
	Revision           string              `json:"revision"`
	CommitCreated      bool                `json:"commit_created"`
	Push               string              `json:"push"`
	Deploy             string              `json:"deploy"`
	WorkspaceBranch    string              `json:"workspace_branch"`
	URL                string              `json:"url,omitempty"`
	LiveWebsiteChanged *bool               `json:"live_website_changed"`
	Recovery           string              `json:"recovery,omitempty"`
	Plan               *publishPlan        `json:"plan,omitempty"`
	Error              *output.ErrorDetail `json:"error,omitempty"`
	humanRecovery      string
}

func newDeploymentReport() deploymentReport {
	return deploymentReport{Push: gitx.PushNotAttempted, Deploy: "not_attempted", LiveWebsiteChanged: new(bool)}
}

func (w *lockedWorkspace) prepareDeploy(ctx context.Context) error {
	if w.mise == nil {
		return NewError("mise_missing", "Run pfly open to prepare your website workspace.")
	}
	if err := w.mise.PrepareWorkspace(ctx, w.root); err != nil {
		return err
	}
	return w.mise.CheckDeployTask(ctx, w.root)
}

func (w *lockedWorkspace) verifyDeploy(ctx context.Context, expected gitx.Snapshot) error {
	return w.git.VerifyDeploy(ctx, w.root, expected)
}

func (r *deploymentReport) recordSaveFailure(err error, action string) {
	if errors.Is(err, gitx.ErrGitCommand) {
		r.Recovery = "Review the changes in your workspace and resolve the reported problem before " + action + " again."
		r.humanRecovery = "Review the changes in your workspace and try again with --verbose for troubleshooting details."
	}
}

// Record the hosting outcome independently of Git progress and later cleanup.
func (r *deploymentReport) recordDeploy(result misex.DeployResult, err error) {
	if err != nil {
		r.LiveWebsiteChanged = nil
		r.Deploy = "unverified"
		if errors.Is(err, misex.ErrDeployFailed) {
			r.Deploy = "failed"
		}
		r.Recovery = "Run pfly status to check the website before trying again."
		return
	}
	live := result.Environment == "live"
	r.LiveWebsiteChanged = &live
	r.URL, r.Deploy = result.URL, "succeeded"
}

func (r deploymentReport) render(p *output.Printer, command string, err error) error {
	failure := translateError(err, "deployment_error", "Could not "+command+" your website.")
	if failure != nil {
		// translateError may return the caller's CLIError. Normalize a copy.
		normalized := *failure
		failure = &normalized
		switch failure.Code {
		case misex.CodeDeployFailed, misex.CodeDeployUnverified:
			var taskErr *misex.Error
			if errors.As(err, &taskErr) {
				failure.Message, failure.Details = taskErr.Message, taskErr.Details
			}
		case gitx.CodeInvalidBranchName, gitx.CodeDetachedHead:
			failure.Message, failure.Details = "Open a non-live working version before continuing.", ""
		case gitx.CodeAccessDenied:
			failure.Message, failure.Details = "You do not have permission to save changes online.", ""
		case gitx.CodeSyncRequired:
			failure.Message, failure.Details = "The online revision changed.", ""
		case gitx.CodePushUnknown:
			failure.Message, failure.Details = "Could not verify whether your changes were saved online.", ""
		case gitx.CodePushRejected:
			failure.Message, failure.Details = "Your online changes were rejected.", ""
		}
		r.Error = &output.ErrorDetail{Code: failure.Code, Message: failure.Message, Details: failure.Details}
	}
	if p.IsJSON() {
		if err := p.EnvelopeJSON(failure == nil, command, r); err != nil {
			return err
		}
		if failure != nil {
			return failure.WithSilent()
		}
		return nil
	}

	if r.CommitCreated {
		p.Step("Saved your website revision.")
	}
	switch r.Push {
	case gitx.PushUpdated:
		p.Step("Saved your changes online.")
	case gitx.PushUpToDate:
		p.Step("Your changes are already online.")
	}
	switch r.Deploy {
	case "succeeded":
		if command == "share" {
			p.Line("Your Shared Preview is ready.")
			p.Line(r.URL)
			p.Line("Your Live Website has not changed.")
		} else {
			p.Line("Your Live Website has been published.")
			p.Line(r.URL)
		}
	case "not_attempted":
		if r.Push != gitx.PushNotAttempted {
			p.Notice("Deployment did not start.")
		}
	}
	if failure == nil {
		return nil
	}
	display := presentError(command, err, failure, firstNonEmpty(r.humanRecovery, r.Recovery), p.IsVerbose())
	if err := p.Error(command, failure.Code, display.message, display.details); err != nil {
		return err
	}
	if display.recovery != "" {
		p.Notice(display.recovery)
	}
	return failure.WithSilent()
}
