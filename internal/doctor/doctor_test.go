package doctor

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

type stubGit struct {
	root    string
	err     error
	calls   []string
	remote  string
	branch  string
	missing bool
}

func (s *stubGit) RepoRoot(_ context.Context, dir string) (string, error) {
	s.calls = append(s.calls, dir)
	if s.err != nil {
		return "", s.err
	}
	return s.root, nil
}

func (s *stubGit) RemoteHeadFor(ctx context.Context, dir, remote, branch string) (string, bool, error) {
	s.remote, s.branch = remote, branch
	if s.missing {
		return "", false, nil
	}
	return strings.Repeat("a", 40), true, nil
}

func (s *stubGit) SnapshotWithContract(_ context.Context, _, _ string) (gitx.Snapshot, error) {
	return gitx.Snapshot{Branch: "design", Remote: gitx.DefaultRemote}, nil
}

func TestCheckRemoteBranchNamesFallback(t *testing.T) {
	g := &stubGit{}
	d := New(Options{Git: g})
	check := d.checkRemoteBranch(t.Context(), ".", gitx.FallbackRemote, "feature/new-header", time.Second)
	if !check.Passed || g.remote != "pfly" || g.branch != "feature/new-header" || !strings.Contains(check.Message, "on pfly") {
		t.Fatalf("unexpected remote %q or result %+v", g.remote, check)
	}
	g.missing = true
	check = d.checkRemoteBranch(t.Context(), ".", gitx.FallbackRemote, "placeholder", time.Second)
	if check.Passed || !strings.Contains(check.Message, "placeholder is missing on pfly") || !strings.Contains(check.Hint, "git push pfly HEAD") {
		t.Fatalf("unexpected missing-branch guidance: %+v", check)
	}
	g.remote = ""
	check = d.checkRemoteBranch(t.Context(), ".", gitx.FallbackRemote, "", time.Second)
	if !check.Passed || g.remote != "" || !strings.Contains(check.Message, "Detached HEAD") {
		t.Fatalf("unexpected detached probe: %+v", check)
	}
}

type stubMise struct {
	checkErr       error
	prepareErr     error
	tasks          []string
	previewRes     misex.PreviewResult
	previewErr     error
	localStatusRes misex.LocalPreviewStatus
	localStatusErr error
	remoteRes      misex.RemoteStatusResult
	remoteErr      error
	callSequence   []string
}

func (s *stubMise) CheckRootMiseTOML(repoRoot string) (string, error) {
	s.callSequence = append(s.callSequence, "check_toml:"+repoRoot)
	if s.checkErr != nil {
		return "", s.checkErr
	}
	return repoRoot + "/mise.toml", nil
}

func (s *stubMise) PrepareWorkspace(_ context.Context, repoRoot string) error {
	s.callSequence = append(s.callSequence, "prepare:"+repoRoot)
	return s.prepareErr
}

func (s *stubMise) RunPreview(_ context.Context, repoRoot string, _ time.Duration) (misex.PreviewResult, error) {
	s.callSequence = append(s.callSequence, "run_preview:"+repoRoot)
	if s.previewErr != nil {
		return misex.PreviewResult{}, s.previewErr
	}
	return s.previewRes, nil
}

func (s *stubMise) RunLocalStatus(_ context.Context, repoRoot string, _ time.Duration) (misex.LocalPreviewStatus, error) {
	s.callSequence = append(s.callSequence, "run_local_status:"+repoRoot)
	if s.localStatusErr != nil {
		return misex.LocalPreviewStatus{}, s.localStatusErr
	}
	return s.localStatusRes, nil
}

func (s *stubMise) remoteStatus(_ context.Context, repoRoot string, snapshot gitx.Snapshot, contract misex.Contract, _ time.Duration) (misex.RemoteStatusResult, error) {
	if snapshot.Branch != "design" || contract.Fingerprint == "" {
		return misex.RemoteStatusResult{}, errors.New("missing original snapshot or contract")
	}
	s.callSequence = append(s.callSequence, "run_remote_status:"+repoRoot)
	if s.remoteErr != nil {
		return misex.RemoteStatusResult{}, s.remoteErr
	}
	return s.remoteRes, nil
}

