package cli

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

const reviewStatus = `{"live_website":{"branch":"main","url":"https://LIVE.example.org:443/","deployed":false}}`

func reviewFixture(t *testing.T) (*shareFixture, *App, *lockedWorkspace) {
	t.Helper()
	f := newShareFixture(t, "preview")
	f.write("mise.toml", shareConfig+`
[tasks.remote-status]
run = 'cat "$SHARE_LOG.status"'
`)
	f.write(f.log+".status", reviewStatus)
	f.git("commit", "-am", "Review this revision")
	a, _, _ := newIsolatedApp(f.env, f.dir, &spyBrowser{}, &spyAuthService{})
	a.Stdin = strings.NewReader("yes\n")
	a.Flags.JSON, a.Flags.Verbose = true, true
	a.InitPrinter()
	w, err := a.lockWorkspace(t.Context(), "nested")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return f, a, w
}

func TestPublishPlanReview(t *testing.T) {
	t.Parallel()
	f, a, w := reviewFixture(t)
	f.git("commit", "--allow-empty", "-m", "New title password=never-show")
	revision := f.git("rev-parse", "HEAD")
	r := newDeploymentReport()
	p, err := a.reviewPublish(t.Context(), w, &r, nil)
	if p != nil || r.Plan == nil {
		t.Fatalf("expected pending review, got %+v %v", p, err)
	}
	err = r.render(a.Printer, "publish", err)
	var failure *CLIError
	if !errors.As(err, &failure) || !failure.Silent || failure.EffectiveExitCode() == 0 {
		t.Fatalf("unexpected failure %+v", err)
	}
	out, diag := fmt.Sprint(a.Stdout), fmt.Sprint(a.Stderr)
	var got struct {
		OK      bool
		Command string
		deploymentReport
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.OK || got.Command != "publish" || got.Error == nil ||
		got.Error.Code != "authorization_required" || got.Branch != "main" || got.Revision != revision || got.WorkspaceBranch != "preview" ||
		got.Push != "not_attempted" || got.Deploy != "not_attempted" || got.LiveWebsiteChanged == nil || *got.LiveWebsiteChanged ||
		strings.Contains(out+diag, "never-show") || strings.Contains(diag, "[y/N]") {
		t.Fatalf("unexpected response %s %s", out, diag)
	}
	origin, err := filepath.EvalSymlinks(f.bare)
	if err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`["pfly-publish-v1","local:%s","preview","%s","main","%s","https://live.example.org"]`, origin, revision, f.base)
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	var wire struct{ Plan map[string]string }
	if err := json.Unmarshal([]byte(out), &wire); err != nil || len(wire.Plan) != 7 || wire.Plan["plan_id"] != id ||
		wire.Plan["source_branch"] != "preview" || wire.Plan["revision"] != revision || wire.Plan["base_revision"] != f.base ||
		wire.Plan["target_url"] != "https://live.example.org" || wire.Plan["target_branch"] != "main" ||
		wire.Plan["subject"] != "New title password=[REDACTED]" {
		t.Fatalf("unexpected plan %s, want ID %s", out, id)
	}

	for _, invalid := range []string{"", "yes", strings.ToUpper(id), id + " ", strings.Repeat("0", 64)} {
		if err := a.confirmPublish(t.Context(), r.Plan, &invalid); err == nil || translateError(err, "", "").Code != "approval_stale" {
			t.Fatalf("unexpected confirmation for %q: %v", invalid, err)
		}
	}
	r = newDeploymentReport()
	p, err = a.reviewPublish(t.Context(), w, &r, &id)
	if err != nil || p.PlanID != id || r.Plan != nil {
		t.Fatalf("confirmation failed: %+v %v", p, err)
	}
	if err := w.revalidatePublish(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if f.git("branch", "--show-current") != "preview" || f.git("rev-parse", "HEAD") != revision || f.git("rev-parse", "main") != f.base ||
		runGitOrFail(t, f.env, f.bare, "show-ref") != f.base+" refs/heads/main" || f.git("status", "--porcelain") != "" {
		t.Fatal("review changed the working version or published a revision")
	}
	if _, err := os.Stat(f.log); !os.IsNotExist(err) {
		t.Fatalf("unexpected deployment: %v", err)
	}
}

func TestPublishPlanHistory(t *testing.T) {
	for _, tc := range []struct{ mode, want string }{
		{"equal", ""}, {"missing main", ""}, {"local ahead", "local_main_diverged"}, {"unrelated", "local_main_diverged"},
		{"diverged", gitx.CodeSyncRequired}, {"live ahead", gitx.CodeSyncRequired}, {"dirty", gitx.CodeDirtyWorktree},
		{"missing URL", "live_target_unavailable"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			f, _, w := reviewFixture(t)
			switch tc.mode {
			case "equal":
				f.git("push", "origin", "HEAD:refs/heads/main")
			case "missing main":
				f.git("branch", "-D", "main")
			case "local ahead":
				f.git("branch", "-f", "main", "HEAD")
			case "unrelated":
				f.git("branch", "-f", "main", f.git("commit-tree", "HEAD^{tree}", "-m", "unrelated"))
			case "diverged", "live ahead":
				parent := f.base
				if tc.mode == "live ahead" {
					parent = "HEAD"
				}
				other := f.git("commit-tree", "HEAD^{tree}", "-p", parent, "-m", "online change")
				f.git("push", "origin", other+":refs/heads/main")
			case "dirty":
				f.write("later", "unsaved")
			case "missing URL":
				f.write(f.log+".status", `{"live_website":{"branch":"main","deployed":true}}`)
			}
			local, remote := f.git("show-ref", "--heads"), runGitOrFail(t, f.env, f.bare, "show-ref")
			p, err := w.planPublish(t.Context(), &deploymentReport{}, nil)
			if tc.want != "" {
				if err == nil || translateError(err, "", "").Code != tc.want || p != nil {
					t.Fatalf("expected %s, got %+v %v", tc.want, p, err)
				}
			} else if err != nil || p.BaseRevision != runGitOrFail(t, f.env, f.bare, "rev-parse", "main") {
				t.Fatalf("unexpected plan: %+v %v", p, err)
			}
			if f.git("branch", "--show-current") != "preview" || f.git("show-ref", "--heads") != local ||
				runGitOrFail(t, f.env, f.bare, "show-ref") != remote {
				t.Fatal("planning changed branches")
			}
		})
	}
}

