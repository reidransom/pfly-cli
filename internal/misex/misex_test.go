package misex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

type fakeRunner struct {
	calls []execx.Spec
	fn    func(ctx context.Context, spec execx.Spec) (execx.Result, error)
}

func (f *fakeRunner) Run(ctx context.Context, spec execx.Spec) (execx.Result, error) {
	specCopy := spec
	if spec.Args != nil {
		specCopy.Args = append([]string(nil), spec.Args...)
	}
	f.calls = append(f.calls, specCopy)
	if f.fn != nil {
		return f.fn(ctx, specCopy)
	}
	return execx.Result{}, nil
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	return file, nil
}

func TestPrepareWorkspace_MissingMiseTOML(t *testing.T) {
	repoRoot := t.TempDir()
	runner := &fakeRunner{}
	client := New(Options{Runner: runner})

	err := client.PrepareWorkspace(context.Background(), repoRoot)
	if err == nil {
		t.Fatal("expected error when root mise.toml is missing, got nil")
	}
	if !errors.Is(err, ErrMissingMiseTOML) {
		t.Fatalf("expected ErrMissingMiseTOML, got %v", err)
	}

	var miseErr *Error
	if !errors.As(err, &miseErr) {
		t.Fatalf("expected *misex.Error, got %T", err)
	}
	if miseErr.Code != CodeMissingMiseTOML {
		t.Fatalf("expected code %q, got %q", CodeMissingMiseTOML, miseErr.Code)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("expected zero commands before missing mise.toml check, got %d calls: %+v", len(runner.calls), runner.calls)
	}
}

func TestPrepareWorkspace_MiseTOMLIsDirectory(t *testing.T) {
	repoRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(repoRoot, "mise.toml"), 0o755); err != nil {
		t.Fatalf("mkdir mise.toml: %v", err)
	}

	runner := &fakeRunner{}
	client := New(Options{Runner: runner})

	err := client.PrepareWorkspace(context.Background(), repoRoot)
	if !errors.Is(err, ErrMissingMiseTOML) {
		t.Fatalf("expected ErrMissingMiseTOML when mise.toml is a directory, got %v", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("expected zero commands when mise.toml is a directory, got %d", len(runner.calls))
	}
}

func TestPrepareWorkspaceRejectsAmbiguousCeiling(t *testing.T) {
	root := filepath.Join(t.TempDir(), "parent:other", "website")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "mise.toml"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{}
	err := New(Options{Runner: runner}).PrepareWorkspace(t.Context(), root)
	if !errors.Is(err, ErrMiseTrustFailed) || len(runner.calls) != 0 {
		t.Fatalf("expected refusal before invoking mise, got %v and %d calls", err, len(runner.calls))
	}
}

