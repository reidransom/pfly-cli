package execx

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEffectivePath(t *testing.T) {
	sep := string(os.PathListSeparator)

	tests := []struct {
		name        string
		home        string
		miseDataDir string
		xdgDataHome string
		currentPath string
		want        string
	}{
		{
			name:        "prepends local bin and default mise shims",
			home:        "/home/alice",
			currentPath: strings.Join([]string{"/usr/local/bin", "/usr/bin", "/bin"}, sep),
			want: strings.Join([]string{
				"/home/alice/.local/bin",
				"/home/alice/.local/share/mise/shims",
				"/usr/local/bin",
				"/usr/bin",
				"/bin",
			}, sep),
		},
		{
			name:        "respects XDG_DATA_HOME when MISE_DATA_DIR unset",
			home:        "/home/alice",
			xdgDataHome: "/var/data",
			currentPath: "/usr/bin",
			want: strings.Join([]string{
				"/home/alice/.local/bin",
				"/var/data/mise/shims",
				"/usr/bin",
			}, sep),
		},
		{
			name:        "MISE_DATA_DIR takes precedence over XDG_DATA_HOME",
			home:        "/home/alice",
			miseDataDir: "/opt/mise",
			xdgDataHome: "/var/data",
			currentPath: "/usr/bin",
			want: strings.Join([]string{
				"/home/alice/.local/bin",
				"/opt/mise/shims",
				"/usr/bin",
			}, sep),
		},
		{
			name: "deduplicates existing entries and trailing slashes",
			home: "/home/alice",
			currentPath: strings.Join([]string{
				"/usr/bin",
				"/home/alice/.local/bin/",
				"/usr/bin",
				"/home/alice/.local/share/mise/shims",
				"/bin",
			}, sep),
			want: strings.Join([]string{
				"/home/alice/.local/bin",
				"/home/alice/.local/share/mise/shims",
				"/usr/bin",
				"/bin",
			}, sep),
		},
		{
			name:        "handles empty currentPath",
			home:        "/home/alice",
			currentPath: "",
			want: strings.Join([]string{
				"/home/alice/.local/bin",
				"/home/alice/.local/share/mise/shims",
			}, sep),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := EffectivePath(tc.home, tc.miseDataDir, tc.xdgDataHome, tc.currentPath)
			if got != tc.want {
				t.Fatalf("EffectivePath() = %q, want %q", got, tc.want)
			}
			// Must be idempotent when called repeatedly.
			again := EffectivePath(tc.home, tc.miseDataDir, tc.xdgDataHome, got)
			if again != got {
				t.Fatalf("EffectivePath() not idempotent: first=%q second=%q", got, again)
			}
		})
	}
}

func TestMergeEnvAndEnvValue(t *testing.T) {
	base := []string{"HOME=/home/a", "PATH=/usr/bin", "KEEP=1"}
	merged := MergeEnv(base, "PATH=/custom:/usr/bin", "NEW_VAR=hello")

	if v, ok := EnvValue(merged, "PATH"); !ok || v != "/custom:/usr/bin" {
		t.Fatalf("PATH = (%q, %v), want (/custom:/usr/bin, true)", v, ok)
	}
	if v, ok := EnvValue(merged, "NEW_VAR"); !ok || v != "hello" {
		t.Fatalf("NEW_VAR = (%q, %v), want (hello, true)", v, ok)
	}
	if v, ok := EnvValue(merged, "KEEP"); !ok || v != "1" {
		t.Fatalf("KEEP = (%q, %v), want (1, true)", v, ok)
	}
	// Original base slice must not be mutated.
	if v, _ := EnvValue(base, "PATH"); v != "/usr/bin" {
		t.Fatalf("base slice mutated: PATH=%q", v)
	}
}

