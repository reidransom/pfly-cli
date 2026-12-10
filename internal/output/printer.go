package output

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

// Options configures a Printer.
type Options struct {
	Stdout  io.Writer
	Stderr  io.Writer
	JSON    bool
	Verbose bool
}

// ErrorDetail is the structured error object emitted inside a --json error envelope.
type ErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details string `json:"details,omitempty"`
}

// ErrorEnvelope is the top-level JSON object written to stdout on failure in --json mode.
type ErrorEnvelope struct {
	OK      bool        `json:"ok"`
	Command string      `json:"command,omitempty"`
	Error   ErrorDetail `json:"error"`
}

// Printer handles human-friendly stdout output, optional single-object --json output,
// and redacted --verbose diagnostics on stderr.
type Printer struct {
	mu      sync.Mutex
	stdout  io.Writer
	stderr  io.Writer
	json    bool
	verbose bool
}

// New creates a Printer with defaults for nil writers.
func New(opts Options) *Printer {
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	return &Printer{
		stdout:  stdout,
		stderr:  stderr,
		json:    opts.JSON,
		verbose: opts.Verbose,
	}
}

// IsJSON reports whether JSON output mode is enabled.
func (p *Printer) IsJSON() bool {
	return p.json
}

// IsVerbose reports whether verbose diagnostic logging is enabled.
func (p *Printer) IsVerbose() bool {
	return p.verbose
}

// Step writes a completed human-friendly progress step ("✓ <msg>") to stdout.
// In --json mode this is suppressed to keep stdout valid JSON.
func (p *Printer) Step(msg string) {
	if p.json {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintf(p.stdout, "✓ %s\n", Redact(msg))
}

// Line writes a redacted line to stdout in human mode.
// In --json mode this is suppressed to keep stdout valid JSON.
func (p *Printer) Line(msg string) {
	if p.json {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintln(p.stdout, Redact(msg))
}

// Linef writes a formatted redacted line to stdout in human mode.
// In --json mode this is suppressed to keep stdout valid JSON.
func (p *Printer) Linef(format string, args ...any) {
	if p.json {
		return
	}
	p.Line(fmt.Sprintf(format, args...))
}

// Notice writes a redacted user-facing message to stderr (e.g., interactive device prompts).
func (p *Printer) Notice(msg string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintln(p.stderr, Redact(msg))
}

// Verbosef writes redacted technical diagnostics to stderr when --verbose is enabled.
// It never writes to stdout, keeping --json output clean.
func (p *Printer) Verbosef(format string, args ...any) {
	if !p.verbose {
		return
	}
	msg := Redact(fmt.Sprintf(format, args...))
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintf(p.stderr, "[verbose] %s\n", msg)
}

// SuccessJSON encodes a single redacted JSON object to stdout containing
// "ok": true, optional "command", and all fields from payload merged at top level.
func (p *Printer) SuccessJSON(command string, payload any) error {
	return p.EnvelopeJSON(true, command, payload)
}

// EnvelopeJSON encodes a single redacted JSON object to stdout containing
// "ok", optional "command", and all fields from payload merged at top level.
func (p *Printer) EnvelopeJSON(ok bool, command string, payload any) error {
	obj := make(map[string]any)
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("marshal json payload: %w", err)
		}
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			return fmt.Errorf("decode json payload: %w", err)
		}
		if m, ok := decoded.(map[string]any); ok {
			for k, v := range m {
				obj[k] = redactAny(v)
			}
		} else if decoded != nil {
			obj["data"] = redactAny(decoded)
		}
	}

	obj["ok"] = ok
	if command != "" {
		obj["command"] = Redact(command)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	enc := json.NewEncoder(p.stdout)
	enc.SetEscapeHTML(false)
	return enc.Encode(obj)
}

// Error renders a redacted error either as a single JSON envelope on stdout (--json)
// or as human-readable text on stderr.
func (p *Printer) Error(command, code, message, details string) error {
	cleanCmd := Redact(command)
	cleanCode := Redact(code)
	cleanMsg := Redact(message)
	cleanDetails := Redact(strings.TrimSpace(details))

	if p.json {
		env := ErrorEnvelope{
			OK:      false,
			Command: cleanCmd,
			Error: ErrorDetail{
				Code:    cleanCode,
				Message: cleanMsg,
				Details: cleanDetails,
			},
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		enc := json.NewEncoder(p.stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(env)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err := fmt.Fprintf(p.stderr, "Error: %s\n", cleanMsg); err != nil {
		return err
	}
	if cleanDetails != "" {
		if _, err := fmt.Fprintf(p.stderr, "%s\n", cleanDetails); err != nil {
			return err
		}
	}
	return nil
}
