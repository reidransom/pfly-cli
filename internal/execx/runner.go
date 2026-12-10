package execx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Spec describes an external command invocation.
type Spec struct {
	Name         string
	Args         []string
	Dir          string
	Env          []string  // Full environment; when nil, inherits Runner base env / os.Environ().
	ExtraEnv     []string  // Additional KEY=VALUE overrides merged on top of the effective Env.
	Stdin        io.Reader // Optional stdin source.
	StdoutWriter io.Writer // Optional additional writer to stream stdout while still capturing it.
	StderrWriter io.Writer // Optional additional writer to stream stderr while still capturing it.
}

// Result holds the captured output and exit status of a completed command.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner executes external commands and resolves binaries on PATH.
type Runner interface {
	Run(ctx context.Context, spec Spec) (Result, error)
	LookPath(file string) (string, error)
}

// OSRunner executes real OS subprocesses using os/exec.
type OSRunner struct {
	// BaseEnv optionally overrides the inherited environment when Spec.Env is nil.
	BaseEnv []string
}

// NewOSRunner returns an OSRunner with an optional base environment.
func NewOSRunner(baseEnv []string) *OSRunner {
	return &OSRunner{BaseEnv: baseEnv}
}

// LookPath resolves file against the runner's effective PATH (or os.Getenv("PATH")).
func (r *OSRunner) LookPath(file string) (string, error) {
	if r != nil && r.BaseEnv != nil {
		if pathEnv, ok := EnvValue(r.BaseEnv, "PATH"); ok {
			return LookPathIn(file, pathEnv)
		}
	}
	return LookPathIn(file, os.Getenv("PATH"))
}

// Run executes the command described by spec, capturing stdout and stderr separately.
func (r *OSRunner) Run(ctx context.Context, spec Spec) (Result, error) {
	env := r.resolveEnv(spec)

	name := spec.Name
	if name != "" && !strings.ContainsRune(name, os.PathSeparator) && !strings.ContainsRune(name, '/') {
		if pathEnv, ok := EnvValue(env, "PATH"); ok {
			resolved, err := LookPathIn(name, pathEnv)
			if err != nil {
				return Result{ExitCode: -1}, err
			}
			name = resolved
		}
	}

	cmd := exec.CommandContext(ctx, name, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = env
	if spec.Stdin != nil {
		cmd.Stdin = spec.Stdin
	}

	var stdoutBuf, stderrBuf bytes.Buffer
	if spec.StdoutWriter != nil {
		cmd.Stdout = io.MultiWriter(&stdoutBuf, spec.StdoutWriter)
	} else {
		cmd.Stdout = &stdoutBuf
	}
	if spec.StderrWriter != nil {
		cmd.Stderr = io.MultiWriter(&stderrBuf, spec.StderrWriter)
	} else {
		cmd.Stderr = &stderrBuf
	}

	err := cmd.Run()
	res := Result{
		Stdout: stdoutBuf.String(),
		Stderr: stderrBuf.String(),
	}
	if err == nil {
		return res, nil
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
	} else {
		res.ExitCode = -1
	}
	return res, err
}

func (r *OSRunner) resolveEnv(spec Spec) []string {
	var base []string
	switch {
	case spec.Env != nil:
		base = spec.Env
	case r != nil && r.BaseEnv != nil:
		base = r.BaseEnv
	default:
		base = os.Environ()
	}

	if len(spec.ExtraEnv) > 0 {
		return MergeEnv(base, spec.ExtraEnv...)
	}

	out := make([]string, len(base))
	copy(out, base)
	return out
}