func TestWorkspaceSpecIsolatesSymlinkedWorkspace(t *testing.T) {
	root := filepath.Join(t.TempDir(), "website")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	existing := t.TempDir()
	client := New(Options{Env: []string{"MISE_CEILING_PATHS=" + existing}})
	spec, err := client.workspaceSpec(link, "run", TaskDeploy)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"MISE_CEILING_PATHS":                    existing + string(os.PathListSeparator) + parent,
		"MISE_OVERRIDE_CONFIG_FILENAMES":        "mise.toml",
		"MISE_OVERRIDE_TOOL_VERSIONS_FILENAMES": "none",
	} {
		if got, _ := execx.EnvValue(spec.Env, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestPrepareWorkspace_TrustsExactRootAndInstalls(t *testing.T) {
	repoRoot := t.TempDir()
	rootTOML := filepath.Join(repoRoot, "mise.toml")
	if err := os.WriteFile(rootTOML, []byte("[tasks.preview]\nrun = \"echo ok\"\n"), 0o644); err != nil {
		t.Fatalf("write root mise.toml: %v", err)
	}
	// Create a nested mise.toml to confirm it is never trusted.
	subDir := filepath.Join(repoRoot, "nested")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "mise.toml"), []byte("[tools]\n"), 0o644); err != nil {
		t.Fatalf("write nested mise.toml: %v", err)
	}

	t.Run("default mode suppresses routine output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		printer := output.New(output.Options{Stdout: &stdout, Stderr: &stderr, Verbose: false})
		runner := &fakeRunner{
			fn: func(_ context.Context, spec execx.Spec) (execx.Result, error) {
				return execx.Result{
					Stdout: "installing jigyll\n",
					Stderr: "mise progress log\n",
				}, nil
			},
		}

		client := New(Options{Runner: runner, Printer: printer})
		if err := client.PrepareWorkspace(context.Background(), repoRoot); err != nil {
			t.Fatalf("PrepareWorkspace returned unexpected error: %v", err)
		}

		if len(runner.calls) != 2 {
			t.Fatalf("expected 2 commands (trust + install), got %d: %+v", len(runner.calls), runner.calls)
		}

		trustCall := runner.calls[0]
		if trustCall.Name != "mise" {
			t.Fatalf("expected mise binary, got %q", trustCall.Name)
		}
		if trustCall.Dir != repoRoot {
			t.Fatalf("expected trust Dir=%q, got %q", repoRoot, trustCall.Dir)
		}
		wantTrustArgs := []string{"trust", rootTOML}
		if !reflect.DeepEqual(trustCall.Args, wantTrustArgs) {
			t.Fatalf("expected trust args %v, got %v", wantTrustArgs, trustCall.Args)
		}

		installCall := runner.calls[1]
		if installCall.Name != "mise" || installCall.Dir != repoRoot {
			t.Fatalf("unexpected install call: %+v", installCall)
		}
		if !reflect.DeepEqual(installCall.Args, []string{"install"}) {
			t.Fatalf("expected install args [install], got %v", installCall.Args)
		}

		if stdout.Len() != 0 || stderr.Len() != 0 {
			t.Fatalf("expected hidden output in default mode, got stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})

	t.Run("verbose mode logs redacted output to stderr only", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		printer := output.New(output.Options{Stdout: &stdout, Stderr: &stderr, Verbose: true})
		runner := &fakeRunner{
			fn: func(_ context.Context, spec execx.Spec) (execx.Result, error) {
				if len(spec.Args) > 0 && spec.Args[0] == "install" {
					return execx.Result{
						Stdout: "installed tool with Authorization: Bearer topsecret123\n",
						Stderr: "token r2g_secretvalue456\n",
					}, nil
				}
				return execx.Result{}, nil
			},
		}

		client := New(Options{Runner: runner, Printer: printer})
		if err := client.PrepareWorkspace(context.Background(), repoRoot); err != nil {
			t.Fatalf("PrepareWorkspace returned unexpected error: %v", err)
		}

		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout in verbose mode, got %q", stdout.String())
		}
		errLog := stderr.String()
		if !strings.Contains(errLog, "mise install stdout:") || !strings.Contains(errLog, "mise install stderr:") {
			t.Fatalf("expected verbose stderr to include mise install output, got %q", errLog)
		}
		if strings.Contains(errLog, "topsecret123") || strings.Contains(errLog, "r2g_secretvalue456") {
			t.Fatalf("expected secrets to be redacted from verbose output, got %q", errLog)
		}
		if !strings.Contains(errLog, output.RedactedPlaceholder) {
			t.Fatalf("expected redaction placeholder in verbose output, got %q", errLog)
		}
	})
}

func TestPrepareWorkspace_TrustAndInstallFailures(t *testing.T) {
	repoRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoRoot, "mise.toml"), []byte("[tools]\n"), 0o644); err != nil {
		t.Fatalf("write mise.toml: %v", err)
	}

	t.Run("trust failure stops before install", func(t *testing.T) {
		runner := &fakeRunner{
			fn: func(_ context.Context, spec execx.Spec) (execx.Result, error) {
				return execx.Result{
					ExitCode: 1,
					Stderr:   "permission denied Authorization: Bearer trustsecret",
				}, errors.New("exit status 1")
			},
		}

		client := New(Options{Runner: runner})
		err := client.PrepareWorkspace(context.Background(), repoRoot)
		if !errors.Is(err, ErrMiseTrustFailed) {
			t.Fatalf("expected ErrMiseTrustFailed, got %v", err)
		}
		if len(runner.calls) != 1 {
			t.Fatalf("expected 1 call when trust fails, got %d", len(runner.calls))
		}
		var miseErr *Error
		if !errors.As(err, &miseErr) || miseErr.Code != CodeMiseTrustFailed {
			t.Fatalf("unexpected error type/code: %v", err)
		}
		if strings.Contains(miseErr.Details, "trustsecret") || !strings.Contains(miseErr.Details, output.RedactedPlaceholder) {
			t.Fatalf("expected redacted details, got %q", miseErr.Details)
		}
	})

	t.Run("install failure surfaces stdout fallback when stderr empty", func(t *testing.T) {
		runner := &fakeRunner{
			fn: func(_ context.Context, spec execx.Spec) (execx.Result, error) {
				if len(spec.Args) > 0 && spec.Args[0] == "install" {
					return execx.Result{
						ExitCode: 1,
						Stdout:   "failed downloading package password=mysecretpass",
					}, errors.New("exit status 1")
				}
				return execx.Result{}, nil
			},
		}

		client := New(Options{Runner: runner})
		err := client.PrepareWorkspace(context.Background(), repoRoot)
		if !errors.Is(err, ErrMiseInstall) {
			t.Fatalf("expected ErrMiseInstall, got %v", err)
		}
		var miseErr *Error
		if !errors.As(err, &miseErr) || miseErr.Code != CodeMiseInstall {
			t.Fatalf("unexpected error type/code: %v", err)
		}
		if !strings.Contains(miseErr.Details, "failed downloading package") {
			t.Fatalf("expected stdout fallback in details, got %q", miseErr.Details)
		}
		if strings.Contains(miseErr.Details, "mysecretpass") {
			t.Fatalf("expected password to be redacted in details, got %q", miseErr.Details)
		}
	})
}

