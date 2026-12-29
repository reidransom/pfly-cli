package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/misex"
)

const reviewStatus = `{"live_website":{"branch":"main","url":"https://LIVE.example.org:443/","deployed":false}}`

func reviewFixture(t *testing.T) (*shareFixture, *App, *lockedWorkspace) {
	t.Helper()
	f := newShareFixture(t, "preview")
	f.write("mise.toml", baseDeployConfig+`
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
	for _, change := range []string{"url", "generation", "branch", "head", "edited", "remote", "contract"} {
		t.Run(change, func(t *testing.T) {
			f := newHostingFixture(t, "feature/redesign")
			before := runGitOrFail(t, f.env, f.bare, "show-ref")
			live := emptyLive
			f.serve = func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.RequestURI() != externalPath+"selection?branch=main" {
					t.Fatalf("review did more than inspect live: %s", r.URL)
				}
				fmt.Fprint(w, live)
			}
			f.git("rm", "index.html")
			f.write("new.html", "new home")
			f.git("add", "new.html")
			code, out, diag := f.invoke("publish", "--json", "-m", "New title password=never-show")
			var got deploymentReport
			if code != 1 || json.Unmarshal([]byte(out), &got) != nil || got.Plan == nil || got.Error == nil || got.Error.Code != "authorization_required" || !got.CommitCreated || strings.Contains(out+diag, "never-show") {
				t.Fatalf("review: %d %s %s", code, out, diag)
			}
			p := got.Plan
			if p.Revision != f.git("rev-parse", "HEAD") || p.SourceBranch != "feature/redesign" || p.Remote != "origin" || p.Site != "site" || p.TargetURL != "https://live.example.org" || p.Generation == nil || *p.Generation != 0 || !strings.Contains(p.Summary, "index.html") || !strings.Contains(p.Summary, "new.html") || f.git("status", "--porcelain") != "" {
				t.Fatalf("incomplete review %+v", p)
			}
			switch change {
			case "url":
				live = strings.Replace(live, "live.example", "changed.example", 1)
			case "generation":
				live = strings.Replace(live, `"generation":0`, `"generation":1`, 1)
			case "branch":
				f.git("switch", "-c", "other")
			case "head":
				f.git("commit", "--allow-empty", "-m", "Changed")
			case "edited":
				f.write("later", "not included")
			case "remote":
				f.git("remote", "rename", "origin", "pfly")
			case "contract":
				f.write("mise.toml", managedConfig+"# changed\n")
			}
			for i := range 2 {
				code, out, diag = f.invoke("publish", "--confirm", "--json")
				if code == 0 || (!strings.Contains(out, "approval_stale") && !(i == 0 && (change == "edited" || change == "contract") && strings.Contains(out, "dirty_worktree"))) || before != runGitOrFail(t, f.env, f.bare, "show-ref") {
					t.Fatalf("stale confirmation: %d %s %s", code, out, diag)
				}
			}
		})
	}
}

func TestPublishReviewDetached(t *testing.T) {
	f := newHostingFixture(t, "draft")
	f.git("switch", "--detach")
	f.serve = func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, emptyLive) }
	refs := f.git("show-ref")
	for _, args := range [][]string{{"publish"}, {"publish", "--json"}} {
		code, out, diag := f.invoke(args...)
		if code == 0 || f.git("show-ref") != refs || !strings.Contains(out+diag, f.git("rev-parse", "HEAD")) || strings.Contains(out+diag, "draft") || strings.Contains(out, `"source_branch"`) || len(args) == 1 && (!strings.Contains(diag, "detached HEAD") || !strings.Contains(diag, "generation 0")) {
			t.Fatalf("detached review: %d %s %s", code, out, diag)
		}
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
		revision := strings.Repeat("a", 40)
		err := a.confirmPublish(t.Context(), &publishPlan{Revision: revision})
		if err == nil || translateError(err, "", "").Code != "authorization_required" ||
			strings.Contains(diag.String(), "[y/N]") || !strings.Contains(diag.String(), "Revision: "+revision+"\n") || strings.Contains(diag.String(), "Plan ID") {
			t.Fatalf("unexpected confirmation: %s %v", diag, err)
		}
	}
}
