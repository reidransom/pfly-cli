package gitx

import (
	"errors"
	"fmt"
	"strings"

	"github.com/reidransom/pfly-cli/internal/output"
)

// Structured error codes returned by internal/gitx operations.
const (
	CodeWorkspaceChanged      = "workspace_changed"
	CodePushUnknown           = "push_unknown"
	CodePushRejected          = "push_rejected"
	CodeAccessDenied          = "access_denied"
	CodeSyncRequired          = "sync_required"
	CodeUnreachableCommit     = "unreachable_commit"
	CodePushDestination       = "push_destination_mismatch"
	CodeRemoteMainMissing     = "remote_main_missing"
	CodeDefaultBranchMismatch = "default_branch_mismatch"
	CodeOperationInProgress   = "operation_in_progress"
	CodeWorkspaceBusy         = "workspace_busy"
	CodeInvalidRepoTarget     = "invalid_repo_target"
	CodeInvalidBranchName     = "invalid_branch_name"
	CodeNotGitRepo            = "not_git_repo"
	CodeNoOrigin              = "no_origin"
	CodeRepoMismatch          = "repo_mismatch"
	CodeTargetNotEmpty        = "target_not_empty"
	CodeUnbornHead            = "unborn_head"
	CodeDetachedHead          = "detached_head"
	CodeDirtyWorktree         = "dirty_worktree"
	CodeGitCommand            = "git_command_failed"
)

// Sentinel errors for programmatic matching with errors.Is.
var (
	ErrWorkspaceChanged      = errors.New("workspace changed")
	ErrPushUnknown           = errors.New("push outcome unknown")
	ErrPushRejected          = errors.New("push rejected")
	ErrAccessDenied          = errors.New("permission denied")
	ErrSyncRequired          = errors.New("synchronization required")
	ErrUnreachableCommit     = errors.New("commit unreachable on website remote")
	ErrPushDestination       = errors.New("ambiguous push destination")
	ErrNoMatchingRemote      = errors.New("no remote matches the asserted repository")
	ErrRemoteMainMissing     = errors.New("remote is missing main")
	ErrDefaultBranchMismatch = errors.New("the default branch must be main")
	ErrOperationInProgress   = errors.New("unfinished Git operation")
	ErrWorkspaceBusy         = errors.New("workspace is busy")
	ErrInvalidRepoTarget     = errors.New("invalid repository target")
	ErrInvalidBranchName     = errors.New("invalid branch name")
	ErrNotGitRepo            = errors.New("not a git repository")
	ErrNoOrigin              = errors.New("git remote origin not configured")
	ErrRepoMismatch          = errors.New("directory belongs to a different repository")
	ErrTargetNotEmpty        = errors.New("target directory is not empty")
	ErrUnbornHead            = errors.New("workspace has no checked-out commit")
	ErrDetachedHead          = errors.New("repository is in detached HEAD state")
	ErrDirtyWorktree         = errors.New("workspace has uncommitted changes")
	ErrGitCommand            = errors.New("git command failed")
)

// Error is a structured Git workspace error carrying a stable machine code,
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