func TestListTasks(t *testing.T) {
	repoRoot := t.TempDir()

	t.Run("parses task names from mise tasks --json", func(t *testing.T) {
		runner := &fakeRunner{
			fn: func(_ context.Context, spec execx.Spec) (execx.Result, error) {
				return execx.Result{
					Stdout: `[
  {"name": "preview", "description": "Start preview", "aliases": []},
  {"name": "status", "description": "Check status"},
  {"name": "deploy", "description": "Deploy site"},
  {"name": "preview", "description": "Duplicate ignored"}
]`,
					Stderr: "mise WARN update available\n",
				}, nil
			},
		}

		client := New(Options{Runner: runner})
		tasks, err := client.ListTasks(context.Background(), repoRoot)
		if err != nil {
			t.Fatalf("ListTasks returned error: %v", err)
		}

		want := []string{"preview", "status", "deploy"}
		if !reflect.DeepEqual(tasks, want) {
			t.Fatalf("expected tasks %v, got %v", want, tasks)
		}
		if len(runner.calls) != 1 || !reflect.DeepEqual(runner.calls[0].Args, []string{"tasks", "--json"}) || runner.calls[0].Dir != repoRoot {
			t.Fatalf("unexpected command invocation: %+v", runner.calls)
		}
	})

	t.Run("empty array returns empty slice", func(t *testing.T) {
		runner := &fakeRunner{
			fn: func(_ context.Context, _ execx.Spec) (execx.Result, error) {
				return execx.Result{Stdout: "[]\n"}, nil
			},
		}
		client := New(Options{Runner: runner})
		tasks, err := client.ListTasks(context.Background(), repoRoot)
		if err != nil {
			t.Fatalf("ListTasks returned error: %v", err)
		}
		if len(tasks) != 0 {
			t.Fatalf("expected empty tasks slice, got %v", tasks)
		}
	})

	t.Run("rejects malformed json and command failures", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			res    execx.Result
			runErr error
		}{
			{
				name:   "non-zero exit",
				res:    execx.Result{ExitCode: 1, Stderr: "mise error r2a_secret"},
				runErr: errors.New("exit status 1"),
			},
			{
				name: "non-array object",
				res:  execx.Result{Stdout: `{"name":"preview"}`},
			},
			{
				name: "trailing garbage",
				res:  execx.Result{Stdout: `[{"name":"preview"}] stray`},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				runner := &fakeRunner{
					fn: func(_ context.Context, _ execx.Spec) (execx.Result, error) {
						return tc.res, tc.runErr
					},
				}
				client := New(Options{Runner: runner})
				_, err := client.ListTasks(context.Background(), repoRoot)
				if !errors.Is(err, ErrMiseTasksFailed) {
					t.Fatalf("expected ErrMiseTasksFailed, got %v", err)
				}
				if strings.Contains(err.Error(), "r2a_secret") {
					t.Fatalf("expected secret to be redacted in %q", err.Error())
				}
			})
		}
	})
}

func TestCheckDeployTask(t *testing.T) {
	root := t.TempDir()
	listing := func(dir string) string {
		return fmt.Sprintf(`[{"name":"deploy","source":%q}]`, filepath.Join(dir, "mise.toml"))
	}
	for _, tc := range []struct {
		name, stdout string
		runErr, want error
	}{
		{"root", listing(root), nil, nil},
		{"absent", "[]", nil, ErrDeployTaskMissing},
		{"inherited", listing(filepath.Dir(root)), nil, ErrDeployTaskMissing},
		{"failed", "", errors.New("listing failed"), ErrMiseTasksFailed},
		{"malformed", "[", nil, ErrMiseTasksFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{fn: func(context.Context, execx.Spec) (execx.Result, error) {
				return execx.Result{Stdout: tc.stdout}, tc.runErr
			}}
			err := New(Options{Runner: runner}).CheckDeployTask(t.Context(), root)
			if !errors.Is(err, tc.want) || errors.Is(err, ErrDeployTaskMissing) != (tc.want == ErrDeployTaskMissing) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			var taskErr *Error
			if err != nil && (!errors.Is(err, ErrMiseTasksFailed) || !errors.As(err, &taskErr) || taskErr.Code != CodeMiseTasksFailed) {
				t.Fatalf("lost task failure code or sentinel: %#v", err)
			}
		})
	}
}

func TestRunPreview_ValidJSONIgnoresStderr(t *testing.T) {
	repoRoot := t.TempDir()
	runner := &fakeRunner{
		fn: func(_ context.Context, spec execx.Spec) (execx.Result, error) {
			return execx.Result{
				Stdout: "{\"url\": \"http://127.0.0.1:4000\"}\n",
				Stderr: "Building site...\nJigyll server ready on 127.0.0.1:4000\n",
			}, nil
		},
	}

	client := New(Options{Runner: runner})
	res, err := client.RunPreview(context.Background(), repoRoot, 10*time.Second)
	if err != nil {
		t.Fatalf("RunPreview returned unexpected error: %v", err)
	}
	if res.URL != "http://127.0.0.1:4000" {
		t.Fatalf("expected url http://127.0.0.1:4000, got %q", res.URL)
	}

	if len(runner.calls) != 1 {
		t.Fatalf("expected 1 call, got %d", len(runner.calls))
	}
	wantArgs := []string{"run", "--quiet", "--output", "interleave", "preview"}
	if !reflect.DeepEqual(runner.calls[0].Args, wantArgs) {
		t.Fatalf("expected args %v, got %v", wantArgs, runner.calls[0].Args)
	}
	if runner.calls[0].Dir != repoRoot {
		t.Fatalf("expected Dir=%q, got %q", repoRoot, runner.calls[0].Dir)
	}
}

func TestRunPreview_HTTPSWithExtraFields(t *testing.T) {
	repoRoot := t.TempDir()
	runner := &fakeRunner{
		fn: func(_ context.Context, _ execx.Spec) (execx.Result, error) {
			return execx.Result{
				Stdout: `{"url": "https://localhost:4443/preview", "pid": 12345}`,
			}, nil
		},
	}

	client := New(Options{Runner: runner})
	res, err := client.RunPreview(context.Background(), repoRoot, 5*time.Second)
	if err != nil {
		t.Fatalf("RunPreview returned unexpected error: %v", err)
	}
	if res.URL != "https://localhost:4443/preview" {
		t.Fatalf("unexpected URL %q", res.URL)
	}
}

