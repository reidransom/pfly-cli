package cli

// CLIError represents a structured user-facing CLI failure with an error code,
// human message, optional details, and process exit code.
type CLIError struct {
	Code     string
	Message  string
	Details  string
	ExitCode int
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