func TestPublishPlanRevalidation(t *testing.T) {
	for _, change := range []string{"branch", "source", "origin", "live base", "local main", "URL"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			f, _, w := reviewFixture(t)
			p, err := w.planPublish(t.Context(), &deploymentReport{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "branch":
				f.git("switch", "-c", "other")
			case "source":
				f.git("commit", "--allow-empty", "-m", "later revision")
			case "origin":
				other := filepath.Join(t.TempDir(), "other.git")
				f.git("clone", "--bare", f.bare, other)
				f.git("remote", "set-url", "origin", other)
			case "live base":
				f.git("push", "origin", "HEAD:refs/heads/main")
			case "local main":
				f.git("branch", "-D", "main")
			case "URL":
				f.write(f.log+".status", strings.Replace(reviewStatus, "LIVE", "elsewhere", 1))
			}
			if err := w.revalidatePublish(t.Context(), p); err == nil || translateError(err, "", "").Code != "approval_stale" {
				t.Fatalf("changed %s should invalidate approval: %v", change, err)
			}
		})
	}
}

func TestPublishPlanLiveTarget(t *testing.T) {
	for _, status := range []string{
		`{"live_website":null}`,
		`{"live_website":{"branch":"other","url":"https://live.example.org","deployed":true}}`,
		`{"live_website":{"branch":"main","url":"https://live.example.org","deployed":false,"state":"degraded"}}`,
		`{"live_website":{"branch":"main","url":"https://user:secret@live.example.org","deployed":true}}`,
		`{"live_website":{"branch":"main","url":"https://live.example.org/?token=secret","deployed":true}}`,
		`{"live_website":{"branch":"main","url":"https://live.example.org","deployed":true},"shared_preview":{"branch":"preview","url":"https://LIVE.example.org/"}}`,
	} {
		var result misex.RemoteStatusResult
		if err := json.Unmarshal([]byte(status), &result); err != nil {
			t.Fatal(err)
		}
		if liveTarget(result) != "" {
			t.Fatalf("accepted ambiguous target: %s", status)
		}
	}
}

func TestPublishPlanRedirectedInput(t *testing.T) {
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	_, _ = out.WriteString("yes\n")
	out.Close()
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	for _, file := range []*os.File{in, null} {
		a, _, diag := newIsolatedApp(nil, "", nil, nil)
		a.Stdin = file
		a.InitPrinter()
		err := a.confirmPublish(t.Context(), &publishPlan{PlanID: "plan-id-example"}, nil)
		if err == nil || translateError(err, "", "").Code != "authorization_required" ||
			strings.Contains(diag.String(), "[y/N]") || !strings.Contains(diag.String(), "plan-id-example") {
			t.Fatalf("unexpected confirmation: %s %v", diag, err)
		}
	}
}