func TestRunPreview_Failures(t *testing.T) {
	repoRoot := t.TempDir()

	cases := []struct {
		name           string
		res            execx.Result
		runErr         error
		wantInDetails  string
		forbidInOutput string
	}{
		{
			name: "non-zero exit surfaces redacted stderr",
			res: execx.Result{
				ExitCode: 1,
				Stdout:   "ignored stdout",
				Stderr:   "jigyll failed: Authorization: Bearer supersecret999 and r2g_tok123",
			},
			runErr:         errors.New("exit status 1"),
			wantInDetails:  "jigyll failed",
			forbidInOutput: "supersecret999",
		},
		{
			name: "non-zero exit falls back to stdout when stderr empty",
			res: execx.Result{
				ExitCode: 1,
				Stdout:   "fatal preview error DASH_API_TOKEN=secret_dash_val",
			},
			runErr:         errors.New("exit status 1"),
			wantInDetails:  "fatal preview error",
			forbidInOutput: "secret_dash_val",
		},
		{
			name: "stray build noise before JSON on stdout",
			res: execx.Result{
				Stdout: "Building site...\n{\"url\":\"http://127.0.0.1:4000\"}\n",
				Stderr: "",
			},
			wantInDetails: "Building site...",
		},
		{
			name: "stray noise after JSON on stdout",
			res: execx.Result{
				Stdout: "{\"url\":\"http://127.0.0.1:4000\"}\nextra noise\n",
				Stderr: "build stderr hint",
			},
			wantInDetails: "build stderr hint",
		},
		{
			name: "empty stdout",
			res: execx.Result{
				Stdout: "   \n",
				Stderr: "nothing printed",
			},
			wantInDetails: "nothing printed",
		},
		{
			name: "json array instead of object",
			res: execx.Result{
				Stdout: `["http://127.0.0.1:4000"]`,
			},
			wantInDetails: "JSON object",
		},
		{
			name: "missing url field",
			res: execx.Result{
				Stdout: `{}`,
			},
			wantInDetails: "invalid URL",
		},
		{
			name: "unsupported scheme ftp",
			res: execx.Result{
				Stdout: `{"url": "ftp://127.0.0.1:4000"}`,
			},
			wantInDetails: "http or https",
		},
		{
			name: "unsupported scheme javascript",
			res: execx.Result{
				Stdout: `{"url": "javascript:alert(1)"}`,
			},
			wantInDetails: "http or https",
		},
		{
			name: "missing host",
			res: execx.Result{
				Stdout: `{"url": "http://:4000"}`,
			},
			wantInDetails: "missing a host",
		},
		{
			name: "invalid port",
			res: execx.Result{
				Stdout: `{"url": "http://127.0.0.1:99999"}`,
			},
			wantInDetails: "invalid port",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{
				fn: func(_ context.Context, _ execx.Spec) (execx.Result, error) {
					return tc.res, tc.runErr
				},
			}
			client := New(Options{Runner: runner})
			_, err := client.RunPreview(context.Background(), repoRoot, 5*time.Second)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !errors.Is(err, ErrPreviewFailed) {
				t.Fatalf("expected ErrPreviewFailed, got %v", err)
			}
			var miseErr *Error
			if !errors.As(err, &miseErr) {
				t.Fatalf("expected *misex.Error, got %T", err)
			}
			if miseErr.Code != CodePreviewFailed {
				t.Fatalf("expected code %q, got %q", CodePreviewFailed, miseErr.Code)
			}
			if tc.wantInDetails != "" && !strings.Contains(miseErr.Details, tc.wantInDetails) {
				t.Fatalf("expected details to contain %q, got %q", tc.wantInDetails, miseErr.Details)
			}
			if tc.forbidInOutput != "" && (strings.Contains(miseErr.Details, tc.forbidInOutput) || strings.Contains(miseErr.Error(), tc.forbidInOutput)) {
				t.Fatalf("expected secret %q to be redacted, got details=%q", tc.forbidInOutput, miseErr.Details)
			}
		})
	}
}

