package execx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Spec describes an external command invocation.
type Spec struct {
	CancelGrace  time.Duration // Allow SIGTERM cleanup before forced cancellation. Zero kills immediately.
	Name         string
	Args         []string
	Dir          string
	Env          []string  // Full environment; when nil, inherits Runner base env / os.Environ().
	ExtraEnv     []string  // Additional KEY=VALUE overrides merged on top of the effective Env.
	Stdin        io.Reader // Optional stdin source.
	StdoutWriter io.Writer // Optional additional writer to stream stdout while still capturing it.
	StderrWriter io.Writer // Optional additional writer to stream stderr while still capturing it.
	CaptureLimit int       // Maximum bytes retained per stream (zero means unlimited). Writers receive all bytes.
}

// Result holds the captured output and exit status of a completed command.
type Result struct {
	Stdout          string
	Stderr          string
	ExitCode        int
	StdoutTruncated bool
	StderrTruncated bool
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
	// Git and mise may spawn helpers that keep the output pipes open. Kill
	// their group on cancellation, never on a successful preview launch.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	signal := syscall.SIGKILL
	cmd.WaitDelay = time.Second
	if spec.CancelGrace > 0 {
		signal = syscall.SIGTERM
		cmd.WaitDelay = spec.CancelGrace
	}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, signal)
	}
	cmd.Dir = spec.Dir
	cmd.Env = env
	if spec.Stdin != nil {
		cmd.Stdin = spec.Stdin
	}

	stdoutBuf := capture{limit: spec.CaptureLimit}
	stderrBuf := capture{limit: spec.CaptureLimit}
	cmd.Stdout = stdoutBuf.tee(spec.StdoutWriter)
	cmd.Stderr = stderrBuf.tee(spec.StderrWriter)

	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) || (spec.CancelGrace > 0 && ctx.Err() != nil && cmd.Process != nil) {
		// The launcher exited but a child still owns its pipes.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	res := Result{
		Stdout:          stdoutBuf.buf.String(),
		Stderr:          stderrBuf.buf.String(),
		StdoutTruncated: stdoutBuf.truncated,
		StderrTruncated: stderrBuf.truncated,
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

type capture struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (c *capture) tee(w io.Writer) io.Writer {
	if w == nil {
		return c
	}
	return io.MultiWriter(c, w)
}

func (c *capture) Write(p []byte) (int, error) {
	n := len(p)
	if c.limit > 0 && n > c.limit-c.buf.Len() {
		p = p[:c.limit-c.buf.Len()]
		c.truncated = true
	}
	c.buf.Write(p)
	return n, nil
}

var privateCredential = regexp.MustCompile(`(?:host_[A-Za-z0-9_-]{43}|git(?:at|r)_[A-Za-z0-9_.-]+)`)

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

	// Never propagate pFly credentials inherited from another process.
	// Explicit per-command overrides (only Takeoff for the hosting token)
	// are separate from the ambient environment and generic provider keys.
	var clean []string
	for i, entry := range base {
		name, value, _ := strings.Cut(entry, "=")
		if name == "PFLY_API_TOKEN" || name == "PFLY_GRANT_ID" || name == "R2WARE_PUBLISH_INTENT" ||
			(strings.Contains(value, "host_") || strings.Contains(value, "git")) && privateCredential.MatchString(value) {
			if clean == nil {
				clean = make([]string, i, len(base))
				copy(clean, base[:i])
			}
			continue
		}
		if clean != nil {
			clean = append(clean, entry)
		}
	}
	if clean != nil {
		base = clean
	}
	if len(spec.ExtraEnv) > 0 {
		return MergeEnv(base, spec.ExtraEnv...)
	}
	return base
}