func TestOSRunnerCaptureAndStdin(t *testing.T) {
	runner := NewOSRunner(nil)
	ctx := context.Background()

	var teeOut, teeErr bytes.Buffer
	res, err := runner.Run(ctx, Spec{
		Name:         "sh",
		Args:         []string{"-c", `read line; printf "out:%s\n" "$line"; printf "err:warn\n" >&2`},
		Stdin:        strings.NewReader("hello-from-stdin\n"),
		StdoutWriter: &teeOut,
		StderrWriter: &teeErr,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", res.ExitCode)
	}
	if res.Stdout != "out:hello-from-stdin\n" {
		t.Errorf("Stdout = %q, want %q", res.Stdout, "out:hello-from-stdin\n")
	}
	if res.Stderr != "err:warn\n" {
		t.Errorf("Stderr = %q, want %q", res.Stderr, "err:warn\n")
	}
	if teeOut.String() != res.Stdout {
		t.Errorf("StdoutWriter = %q, want %q", teeOut.String(), res.Stdout)
	}
	if teeErr.String() != res.Stderr {
		t.Errorf("StderrWriter = %q, want %q", teeErr.String(), res.Stderr)
	}
}

func TestOSRunnerDirEnvAndExitCode(t *testing.T) {
	tmpDir := t.TempDir()
	runner := NewOSRunner(nil)
	ctx := context.Background()

	res, err := runner.Run(ctx, Spec{
		Name:     "sh",
		Args:     []string{"-c", `printf "%s|%s\n" "$(pwd)" "$CUSTOM_VAR"; printf "boom\n" >&2; exit 5`},
		Dir:      tmpDir,
		ExtraEnv: []string{"CUSTOM_VAR=pfly-test"},
	})
	if err == nil {
		t.Fatalf("expected non-zero exit error, got nil")
	}
	if res.ExitCode != 5 {
		t.Fatalf("ExitCode = %d, want 5", res.ExitCode)
	}
	wantOut := tmpDir + "|pfly-test\n"
	if res.Stdout != wantOut {
		t.Errorf("Stdout = %q, want %q", res.Stdout, wantOut)
	}
	if res.Stderr != "boom\n" {
		t.Errorf("Stderr = %q, want %q", res.Stderr, "boom\n")
	}
}

func TestOSRunnerLookPathAndCustomPath(t *testing.T) {
	binDir := t.TempDir()
	scriptPath := filepath.Join(binDir, "pfly-test-tool")
	script := "#!/bin/sh\necho tool-ok\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write test script: %v", err)
	}
	// Non-executable file with another name must be ignored by LookPath.
	nonExecPath := filepath.Join(binDir, "pfly-nonexec")
	if err := os.WriteFile(nonExecPath, []byte("hello"), 0o644); err != nil {
		t.Fatalf("write non-exec file: %v", err)
	}

	runner := NewOSRunner([]string{"PATH=" + binDir})

	found, err := runner.LookPath("pfly-test-tool")
	if err != nil {
		t.Fatalf("LookPath(pfly-test-tool) failed: %v", err)
	}
	if found != scriptPath {
		t.Fatalf("LookPath = %q, want %q", found, scriptPath)
	}

	if _, err := runner.LookPath("pfly-nonexec"); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("LookPath(pfly-nonexec) err = %v, want exec.ErrNotFound", err)
	}

	// Run resolves binary from runner's BaseEnv PATH even though binDir is not in parent PATH.
	res, err := runner.Run(context.Background(), Spec{Name: "pfly-test-tool"})
	if err != nil {
		t.Fatalf("Run(pfly-test-tool) failed: %v", err)
	}
	if res.Stdout != "tool-ok\n" {
		t.Fatalf("Stdout = %q, want %q", res.Stdout, "tool-ok\n")
	}

	// Restricted empty PATH must not fall back to parent PATH.
	emptyDir := t.TempDir()
	res, err = runner.Run(context.Background(), Spec{
		Name: "sh",
		Env:  []string{"PATH=" + emptyDir},
	})
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("expected exec.ErrNotFound with restricted PATH, got res=%+v err=%v", res, err)
	}
	if res.ExitCode != -1 {
		t.Fatalf("ExitCode = %d, want -1", res.ExitCode)
	}
}