func TestRunPreview_Timeout(t *testing.T) {
	repoRoot := t.TempDir()
	runner := &fakeRunner{
		fn: func(ctx context.Context, _ execx.Spec) (execx.Result, error) {
			<-ctx.Done()
			return execx.Result{ExitCode: -1, Stderr: "waiting for server..."}, ctx.Err()
		},
	}

	client := New(Options{Runner: runner})
	_, err := client.RunPreview(context.Background(), repoRoot, 25*time.Millisecond)
	if !errors.Is(err, ErrPreviewFailed) {
		t.Fatalf("expected ErrPreviewFailed, got %v", err)
	}
	var miseErr *Error
	if !errors.As(err, &miseErr) || miseErr.Code != CodePreviewFailed {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(miseErr.Details, "timed out") || !strings.Contains(miseErr.Details, "waiting for server...") {
		t.Fatalf("expected timeout and stderr in details, got %q", miseErr.Details)
	}
}

func TestRunLocalStatus_ValidPayloads(t *testing.T) {
	repoRoot := t.TempDir()

	t.Run("running local preview", func(t *testing.T) {
		runner := &fakeRunner{
			fn: func(_ context.Context, _ execx.Spec) (execx.Result, error) {
				return execx.Result{
					Stdout: `{"running": true, "url": "http://127.0.0.1:4000"}` + "\n",
					Stderr: "checking jigyll status...\n",
				}, nil
			},
		}

		client := New(Options{Runner: runner})
		got, err := client.RunLocalStatus(context.Background(), repoRoot, 10*time.Second)
		if err != nil {
			t.Fatalf("RunLocalStatus returned error: %v", err)
		}

		wantArgs := []string{"run", "--quiet", "--output", "interleave", "local-status"}
		if len(runner.calls) != 1 || !reflect.DeepEqual(runner.calls[0].Args, wantArgs) || runner.calls[0].Dir != repoRoot {
			t.Fatalf("unexpected invocation: %+v", runner.calls)
		}
		if !got.Running || got.URL != "http://127.0.0.1:4000" {
			t.Fatalf("unexpected LocalPreviewStatus: %+v", got)
		}
	})

	t.Run("stopped local preview", func(t *testing.T) {
		runner := &fakeRunner{
			fn: func(_ context.Context, _ execx.Spec) (execx.Result, error) {
				return execx.Result{Stdout: `{"running": false}`}, nil
			},
		}

		client := New(Options{Runner: runner})
		got, err := client.RunLocalStatus(context.Background(), repoRoot, 10*time.Second)
		if err != nil {
			t.Fatalf("RunLocalStatus returned error: %v", err)
		}
		if got.Running || got.URL != "" {
			t.Fatalf("unexpected LocalPreviewStatus: %+v", got)
		}
	})
}

func TestRunLocalStatus_Failures(t *testing.T) {
	repoRoot := t.TempDir()

	cases := []struct {
		name           string
		res            execx.Result
		runErr         error
		wantInDetails  string
		forbidInOutput string
	}{
		{
			name: "non-zero exit with redacted stderr",
			res: execx.Result{
				ExitCode: 1,
				Stderr:   "status script crashed r2d_secret987",
			},
			runErr:         errors.New("exit status 1"),
			wantInDetails:  "status script crashed",
			forbidInOutput: "r2d_secret987",
		},
		{
			name: "non-zero exit falls back to stdout",
			res: execx.Result{
				ExitCode: 1,
				Stdout:   "status failed stdout password=topsecret",
			},
			runErr:         errors.New("exit status 1"),
			wantInDetails:  "status failed stdout",
			forbidInOutput: "topsecret",
		},
		{
			name: "malformed json",
			res: execx.Result{
				Stdout: "not json at all",
				Stderr: "script warning",
			},
			wantInDetails: "script warning",
		},
		{
			name: "missing running boolean",
			res: execx.Result{
				Stdout: `{"url": "http://127.0.0.1:4000"}`,
			},
			wantInDetails: "running boolean",
		},
		{
			name: "invalid url",
			res: execx.Result{
				Stdout: `{"running": true, "url": "ftp://127.0.0.1:4000"}`,
			},
			wantInDetails: "invalid url",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{
				fn: func(_ context.Context, _ execx.Spec) (execx.Result, error) {
					return tc.res, tc.runErr
				},
			}
			client := New(Options{Runner: runner})
			_, err := client.RunLocalStatus(context.Background(), repoRoot, 5*time.Second)
			if !errors.Is(err, ErrStatusFailed) {
				t.Fatalf("expected ErrStatusFailed, got %v", err)
			}
			var miseErr *Error
			if !errors.As(err, &miseErr) || miseErr.Code != CodeStatusFailed {
				t.Fatalf("unexpected error type/code: %v", err)
			}
			if tc.wantInDetails != "" && !strings.Contains(miseErr.Details, tc.wantInDetails) {
				t.Fatalf("expected details to contain %q, got %q", tc.wantInDetails, miseErr.Details)
			}
			if tc.forbidInOutput != "" && strings.Contains(miseErr.Details, tc.forbidInOutput) {
				t.Fatalf("expected secret %q to be redacted, got %q", tc.forbidInOutput, miseErr.Details)
			}
		})
	}
}

