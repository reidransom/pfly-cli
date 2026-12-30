package cli

import (
	"context"
	"errors"

	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/hosting"
	"github.com/reidransom/pfly-cli/internal/misex"
	"github.com/reidransom/pfly-cli/internal/output"
)

type deploymentReport struct {
	UploadID           string              `json:"upload_id,omitempty"`
	OperationID        string              `json:"operation_id,omitempty"`
	ManifestID         string              `json:"manifest_id,omitempty"`
	Name               string              `json:"name,omitempty"`
	Generation         *int64              `json:"generation,omitempty"`
	ReleaseID          *int64              `json:"release_id,omitempty"`
	Source             *hosting.Source     `json:"source,omitempty"`
	Branch             string              `json:"branch,omitempty"`
	Revision           string              `json:"revision"`
	CommitCreated      bool                `json:"commit_created"`
	Push               string              `json:"push"`
	Deploy             string              `json:"deploy"`
	WorkspaceBranch    string              `json:"workspace_branch,omitempty"`
	URL                string              `json:"url,omitempty"`
	HTTPSReady         *bool               `json:"https_ready,omitempty"`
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
	return w.verifyContract()
}

func (r *deploymentReport) recordSaveFailure(err error, action string) {
	if errors.Is(err, gitx.ErrDirtyWorktree) {
		r.Recovery = "Use Git to review and commit the intended changes separately before continuing."
	}
	if errors.Is(err, gitx.ErrGitCommand) {
		r.Recovery = "Review the changes in your workspace and resolve the reported problem before " + action + " again."
		r.humanRecovery = "Review the changes in your workspace and try again with --verbose for troubleshooting details."
	}
}

// Record the hosting outcome independently of Git progress and later cleanup.
func (r *deploymentReport) recordDeploy(result misex.DeployResult, err error) {
	r.UploadID, r.OperationID, r.ManifestID = result.UploadID, result.OperationID, result.ManifestID
	if err != nil {
		r.LiveWebsiteChanged = nil
		r.Deploy = "unverified"
		if errors.Is(err, misex.ErrDeployFailed) {
			r.Deploy = "failed"
		}
		r.Recovery = "Run pfly status to check the website before trying again."
		if r.UploadID != "" {
			r.Recovery = "Run pfly status --upload " + r.UploadID + " to check the original deployment before trying again."
		}
		return
	}
	live := result.Environment == "live"
	r.LiveWebsiteChanged = &live
	r.URL, r.Deploy = result.URL, "succeeded"
}

func deploymentMessage(command string, cause error, code string) string {
	if command != "share" && command != "publish" {
		return ""
	}
	switch code {
	case gitx.CodePushDestination:
		var gitErr *gitx.Error
		if command == "publish" && !errors.As(cause, &gitErr) {
			return "This workspace's online address is not configured for publishing. Ask the developer to check the website setup."
		}
	case misex.CodeDeployFailed:
		if command == "share" {
			return "Could not update your Shared Preview."
		}
		return "Could not publish your Live Website."
	case misex.CodeDeployUnverified:
		// A reviewed-address mismatch has its own, more specific CLIError.
		var taskErr *misex.Error
		if !errors.As(cause, &taskErr) {
			return ""
		}
		action, outcome := "Updating your Shared Preview", "your Shared Preview was updated."
		if command == "publish" {
			action, outcome = "Publishing your Live Website", "your Live Website was published."
		}
		switch {
		case errors.Is(cause, context.DeadlineExceeded):
			return action + " timed out."
		case errors.Is(cause, context.Canceled):
			return action + " was interrupted."
		default:
			return "Could not confirm whether " + outcome
		}
	}
	return ""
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
		case gitx.CodeDetachedHead:
			failure.Message, failure.Details = "Use Git to put your edits on a branch before continuing.", ""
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
			switch {
			case r.Name == "" || r.HTTPSReady != nil && *r.HTTPSReady:
				p.Line("Your Shared Preview is ready.")
			case r.HTTPSReady == nil:
				p.Line("Your Shared Preview has been updated.")
			default:
				p.Line("Your Shared Preview release has been selected.")
			}
			p.Line(r.URL)
			p.Line("Your Live Website has not changed.")
		} else {
			p.Line("Your Live Website has been published.")
			p.Line(r.URL)
		}
		if r.ReleaseID != nil {
			if r.Name != "" {
				p.Linef("Shared Preview name: %s", r.Name)
			}
			p.Line(releaseSummary(*r.Generation, r.ReleaseID, r.Source))
		}
	case "not_attempted":
		if r.Push != gitx.PushNotAttempted {
			if command == "share" {
				p.Notice("Shared Preview update did not start.")
			} else {
				p.Notice("Live Website publication did not start.")
			}
		}
	}
	if failure == nil {
		return nil
	}
	if r.OperationID != "" {
		p.Notice("Publication operation " + r.OperationID)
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
