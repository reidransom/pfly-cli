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
	if !verbose && command != "doctor" {
		return display
	}

	// Report normalization can omit the original diagnostic from JSON.
	display.details = failure.Details
	if display.details == "" {
		var original *CLIError
		var gitErr *gitx.Error
		switch {
		case errors.As(cause, &original) && original.Details != "":
			display.details = original.Details
		case errors.As(cause, &gitErr):
			display.details = firstNonEmpty(gitErr.Details, gitErr.Message)
		}
	}
	if display.details == display.message {
		display.details = ""
	}
	return display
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