func TestRunRemoteStatus_ValidPayloads(t *testing.T) {
	repoRoot := t.TempDir()

	t.Run("shared_preview and live_website populated", func(t *testing.T) {
		payload := `{
			"shared_preview": {
				"branch": "preview",
				"url": "https://expfly-preview.r2ware.app",
				"deployed": true,
				"state": "ready",
				"deployed_at": "2026-12-10T15:30:00Z"
			},
			"live_website": {
				"branch": "main",
				"url": "https://expfly.com",
				"deployed": true,
				"state": "ready",
				"deployed_at": "2026-12-09T18:10:00Z"
			}
		}`
		runner := &fakeRunner{
			fn: func(_ context.Context, _ execx.Spec) (execx.Result, error) {
				return execx.Result{Stdout: payload + "\n", Stderr: "checking dash API...\n"}, nil
			},
		}

		client := New(Options{Runner: runner})
		got, err := client.RunRemoteStatus(context.Background(), repoRoot, 10*time.Second)
		if err != nil {
			t.Fatalf("RunRemoteStatus returned error: %v", err)
		}

		wantArgs := []string{"run", "--quiet", "--output", "interleave", "remote-status"}
		if len(runner.calls) != 1 || !reflect.DeepEqual(runner.calls[0].Args, wantArgs) || runner.calls[0].Dir != repoRoot {
			t.Fatalf("unexpected invocation: %+v", runner.calls)
		}
		if got.SharedPreview == nil || got.SharedPreview.Branch != "preview" || got.SharedPreview.URL != "https://expfly-preview.r2ware.app" || got.SharedPreview.Deployed == nil || !*got.SharedPreview.Deployed || got.SharedPreview.State != "ready" || got.SharedPreview.DeployedAt != "2026-12-10T15:30:00Z" {
			t.Fatalf("unexpected SharedPreview: %+v", got.SharedPreview)
		}
		if got.LiveWebsite == nil || got.LiveWebsite.Branch != "main" || got.LiveWebsite.URL != "https://expfly.com" || got.LiveWebsite.Deployed == nil || !*got.LiveWebsite.Deployed || got.LiveWebsite.State != "ready" || got.LiveWebsite.DeployedAt != "2026-12-09T18:10:00Z" {
			t.Fatalf("unexpected LiveWebsite: %+v", got.LiveWebsite)
		}
	})

	t.Run("nullable remote environments", func(t *testing.T) {
		payload := `{"shared_preview": null, "live_website": null}`
		runner := &fakeRunner{
			fn: func(_ context.Context, _ execx.Spec) (execx.Result, error) {
				return execx.Result{Stdout: payload}, nil
			},
		}
		client := New(Options{Runner: runner})
		got, err := client.RunRemoteStatus(context.Background(), repoRoot, 10*time.Second)
		if err != nil {
			t.Fatalf("RunRemoteStatus returned error: %v", err)
		}
		if got.SharedPreview != nil || got.LiveWebsite != nil {
			t.Fatalf("expected nil remote environments, got shared=%+v live=%+v", got.SharedPreview, got.LiveWebsite)
		}
	})

	t.Run("not deployed with null url and deployed_at", func(t *testing.T) {
		payload := `{"shared_preview": {"branch": "preview", "deployed": false, "state": "not_deployed", "deployed_at": null, "url": null}}`
		runner := &fakeRunner{
			fn: func(_ context.Context, _ execx.Spec) (execx.Result, error) {
				return execx.Result{Stdout: payload}, nil
			},
		}
		client := New(Options{Runner: runner})
		got, err := client.RunRemoteStatus(context.Background(), repoRoot, 10*time.Second)
		if err != nil {
			t.Fatalf("RunRemoteStatus returned error: %v", err)
		}
		if got.SharedPreview == nil || got.SharedPreview.Deployed == nil || *got.SharedPreview.Deployed || got.SharedPreview.DeployedAt != "" || got.SharedPreview.URL != "" {
			t.Fatalf("unexpected SharedPreview: %+v", got.SharedPreview)
		}
		if got.LiveWebsite != nil {
			t.Fatalf("expected nil LiveWebsite, got %+v", got.LiveWebsite)
		}
	})
}

func TestRunRemoteStatus_Failures(t *testing.T) {
	repoRoot := t.TempDir()

	cases := []struct {
		name           string
		res            execx.Result
		runErr         error
		wantInDetails  string
		forbidInOutput string
	}{
		{
			name: "non-zero exit with redacted stderr",
			res: execx.Result{
				ExitCode: 1,
				Stderr:   "takeoff crashed gitat_secret987",
			},
			runErr:         errors.New("exit status 1"),
			wantInDetails:  "takeoff crashed",
			forbidInOutput: "gitat_secret987",
		},
		{
			name: "malformed json",
			res: execx.Result{
				Stdout: "not json at all",
				Stderr: "script warning",
			},
			wantInDetails: "script warning",
		},
		{
			name: "missing shared_preview and live_website keys",
			res: execx.Result{
				Stdout: `{"running": true}`,
			},
			wantInDetails: "shared_preview or live_website",
		},
		{
			name: "invalid shared_preview type",
			res: execx.Result{
				Stdout: `{"shared_preview": "bad"}`,
			},
			wantInDetails: "malformed status JSON",
		},
		{
			name: "invalid live_website url",
			res: execx.Result{
				Stdout: `{"live_website": {"branch": "main", "url": "ftp://example.com", "deployed": true}}`,
			},
			wantInDetails: "live_website.url",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{
				fn: func(_ context.Context, _ execx.Spec) (execx.Result, error) {
					return tc.res, tc.runErr
				},
			}
			client := New(Options{Runner: runner})
			_, err := client.RunRemoteStatus(context.Background(), repoRoot, 5*time.Second)
			if !errors.Is(err, ErrStatusFailed) {
				t.Fatalf("expected ErrStatusFailed, got %v", err)
			}
			var miseErr *Error
			if !errors.As(err, &miseErr) || miseErr.Code != CodeStatusFailed {
				t.Fatalf("unexpected error type/code: %v", err)
			}
			if tc.wantInDetails != "" && !strings.Contains(miseErr.Details, tc.wantInDetails) {
				t.Fatalf("expected details to contain %q, got %q", tc.wantInDetails, miseErr.Details)
			}
			if tc.forbidInOutput != "" && strings.Contains(miseErr.Details, tc.forbidInOutput) {
				t.Fatalf("expected secret %q to be redacted, got %q", tc.forbidInOutput, miseErr.Details)
			}
		})
	}
}

