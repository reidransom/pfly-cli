package cli

import (
	"errors"
	"strings"

	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

// CLIError represents a structured user-facing CLI failure with an error code,
// human message, optional details, and process exit code.
type CLIError struct {
	Code     string
	Message  string
	Details  string
	ExitCode int
	Silent   bool
	Err      error
	recovery string
}

// NewError creates a CLIError with ExitCode 1.
func NewError(code, message string) *CLIError {
	return &CLIError{
		Code:     code,
		Message:  message,
		ExitCode: 1,
	}
}

// WrapError creates a CLIError wrapping an underlying error with ExitCode 1.
func WrapError(code, message string, err error) *CLIError {
	return &CLIError{
		Code:     code,
		Message:  message,
		ExitCode: 1,
		Err:      err,
	}
}

// WithDetails attaches diagnostic or remediation details to the error.
func (e *CLIError) WithDetails(details string) *CLIError {
	e.Details = details
	return e
}

// WithExitCode sets a specific non-zero exit code for the error.
func (e *CLIError) WithExitCode(code int) *CLIError {
	e.ExitCode = code
	return e
}

// WithSilent marks the error as already rendered by the command so ExecuteCommand
// returns its exit code without printing a duplicate error message or JSON envelope.
func (e *CLIError) WithSilent() *CLIError {
	e.Silent = true
	return e
}

// EffectiveExitCode returns ExitCode when positive, otherwise 1.
func (e *CLIError) EffectiveExitCode() int {
	if e != nil && e.ExitCode > 0 {
		return e.ExitCode
	}
	return 1
}

// Error implements the error interface.
func (e *CLIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Code
}

// Unwrap returns the underlying cause error, if any.
func (e *CLIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

type humanError struct {
	message, details, recovery string
}

func presentError(command string, cause error, failure *CLIError, recovery string, verbose bool) humanError {
	display := humanError{message: failure.Message, recovery: recovery}
	if display.message == "" {
		display.message = "Could not complete the command."
	}
	hosting := deploymentMessage(command, cause, failure.Code)
	if hosting != "" {
		display.message = hosting
	} else if command != "doctor" {
		display.workspaceGuidance(command, cause, failure.Code)
	}
	if !verbose && command != "doctor" {
		return display
	}

	// Report normalization can omit the original diagnostic from JSON.
	display.details = failure.Details
	if display.details == "" {
		var original *CLIError
		var gitErr *gitx.Error
		var miseErr *misex.Error
		switch {
		case errors.As(cause, &original) && original.Details != "":
			display.details = original.Details
		case errors.As(cause, &gitErr):
			display.details = firstNonEmpty(gitErr.Details, gitErr.Message)
		case errors.As(cause, &miseErr):
			display.details = firstNonEmpty(miseErr.Details, miseErr.Message)
		}
	}
	if display.details == display.message {
		display.details = ""
	}
	// Hosting errors can carry technical guidance in the message itself.
	if hosting != "" && failure.Message != display.message && failure.Message != display.details {
		display.details = strings.TrimSpace(failure.Message + "\n" + display.details)
	}
	return display
}

func (d *humanError) workspaceGuidance(command string, cause error, code string) {
	// Keep the more specific recovery supplied by the operation when available.
	var next string
	switch code {
	case gitx.CodeDirtyWorktree:
		d.message = "Your website has unsaved local changes."
		switch command {
		case "open", "preview":
			next = "Save or set aside your edits before switching working versions."
		case "sync":
			next = "Save your edits before syncing."
		case "publish":
			next = "Run pfly publish to review a new publication plan."
		default:
			next = "Review your edits before trying again."
		}
	case gitx.CodeInvalidBranchName:
		if command == "open" || command == "preview" {
			next = "Choose a non-live name such as preview."
			break
		}
		fallthrough
	case gitx.CodeDetachedHead:
		d.message = "Open a non-live working version before continuing."
	case gitx.CodeWorkspaceBusy:
		d.message = "Another website operation is running. Try again when it finishes."
	case gitx.CodeOperationInProgress:
		if command != "sync" || d.recovery == "" {
			d.message = "An earlier update did not finish. Ask the developer to inspect the workspace before continuing."
		}
	case gitx.CodeWorkspaceChanged:
		d.message = "The workspace changed unexpectedly. Check pfly status before trying again."
	case gitx.CodeDefaultBranchMismatch:
		d.message = "The live version is misconfigured. Ask the developer to finish setting up the website."
	case gitx.CodeRemoteMainMissing:
		d.message = "The live version is missing online. Ask the developer to finish setting up the website."
	case gitx.CodePushDestination:
		d.message = "The online address is misconfigured. Ask the developer to check the website setup."
	case gitx.CodeNoOrigin:
		d.message = "The online address is missing. Ask the developer to check the website setup."
	case gitx.CodeIdentityMissing:
		d.message = "You need a name and email to save changes. Run pfly login or ask the developer to set them up."
	case gitx.CodeSyncRequired:
		d.message = "Online changes need your review."
		next = "Run pfly sync and review your working version before trying again."
	case gitx.CodeAccessDenied:
		d.message = "You do not have permission to save changes online."
		if command != "share" || d.recovery == "" {
			d.message += " Run pfly login or ask the website owner for access."
		}
	case gitx.CodePushRejected:
		d.message = "Your online changes were rejected."
		next = "Ask the website owner to check your access before trying again."
	case gitx.CodePushUnknown:
		d.message = "Could not verify whether your changes were saved online."
		next = "Check the online version before trying again."
	case gitx.CodeSyncConflict:
		d.message = "Your changes conflict with online changes."
		next = "Ask the developer to help reconcile the changes before syncing again."
	case misex.CodeMissingMiseTOML:
		d.message = "The website configuration is missing. Ask the developer to restore it."
	case misex.CodeMiseTasksFailed:
		if errors.Is(cause, misex.ErrDeployTaskMissing) {
			d.message = "This website is not set up for sharing or publishing yet. Ask the developer to update the website configuration."
		} else {
			d.message = "Could not check the website setup. Ask the developer to check the website configuration."
		}
	case gitx.CodeInvalidRepoTarget:
		next = "Check the website name or address with the developer."
	case gitx.CodeRepoMismatch, gitx.CodeTargetNotEmpty:
		next = "Choose an empty folder for this website."
	case gitx.CodeNotGitRepo, "workspace_error":
		next = "Open your website folder and try again."
	case "invalid_origin":
		next = "Check the account address and try again."
	case "login_failed", "logout_failed":
		next = "Check your connection and try again. If the problem continues, ask the developer for help."
	case "bootstrap_failed", misex.CodeMiseInstall:
		next = "Check your connection or ask the developer to help finish setup."
	case misex.CodePreviewFailed:
		next = "Ask the developer to check the Local Preview setup."
	case misex.CodeMiseTrustFailed, misex.CodeStatusFailed:
		next = "Ask the developer to check the website setup."
	case gitx.CodeGitCommand, misex.CodeMiseCommand:
		next = "Try again with --verbose for troubleshooting details."
	}
	if next != "" && d.recovery == "" {
		d.message += " " + next
	}
}

func translateError(err error, fallbackCode, fallbackMessage string) *CLIError {
	if err == nil {
		return nil
	}
	var existing *CLIError
	if errors.As(err, &existing) {
		return existing
	}

	var gitErr *gitx.Error
	if errors.As(err, &gitErr) {
		code := gitErr.Code
		if code == "" {
			code = fallbackCode
		}
		msg := fallbackMessage
		switch gitErr.Code {
		case gitx.CodeInvalidRepoTarget:
			msg = "Invalid website repository."
		case gitx.CodeInvalidBranchName:
			msg = "Invalid working version name."
		case gitx.CodeNotGitRepo:
			msg = "This folder is not a website workspace."
		case gitx.CodeNoOrigin:
			msg = "This workspace is not connected to an online website repository."
		case gitx.CodeRepoMismatch:
			msg = "Target folder already contains a different website."
		case gitx.CodeTargetNotEmpty:
			msg = "Target folder already exists and is not empty."
		case gitx.CodeUnbornHead:
			msg = "This workspace is empty. Ask the developer to finish setting up the website."
		case gitx.CodeDetachedHead:
			msg = "Workspace is not on a working version."
		case gitx.CodeDirtyWorktree:
			msg = "Your website has unsaved local changes."
		}
		return WrapError(code, msg, err).WithDetails(firstNonEmpty(gitErr.Details, gitErr.Message, gitErr.Error()))
	}

	var miseErr *misex.Error
	if errors.As(err, &miseErr) {
		code := miseErr.Code
		if code == "" {
			code = fallbackCode
		}
		msg := fallbackMessage
		switch miseErr.Code {
		case misex.CodeMissingMiseTOML:
			msg = "Website workspace is missing its project configuration."
		case misex.CodeMiseTrustFailed:
			msg = "Could not prepare your website workspace."
		case misex.CodeMiseInstall:
			msg = "Could not install required tools."
		case misex.CodeMiseTasksFailed:
			msg = "Could not inspect website tasks."
		case misex.CodePreviewFailed:
			msg = "Could not start Local Preview."
		case misex.CodeStatusFailed:
			msg = "Could not inspect website status."
		}
		return WrapError(code, msg, err).WithDetails(firstNonEmpty(miseErr.Details, miseErr.Message, miseErr.Error()))
	}

	return WrapError(fallbackCode, fallbackMessage, err).WithDetails(err.Error())
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