func testDoctor(t *testing.T, opts Options) *Doctor {
	t.Helper()
	g := opts.Git.(*stubGit)
	m := opts.Mise.(*stubMise)
	g.root = t.TempDir()
	config := "[tasks]\n"
	for _, task := range m.tasks {
		config += task + " = 'true'\n"
	}
	if err := os.WriteFile(filepath.Join(g.root, "mise.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	opts.RemoteStatus = m.remoteStatus
	return New(opts)
}

func TestDoctorRun_AllChecksPassWithRealHTTPServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	deployed := true
	gitStub := &stubGit{}
	miseStub := &stubMise{
		tasks:          []string{"preview", "local-status", "remote-status", "deploy"},
		previewRes:     misex.PreviewResult{URL: srv.URL},
		localStatusRes: misex.LocalPreviewStatus{Running: true, URL: srv.URL},
		remoteRes: misex.RemoteStatusResult{
			LiveWebsite: &misex.RemoteEnvironmentStatus{
				Branch:   "main",
				URL:      "https://example.com",
				Deployed: &deployed,
				State:    "ready",
			},
		},
	}

	doc := testDoctor(t, Options{
		Git:  gitStub,
		Mise: miseStub,
	})

	report := doc.Run(context.Background(), "/tmp/site/sub", 5*time.Second)
	if !report.OK {
		t.Fatalf("expected OK=true, got report: %+v", report)
	}
	if report.RepoRoot != gitStub.root {
		t.Fatalf("RepoRoot = %q, want %q", report.RepoRoot, gitStub.root)
	}
	if report.LocalPreviewURL != srv.URL {
		t.Fatalf("LocalPreviewURL = %q, want %q", report.LocalPreviewURL, srv.URL)
	}

	wantOrder := []string{
		CheckGitRepo,
		CheckRemoteBranch,
		CheckMiseTOML,
		CheckRequiredTasks,
		CheckMiseInstall,
		CheckTaskPreview,
		CheckTaskLocalStatus,
		CheckTaskRemoteStatus,
	}
	if len(report.Checks) != len(wantOrder) {
		t.Fatalf("len(Checks) = %d, want %d: %+v", len(report.Checks), len(wantOrder), report.Checks)
	}
	for i, wantName := range wantOrder {
		c := report.Checks[i]
		if c.Name != wantName {
			t.Errorf("check[%d].Name = %q, want %q", i, c.Name, wantName)
		}
		if !c.Passed {
			t.Errorf("check %q failed unexpectedly: %+v", c.Name, c)
		}
		if c.Hint != "" {
			t.Errorf("passing check %q should not have hint: %q", c.Name, c.Hint)
		}
	}

	wantCalls := []string{
		"check_toml:" + gitStub.root,
		"prepare:" + gitStub.root,
		"run_preview:" + gitStub.root,
		"run_local_status:" + gitStub.root,
		"run_remote_status:" + gitStub.root,
	}
	if strings.Join(miseStub.callSequence, ",") != strings.Join(wantCalls, ",") {
		t.Fatalf("mise calls = %v, want %v", miseStub.callSequence, wantCalls)
	}
}

func TestDoctorRun_PrerequisiteFailuresStopCascading(t *testing.T) {
	t.Run("git_repo failure stops immediately", func(t *testing.T) {
		miseStub := &stubMise{}
		doc := testDoctor(t, Options{
			Git:  &stubGit{err: errors.New("not a git repository")},
			Mise: miseStub,
		})

		report := doc.Run(context.Background(), "/tmp/not-a-repo", 5*time.Second)
		if report.OK {
			t.Fatal("expected OK=false")
		}
		if len(report.Checks) != 1 || report.Checks[0].Name != CheckGitRepo || report.Checks[0].Passed {
			t.Fatalf("unexpected checks: %+v", report.Checks)
		}
		if report.Checks[0].Hint == "" {
			t.Error("expected hint for git_repo failure")
		}
		if len(miseStub.callSequence) != 0 {
			t.Fatalf("expected no mise calls after git_repo failure, got %v", miseStub.callSequence)
		}
	})

	t.Run("mise_toml failure stops before install", func(t *testing.T) {
		miseStub := &stubMise{checkErr: misex.ErrMissingMiseTOML}
		doc := testDoctor(t, Options{
			Git:  &stubGit{},
			Mise: miseStub,
		})

		report := doc.Run(context.Background(), "/tmp/site", 5*time.Second)
		if report.OK {
			t.Fatal("expected OK=false")
		}
		if len(report.Checks) != 3 {
			t.Fatalf("expected 3 checks, got %+v", report.Checks)
		}
		if !report.Checks[0].Passed || report.Checks[2].Name != CheckMiseTOML || report.Checks[2].Passed {
			t.Fatalf("unexpected checks: %+v", report.Checks)
		}
		if report.Checks[2].Hint == "" {
			t.Error("expected hint for mise_toml failure")
		}
		if len(miseStub.callSequence) != 1 {
			t.Fatalf("expected only check_toml call, got %v", miseStub.callSequence)
		}
	})

	t.Run("mise_install failure stops before running tasks", func(t *testing.T) {
		miseStub := &stubMise{tasks: []string{"preview", "local-status", "remote-status", "deploy"}, prepareErr: errors.New("install failed Authorization: Bearer secret123")}
		doc := testDoctor(t, Options{
			Git:  &stubGit{},
			Mise: miseStub,
		})

		report := doc.Run(context.Background(), "/tmp/site", 5*time.Second)
		if report.OK {
			t.Fatal("expected OK=false")
		}
		if len(report.Checks) != 5 {
			t.Fatalf("expected 5 checks, got %+v", report.Checks)
		}
		if report.Checks[4].Name != CheckMiseInstall || report.Checks[4].Passed {
			t.Fatalf("unexpected check[4]: %+v", report.Checks[4])
		}
		if strings.Contains(report.Checks[4].Message, "secret123") {
			t.Errorf("secret leaked in message: %q", report.Checks[4].Message)
		}
		if report.Checks[4].Hint == "" {
			t.Error("expected hint for mise_install failure")
		}
	})
}

func TestDoctorRun_MissingTasksAndTaskContractFailures(t *testing.T) {
	for _, missing := range []string{"preview", "local-status", "remote-status", "deploy"} {
		t.Run("missing "+missing+" stops before preparation", func(t *testing.T) {
			mise := &stubMise{}
			for _, task := range []string{"preview", "local-status", "remote-status", "deploy"} {
				if task != missing {
					mise.tasks = append(mise.tasks, task)
				}
			}
			doc := testDoctor(t, Options{Git: &stubGit{}, Mise: mise})
			report := doc.Run(t.Context(), "/tmp/site", 5*time.Second)
			check := checksByName(report.Checks)[CheckRequiredTasks]
			if report.OK || check.Passed || !strings.Contains(check.Hint, "[tasks."+missing+"]") ||
				len(report.Checks) != 4 || len(mise.callSequence) != 1 {
				t.Fatalf("unexpected checks or task execution: %+v %v", report.Checks, mise.callSequence)
			}
		})
	}

	t.Run("unreachable preview URL fails task_preview with real closed port", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		closedAddr := ln.Addr().String()
		_ = ln.Close()

		miseStub := &stubMise{
			tasks:          []string{"preview", "local-status", "remote-status", "deploy"},
			previewRes:     misex.PreviewResult{URL: "http://" + closedAddr},
			localStatusRes: misex.LocalPreviewStatus{Running: true, URL: "http://" + closedAddr},
		}
		doc := testDoctor(t, Options{
			Git:  &stubGit{},
			Mise: miseStub,
		})

		report := doc.Run(context.Background(), "/tmp/site", 2*time.Second)
		if report.OK {
			t.Fatal("expected OK=false for unreachable URL")
		}
		byName := checksByName(report.Checks)
		if byName[CheckTaskPreview].Passed {
			t.Fatal("expected task_preview to fail for unreachable URL")
		}
		if !strings.Contains(byName[CheckTaskPreview].Message, "not reachable") {
			t.Errorf("unexpected message: %q", byName[CheckTaskPreview].Message)
		}
		if byName[CheckTaskPreview].Hint == "" {
			t.Error("expected hint for unreachable preview URL")
		}
	})

	t.Run("local-status running=false fails task_local_status with actionable hint", func(t *testing.T) {
		miseStub := &stubMise{
			tasks:          []string{"preview", "local-status", "remote-status", "deploy"},
			previewRes:     misex.PreviewResult{URL: "http://127.0.0.1:4000"},
			localStatusRes: misex.LocalPreviewStatus{Running: false},
		}
		doc := testDoctor(t, Options{
			Git:         &stubGit{},
			Mise:        miseStub,
			IsReachable: func(context.Context, string, time.Duration) bool { return true },
		})

		report := doc.Run(context.Background(), "/tmp/site", 5*time.Second)
		if report.OK {
			t.Fatal("expected OK=false")
		}
		byName := checksByName(report.Checks)
		if !byName[CheckTaskPreview].Passed {
			t.Errorf("expected task_preview to pass: %+v", byName[CheckTaskPreview])
		}
		if byName[CheckTaskLocalStatus].Passed || !strings.Contains(byName[CheckTaskLocalStatus].Message, "running == false") {
			t.Errorf("unexpected task_local_status check: %+v", byName[CheckTaskLocalStatus])
		}
		if !strings.Contains(byName[CheckTaskLocalStatus].Hint, "running = true") {
			t.Errorf("unexpected task_local_status hint: %q", byName[CheckTaskLocalStatus].Hint)
		}
	})

	t.Run("local-status invalid JSON fails task_local_status with actionable hint", func(t *testing.T) {
		miseStub := &stubMise{
			tasks:          []string{"preview", "local-status", "remote-status", "deploy"},
			previewRes:     misex.PreviewResult{URL: "http://127.0.0.1:4000"},
			localStatusErr: &misex.Error{Code: misex.CodeStatusFailed, Message: "Could not inspect Local Preview status.", Details: "local-status task did not return a valid JSON object on stdout"},
		}
		doc := testDoctor(t, Options{
			Git:         &stubGit{},
			Mise:        miseStub,
			IsReachable: func(context.Context, string, time.Duration) bool { return true },
		})

		report := doc.Run(context.Background(), "/tmp/site", 5*time.Second)
		if report.OK {
			t.Fatal("expected OK=false")
		}
		byName := checksByName(report.Checks)
		if byName[CheckTaskLocalStatus].Passed || !strings.Contains(byName[CheckTaskLocalStatus].Hint, "[tasks.local-status]") {
			t.Errorf("unexpected task_local_status check: %+v", byName[CheckTaskLocalStatus])
		}
	})

	t.Run("remote-status invalid JSON fails task_remote_status with actionable hint", func(t *testing.T) {
		miseStub := &stubMise{
			tasks:          []string{"preview", "local-status", "remote-status", "deploy"},
			previewRes:     misex.PreviewResult{URL: "http://127.0.0.1:4000"},
			localStatusRes: misex.LocalPreviewStatus{Running: true, URL: "http://127.0.0.1:4000"},
			remoteErr:      &misex.Error{Code: misex.CodeStatusFailed, Message: "Could not inspect remote website status.", Details: "remote-status task did not return a valid JSON object on stdout"},
		}
		doc := testDoctor(t, Options{
			Git:         &stubGit{},
			Mise:        miseStub,
			IsReachable: func(context.Context, string, time.Duration) bool { return true },
		})

		report := doc.Run(context.Background(), "/tmp/site", 5*time.Second)
		if report.OK {
			t.Fatal("expected OK=false")
		}
		byName := checksByName(report.Checks)
		if byName[CheckTaskRemoteStatus].Passed || !strings.Contains(byName[CheckTaskRemoteStatus].Hint, "[tasks.remote-status]") {
			t.Errorf("unexpected task_remote_status check: %+v", byName[CheckTaskRemoteStatus])
		}
	})
}

func checksByName(checks []Check) map[string]Check {
	out := make(map[string]Check, len(checks))
	for _, c := range checks {
		out[c.Name] = c
	}
	return out
}

func TestRemoteStatusSummaryPreservesWarnings(t *testing.T) {
	got := summarizeRemoteStatus(misex.RemoteStatusResult{
		Warnings:    []string{"warning: remote status unavailable"},
		LiveWebsite: &misex.RemoteEnvironmentStatus{Branch: "main"},
	})
	if !strings.Contains(got, "warning: remote status unavailable") || strings.Contains(got, "deployed") {
		t.Fatalf("ambiguous remote status summary %q", got)
	}
}