func TestIntegration_OSRunnerWithStubMise(t *testing.T) {
	binDir := t.TempDir()
	repoRoot := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "mise.log")

	if err := os.WriteFile(filepath.Join(repoRoot, "mise.toml"), []byte("[tasks.preview]\n"), 0o644); err != nil {
		t.Fatalf("write mise.toml: %v", err)
	}

	stubPath := filepath.Join(binDir, "mise")
	script := fmt.Sprintf(`#!/bin/sh
echo "PWD=$(pwd) ARGS=$*" >> %q
case "$1" in
  trust)
    echo "trusted $2" >&2
    exit 0
    ;;
  install)
    echo "installing tools" >&2
    exit 0
    ;;
  tasks)
    echo '[{"name":"preview"},{"name":"local-status"},{"name":"remote-status"},{"name":"deploy"}]'
    exit 0
    ;;
  run)
    task="$5"
    case "$task" in
      preview)
        if [ "$STUB_MODE" = "timeout" ]; then
          echo "starting slowly" >&2
          exec sleep 5
        fi
        if [ "$STUB_MODE" = "fail" ]; then
          echo "preview crash Authorization: Bearer leak_me_123" >&2
          exit 2
        fi
        echo "jigyll building..." >&2
        echo '{"url":"http://127.0.0.1:4123"}'
        exit 0
        ;;
      local-status)
        echo "querying local status..." >&2
        echo '{"running":true,"url":"http://127.0.0.1:4123"}'
        exit 0
        ;;
      remote-status)
        echo "querying remote status..." >&2
        echo '{"shared_preview":null,"live_website":{"branch":"main","url":"https://example.com","deployed":true,"state":"ready"}}'
        exit 0
        ;;
    esac
    ;;
esac
echo "unexpected invocation: $*" >&2
exit 1
`, logFile)

	if err := os.WriteFile(stubPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write stub mise: %v", err)
	}

	baseEnv := execx.MergeEnv(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	client := New(Options{
		Runner:   execx.NewOSRunner(baseEnv),
		MisePath: stubPath,
		Env:      baseEnv,
	})

	if err := client.PrepareWorkspace(context.Background(), repoRoot); err != nil {
		t.Fatalf("PrepareWorkspace failed: %v", err)
	}

	tasks, err := client.ListTasks(context.Background(), repoRoot)
	if err != nil {
		t.Fatalf("ListTasks failed: %v", err)
	}
	if !reflect.DeepEqual(tasks, []string{"preview", "local-status", "remote-status", "deploy"}) {
		t.Fatalf("unexpected tasks: %v", tasks)
	}

	preview, err := client.RunPreview(context.Background(), repoRoot, 5*time.Second)
	if err != nil {
		t.Fatalf("RunPreview failed: %v", err)
	}
	if preview.URL != "http://127.0.0.1:4123" {
		t.Fatalf("unexpected preview URL: %q", preview.URL)
	}

	localStatus, err := client.RunLocalStatus(context.Background(), repoRoot, 5*time.Second)
	if err != nil {
		t.Fatalf("RunLocalStatus failed: %v", err)
	}
	if !localStatus.Running || localStatus.URL != "http://127.0.0.1:4123" {
		t.Fatalf("unexpected local status: %+v", localStatus)
	}

	remoteStatus, err := client.RunRemoteStatus(context.Background(), repoRoot, 5*time.Second)
	if err != nil {
		t.Fatalf("RunRemoteStatus failed: %v", err)
	}
	if remoteStatus.SharedPreview != nil || remoteStatus.LiveWebsite == nil || remoteStatus.LiveWebsite.URL != "https://example.com" {
		t.Fatalf("unexpected remote status: %+v", remoteStatus)
	}

	// Failure mode with secret redaction.
	failEnv := execx.MergeEnv(baseEnv, "STUB_MODE=fail")
	failClient := New(Options{
		Runner:   execx.NewOSRunner(failEnv),
		MisePath: stubPath,
		Env:      failEnv,
	})
	_, err = failClient.RunPreview(context.Background(), repoRoot, 5*time.Second)
	if !errors.Is(err, ErrPreviewFailed) {
		t.Fatalf("expected ErrPreviewFailed, got %v", err)
	}
	if strings.Contains(err.Error(), "leak_me_123") {
		t.Fatalf("expected secret redaction, got %q", err.Error())
	}

	// Real subprocess timeout cancellation.
	timeoutEnv := execx.MergeEnv(baseEnv, "STUB_MODE=timeout")
	timeoutClient := New(Options{
		Runner:   execx.NewOSRunner(timeoutEnv),
		MisePath: stubPath,
		Env:      timeoutEnv,
	})
	_, err = timeoutClient.RunPreview(context.Background(), repoRoot, 100*time.Millisecond)
	if !errors.Is(err, ErrPreviewFailed) {
		t.Fatalf("expected ErrPreviewFailed on timeout, got %v", err)
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout diagnostic, got %q", err.Error())
	}

	logBytes, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	wantTrustLine := fmt.Sprintf("ARGS=trust %s", filepath.Join(repoRoot, "mise.toml"))
	if !strings.Contains(string(logBytes), wantTrustLine) {
		t.Fatalf("expected log to contain %q, got:\n%s", wantTrustLine, string(logBytes))
	}
}

