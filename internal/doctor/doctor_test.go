package doctor

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/misex"
)

type stubGit struct {
	root  string
	err   error
	calls []string
}

func (s *stubGit) RepoRoot(_ context.Context, dir string) (string, error) {
	s.calls = append(s.calls, dir)
	if s.err != nil {
		return "", s.err
	}
	return s.root, nil
}

type stubMise struct {
	miseTOML     string
	checkErr     error
	prepareErr   error
	tasks        []string
	listErr      error
	previewRes   misex.PreviewResult
	previewErr   error
	statusRes    misex.StatusResult
	statusErr    error
	callSequence []string
}

func (s *stubMise) CheckRootMiseTOML(repoRoot string) (string, error) {
	s.callSequence = append(s.callSequence, "check_toml:"+repoRoot)
	if s.checkErr != nil {
		return "", s.checkErr
	}
	if s.miseTOML != "" {
		return s.miseTOML, nil
	}
	return repoRoot + "/mise.toml", nil
}

func (s *stubMise) PrepareWorkspace(_ context.Context, repoRoot string) error {
	s.callSequence = append(s.callSequence, "prepare:"+repoRoot)
	return s.prepareErr
}

func (s *stubMise) ListTasks(_ context.Context, repoRoot string) ([]string, error) {
	s.callSequence = append(s.callSequence, "list_tasks:"+repoRoot)
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.tasks, nil
}

func (s *stubMise) RunPreview(_ context.Context, repoRoot string, _ time.Duration) (misex.PreviewResult, error) {
	s.callSequence = append(s.callSequence, "run_preview:"+repoRoot)
	if s.previewErr != nil {
		return misex.PreviewResult{}, s.previewErr
	}
	return s.previewRes, nil
}

func (s *stubMise) RunStatus(_ context.Context, repoRoot string, _ time.Duration) (misex.StatusResult, error) {
	s.callSequence = append(s.callSequence, "run_status:"+repoRoot)
	if s.statusErr != nil {
		return misex.StatusResult{}, s.statusErr
	}
	return s.statusRes, nil
}

func TestDoctorRun_AllChecksPassWithRealHTTPServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	gitStub := &stubGit{root: "/tmp/site"}
	miseStub := &stubMise{
		tasks:      []string{"preview", "status", "deploy"},
		previewRes: misex.PreviewResult{URL: srv.URL},
		statusRes: misex.StatusResult{
			LocalPreview: &misex.LocalPreviewStatus{
				Running: true,
				URL:     srv.URL,
			},
		},
	}

	doc := New(Options{
		Git:  gitStub,
		Mise: miseStub,
	})

	report := doc.Run(context.Background(), "/tmp/site/sub", 5*time.Second)
	if !report.OK {
		t.Fatalf("expected OK=true, got report: %+v", report)
	}
	if report.RepoRoot != "/tmp/site" {
		t.Fatalf("RepoRoot = %q, want /tmp/site", report.RepoRoot)
	}
	if report.LocalPreviewURL != srv.URL {
		t.Fatalf("LocalPreviewURL = %q, want %q", report.LocalPreviewURL, srv.URL)
	}

	wantOrder := []string{
		CheckGitRepo,
		CheckMiseTOML,
		CheckMiseInstall,
		CheckRequiredTasks,
		CheckTaskPreview,
		CheckTaskStatus,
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
		"check_toml:/tmp/site",
		"prepare:/tmp/site",
		"list_tasks:/tmp/site",
		"run_preview:/tmp/site",
		"run_status:/tmp/site",
	}
	if strings.Join(miseStub.callSequence, ",") != strings.Join(wantCalls, ",") {
		t.Fatalf("mise calls = %v, want %v", miseStub.callSequence, wantCalls)
	}
}

