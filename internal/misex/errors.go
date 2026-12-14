package misex

import (
	"errors"
	"fmt"
	"strings"

	"github.com/reidransom/pfly-cli/internal/output"
)

// Structured error codes returned by internal/misex operations.
const (
	CodeMissingMiseTOML  = "missing_mise_toml"
	CodeMiseTrustFailed  = "mise_trust_failed"
	CodeMiseInstall      = "mise_install_failed"
	CodeMiseTasksFailed  = "mise_tasks_failed"
	CodeDeployFailed     = "deploy_failed"
	CodeDeployUnverified = "deploy_unverified"
	CodePreviewFailed    = "preview_failed"
	CodeStatusFailed     = "status_failed"
	CodeMiseCommand      = "mise_command_failed"
)

// Sentinel errors for programmatic matching with errors.Is.
var (
	ErrMissingMiseTOML   = errors.New("root mise.toml not found")
	ErrMiseTrustFailed   = errors.New("mise trust failed")
	ErrMiseInstall       = errors.New("mise install failed")
	ErrMiseTasksFailed   = errors.New("mise tasks failed")
	ErrDeployTaskMissing = errors.New("root deploy task not found")
	ErrDeployFailed      = errors.New("deploy task failed")
	ErrDeployUnverified  = errors.New("deployment could not be verified")
	ErrPreviewFailed     = errors.New("preview task failed")
	ErrStatusFailed      = errors.New("status task failed")
	ErrMiseCommand       = errors.New("mise command failed")
)

// Error is a structured mise execution error carrying a stable machine code,
// human-friendly message, optional redacted diagnostic details, and an underlying cause.
type Error struct {
	Code    string
	Message string
	Details string
	Err     error
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	msg := output.Redact(strings.TrimSpace(e.Message))
	details := output.Redact(strings.TrimSpace(e.Details))
	switch {
	case msg != "" && details != "":
		return fmt.Sprintf("%s: %s", msg, details)
	case msg != "":
		return msg
	case details != "":
		return details
	case e.Err != nil:
		return output.Redact(e.Err.Error())
	default:
		return e.Code
	}
}

// Unwrap returns the underlying sentinel or wrapped error.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func newError(code string, sentinel error, message, details string) *Error {
	return &Error{
		Code:    code,
		Message: output.Redact(strings.TrimSpace(message)),
		Details: output.Redact(strings.TrimSpace(details)),
		Err:     sentinel,
	}
}

func wrapError(code string, sentinel, cause error, message, details string) *Error {
	wrapped := sentinel
	if cause != nil {
		if sentinel != nil {
			wrapped = fmt.Errorf("%w: %v", sentinel, cause)
		} else {
			wrapped = cause
		}
	}
	return &Error{
		Code:    code,
		Message: output.Redact(strings.TrimSpace(message)),
		Details: output.Redact(strings.TrimSpace(details)),
		Err:     wrapped,
	}
}