func TestIntegration_RealMiseIsolated(t *testing.T) {
	miseBin, err := exec.LookPath("mise")
	if err != nil {
		t.Skip("mise not available on PATH")
	}

	homeDir := t.TempDir()
	repoRoot := t.TempDir()

	miseTOML := `[tasks.preview]
run = '''
echo "starting preview on stderr" >&2
printf '{"url":"http://127.0.0.1:4567"}\n'
'''

[tasks.local-status]
run = '''
echo "inspecting local status on stderr" >&2
printf '{"running":true,"url":"http://127.0.0.1:4567"}\n'
'''

[tasks.remote-status]
run = '''
echo "inspecting remote status on stderr" >&2
printf '{"shared_preview":null,"live_website":null}\n'
'''

[tasks.deploy]
run = '''
test -n "$PFLY_REVISION"
printf '{"branch":"%s","environment":"%s","url":"https://site.test"}\n' "$PFLY_BRANCH" "$PFLY_ENVIRONMENT"
'''
`
	if err := os.WriteFile(filepath.Join(repoRoot, "mise.toml"), []byte(miseTOML), 0o644); err != nil {
		t.Fatalf("write mise.toml: %v", err)
	}

	isolatedEnv := execx.MergeEnv(os.Environ(),
		"HOME="+homeDir,
		"XDG_CONFIG_HOME="+filepath.Join(homeDir, ".config"),
		"XDG_DATA_HOME="+filepath.Join(homeDir, ".local", "share"),
		"XDG_STATE_HOME="+filepath.Join(homeDir, ".local", "state"),
		"XDG_CACHE_HOME="+filepath.Join(homeDir, ".cache"),
		"MISE_DATA_DIR="+filepath.Join(homeDir, ".local", "share", "mise"),
		"MISE_STATE_DIR="+filepath.Join(homeDir, ".local", "state", "mise"),
		"MISE_CACHE_DIR="+filepath.Join(homeDir, ".cache", "mise"),
		"MISE_CONFIG_DIR="+filepath.Join(homeDir, ".config", "mise"),
		"MISE_GLOBAL_CONFIG_FILE="+filepath.Join(homeDir, ".config", "mise", "config.toml"),
		"MISE_TRUSTED_CONFIG_PATHS=",
	)

	client := New(Options{
		Runner:   execx.NewOSRunner(isolatedEnv),
		MisePath: miseBin,
		Env:      isolatedEnv,
	})

	ctx := context.Background()
	if err := client.PrepareWorkspace(ctx, repoRoot); err != nil {
		t.Fatalf("PrepareWorkspace against real mise failed: %v", err)
	}

	tasks, err := client.ListTasks(ctx, repoRoot)
	if err != nil {
		t.Fatalf("ListTasks against real mise failed: %v", err)
	}
	taskSet := make(map[string]bool, len(tasks))
	for _, name := range tasks {
		taskSet[name] = true
	}
	for _, required := range []string{"preview", "local-status", "remote-status", "deploy"} {
		if !taskSet[required] {
			t.Fatalf("expected task %q in %v", required, tasks)
		}
	}

	preview, err := client.RunPreview(ctx, repoRoot, 15*time.Second)
	if err != nil {
		t.Fatalf("RunPreview against real mise failed: %v", err)
	}
	if preview.URL != "http://127.0.0.1:4567" {
		t.Fatalf("unexpected preview URL: %q", preview.URL)
	}

	localStatus, err := client.RunLocalStatus(ctx, repoRoot, 15*time.Second)
	if err != nil {
		t.Fatalf("RunLocalStatus against real mise failed: %v", err)
	}
	if !localStatus.Running || localStatus.URL != "http://127.0.0.1:4567" {
		t.Fatalf("unexpected local status result: %+v", localStatus)
	}

	remoteStatus, err := client.RunRemoteStatus(ctx, repoRoot, 15*time.Second)
	if err != nil {
		t.Fatalf("RunRemoteStatus against real mise failed: %v", err)
	}
	if remoteStatus.SharedPreview != nil || remoteStatus.LiveWebsite != nil {
		t.Fatalf("expected nil remote environments, got %+v", remoteStatus)
	}

	opts := deployOptions()
	opts.Branch, opts.Environment = "main", "live"
	deployed, err := client.RunDeploy(ctx, repoRoot, opts)
	if err != nil || deployed.URL != "https://site.test" || deployed.Environment != "live" {
		t.Fatalf("RunDeploy against real mise returned %+v, %v", deployed, err)
	}
}

func TestRemoteStatusPreservesWarningsAndUnknownDeployment(t *testing.T) {
	for _, tc := range []struct {
		name     string
		live     string
		stderr   string
		degraded bool
	}{
		{"unavailable", "null", "warning: remote status unavailable: private-value gitat_secret", true},
		{"missing preview only", `{"branch":"main","deployed":false,"state":"not_deployed"}`, "", false},
		{"missing deployed", `{"branch":"main","state":"ready"}`, "", true},
		{"degraded", `{"branch":"main","deployed":false,"state":"degraded"}`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{fn: func(context.Context, execx.Spec) (execx.Result, error) {
				return execx.Result{Stdout: `{"shared_preview":null,"live_website":` + tc.live + "}", Stderr: "inspecting...\n" + tc.stderr}, nil
			}}
			client := New(Options{Runner: runner, Env: []string{"DASH_API_TOKEN=private-value"}})
			got, err := client.RunRemoteStatus(t.Context(), t.TempDir(), DefaultTaskTimeout)
			if err != nil || got.SharedPreview != nil || got.LiveWebsite.Degraded() != tc.degraded {
				t.Fatalf("status %+v, %v", got, err)
			}
			if tc.live == "null" {
				if got.LiveWebsite != nil || !reflect.DeepEqual(got.Warnings, []string{"warning: remote status unavailable: [REDACTED] [REDACTED]"}) {
					t.Fatalf("unexpected unavailable status %+v", got)
				}
				return
			}
			live := got.LiveWebsite
			if len(got.Warnings) > 0 || live == nil || (live.Deployed != nil) != strings.Contains(tc.live, `"deployed"`) ||
				live.Deployed != nil && *live.Deployed {
				t.Fatalf("unexpected live status %+v, warnings %v", live, got.Warnings)
			}
		})
	}
}