func TestDoctorRun_PrerequisiteFailuresStopCascading(t *testing.T) {
	t.Run("git_repo failure stops immediately", func(t *testing.T) {
		miseStub := &stubMise{}
		doc := New(Options{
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
		doc := New(Options{
			Git:  &stubGit{root: "/tmp/site"},
			Mise: miseStub,
		})

		report := doc.Run(context.Background(), "/tmp/site", 5*time.Second)
		if report.OK {
			t.Fatal("expected OK=false")
		}
		if len(report.Checks) != 2 {
			t.Fatalf("expected 2 checks, got %+v", report.Checks)
		}
		if !report.Checks[0].Passed || report.Checks[1].Name != CheckMiseTOML || report.Checks[1].Passed {
			t.Fatalf("unexpected checks: %+v", report.Checks)
		}
		if report.Checks[1].Hint == "" {
			t.Error("expected hint for mise_toml failure")
		}
		if len(miseStub.callSequence) != 1 {
			t.Fatalf("expected only check_toml call, got %v", miseStub.callSequence)
		}
	})

	t.Run("mise_install failure stops before listing tasks", func(t *testing.T) {
		miseStub := &stubMise{prepareErr: errors.New("install failed Authorization: Bearer secret123")}
		doc := New(Options{
			Git:  &stubGit{root: "/tmp/site"},
			Mise: miseStub,
		})

		report := doc.Run(context.Background(), "/tmp/site", 5*time.Second)
		if report.OK {
			t.Fatal("expected OK=false")
		}
		if len(report.Checks) != 3 {
			t.Fatalf("expected 3 checks, got %+v", report.Checks)
		}
		if report.Checks[2].Name != CheckMiseInstall || report.Checks[2].Passed {
			t.Fatalf("unexpected check[2]: %+v", report.Checks[2])
		}
		if strings.Contains(report.Checks[2].Message, "secret123") {
			t.Errorf("secret leaked in message: %q", report.Checks[2].Message)
		}
		if report.Checks[2].Hint == "" {
			t.Error("expected hint for mise_install failure")
		}
	})

	t.Run("required_tasks list error stops cleanly", func(t *testing.T) {
		miseStub := &stubMise{listErr: errors.New("mise tasks crashed")}
		doc := New(Options{
			Git:  &stubGit{root: "/tmp/site"},
			Mise: miseStub,
		})

		report := doc.Run(context.Background(), "/tmp/site", 5*time.Second)
		if report.OK {
			t.Fatal("expected OK=false")
		}
		if len(report.Checks) != 4 || report.Checks[3].Name != CheckRequiredTasks || report.Checks[3].Passed {
			t.Fatalf("unexpected checks: %+v", report.Checks)
		}
	})
}

func TestDoctorRun_MissingTasksAndTaskContractFailures(t *testing.T) {
	t.Run("missing deploy task fails required_tasks while still validating preview and status", func(t *testing.T) {
		miseStub := &stubMise{
			tasks:      []string{"preview", "status"},
			previewRes: misex.PreviewResult{URL: "http://127.0.0.1:4000"},
			statusRes:  misex.StatusResult{LocalPreview: &misex.LocalPreviewStatus{Running: true, URL: "http://127.0.0.1:4000"}},
		}
		doc := New(Options{
			Git:         &stubGit{root: "/tmp/site"},
			Mise:        miseStub,
			IsReachable: func(context.Context, string, time.Duration) bool { return true },
		})

		report := doc.Run(context.Background(), "/tmp/site", 5*time.Second)
		if report.OK {
			t.Fatal("expected OK=false when deploy task is missing")
		}
		byName := checksByName(report.Checks)
		if byName[CheckRequiredTasks].Passed {
			t.Fatal("expected required_tasks to fail")
		}
		if !strings.Contains(byName[CheckRequiredTasks].Hint, "[tasks.deploy]") {
			t.Errorf("expected hint mentioning [tasks.deploy], got %q", byName[CheckRequiredTasks].Hint)
		}
		if !byName[CheckTaskPreview].Passed || !byName[CheckTaskStatus].Passed {
			t.Errorf("expected preview and status checks to still run and pass: %+v", report.Checks)
		}
	})

	t.Run("missing status task marks task_status failed without running status", func(t *testing.T) {
		miseStub := &stubMise{
			tasks:      []string{"preview", "deploy"},
			previewRes: misex.PreviewResult{URL: "http://127.0.0.1:4000"},
		}
		doc := New(Options{
			Git:         &stubGit{root: "/tmp/site"},
			Mise:        miseStub,
			IsReachable: func(context.Context, string, time.Duration) bool { return true },
		})

		report := doc.Run(context.Background(), "/tmp/site", 5*time.Second)
		if report.OK {
			t.Fatal("expected OK=false when status task is missing")
		}
		byName := checksByName(report.Checks)
		if byName[CheckRequiredTasks].Passed || !strings.Contains(byName[CheckRequiredTasks].Hint, "[tasks.status]") {
			t.Errorf("unexpected required_tasks check: %+v", byName[CheckRequiredTasks])
		}
		if byName[CheckTaskStatus].Passed || !strings.Contains(byName[CheckTaskStatus].Hint, "[tasks.status]") {
			t.Errorf("unexpected task_status check: %+v", byName[CheckTaskStatus])
		}
		for _, call := range miseStub.callSequence {
			if strings.HasPrefix(call, "run_status:") {
				t.Fatalf("expected RunStatus not to be called when status task is missing, calls=%v", miseStub.callSequence)
			}
		}
	})

	t.Run("unreachable preview URL fails task_preview with real closed port", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		closedAddr := ln.Addr().String()
		_ = ln.Close()

		miseStub := &stubMise{
			tasks:      []string{"preview", "status", "deploy"},
			previewRes: misex.PreviewResult{URL: "http://" + closedAddr},
			statusRes:  misex.StatusResult{LocalPreview: &misex.LocalPreviewStatus{Running: true, URL: "http://" + closedAddr}},
		}
		doc := New(Options{
			Git:  &stubGit{root: "/tmp/site"},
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

	t.Run("preview JSON failure and status running=false both report actionable hints", func(t *testing.T) {
		miseStub := &stubMise{
			tasks:      []string{"preview", "status", "deploy"},
			previewErr: &misex.Error{Code: misex.CodePreviewFailed, Message: "Could not start Local Preview.", Details: "preview task did not return a valid JSON object on stdout"},
			statusRes:  misex.StatusResult{LocalPreview: &misex.LocalPreviewStatus{Running: false}},
		}
		doc := New(Options{
			Git:  &stubGit{root: "/tmp/site"},
			Mise: miseStub,
		})

		report := doc.Run(context.Background(), "/tmp/site", 5*time.Second)
		if report.OK {
			t.Fatal("expected OK=false")
		}
		byName := checksByName(report.Checks)
		if byName[CheckTaskPreview].Passed || !strings.Contains(byName[CheckTaskPreview].Hint, "stdout") {
			t.Errorf("unexpected task_preview check: %+v", byName[CheckTaskPreview])
		}
		if byName[CheckTaskStatus].Passed || !strings.Contains(byName[CheckTaskStatus].Message, "local_preview.running == false") {
			t.Errorf("unexpected task_status check: %+v", byName[CheckTaskStatus])
		}
		if !strings.Contains(byName[CheckTaskStatus].Hint, "local_preview.running = true") {
			t.Errorf("unexpected task_status hint: %q", byName[CheckTaskStatus].Hint)
		}
	})

	t.Run("status invalid JSON fails task_status with actionable hint", func(t *testing.T) {
		miseStub := &stubMise{
			tasks:      []string{"preview", "status", "deploy"},
			previewRes: misex.PreviewResult{URL: "http://127.0.0.1:4000"},
			statusErr:  &misex.Error{Code: misex.CodeStatusFailed, Message: "Could not inspect website status.", Details: "status task did not return a valid JSON object on stdout"},
		}
		doc := New(Options{
			Git:         &stubGit{root: "/tmp/site"},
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
		if byName[CheckTaskStatus].Passed || !strings.Contains(byName[CheckTaskStatus].Hint, "valid status JSON") {
			t.Errorf("unexpected task_status check: %+v", byName[CheckTaskStatus])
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
