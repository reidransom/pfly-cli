package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/hosting"
)

type deployFixture struct {
	upload    string
	transfers int
	recorded  *hosting.Source
	*hostingFixture
	live, preview hosting.Selection
	phases        []string
	mode          string
	built         string
	edge          *previewTLS
}

func newDeployFixture(t *testing.T, branch string) *deployFixture {
	return newDeployFixtureTLS(t, branch, "ok")
}

func newDeployFixtureTLS(t *testing.T, branch, mode string) *deployFixture {
	f := &deployFixture{hostingFixture: newHostingFixture(t, branch)}
	if err := json.Unmarshal([]byte(emptyLive), &f.live); err != nil {
		t.Fatal(err)
	}
	f.edge = newPreviewTLS(t, mode)
	f.readiness = f.edge.probe
	f.preview = hosting.Selection{Version: 1, Site: "site", Branch: "p-client", Name: "client", URL: f.edge.address, State: "ready"}
	f.serve = f.handle
	f.takeoff = f.transfer
	return f
}

func sendSelection(w http.ResponseWriter, s hosting.Selection) {
	var upload, source any
	if s.UploadID != "" {
		upload = s.UploadID
	}
	if s.Source != nil {
		var branch any
		if s.Source.SourceBranch != "" {
			branch = s.Source.SourceBranch
		}
		source = map[string]any{"commit": s.Source.Commit, "source_branch": branch}
	}
	json.NewEncoder(w).Encode(map[string]any{"version": 1, "site": s.Site, "branch": s.Branch, "name": s.Name, "url": s.URL, "state": s.State, "generation": s.Generation, "release_id": s.ReleaseID, "upload_id": upload, "source": source})
}

func (f *deployFixture) handle(w http.ResponseWriter, r *http.Request) {
	switch strings.TrimPrefix(r.URL.RequestURI(), externalPath) {
	case "selection?branch=main":
		sendSelection(w, f.live)
	case "selection?branch=" + f.preview.Branch, "previews/" + f.preview.Name:
		sendSelection(w, f.preview)
	case "source":
		f.phases = append(f.phases, "source")
		var data struct {
			Branch, URL, Commit string
			Generation          int64
			UploadID            string  `json:"upload_id"`
			SourceBranch        *string `json:"source_branch"`
		}
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&data) != nil || data.UploadID != f.upload || data.Commit != f.git("rev-parse", "HEAD") {
			f.t.Fatalf("incorrect source write %+v", data)
		}
		dest := f.live
		if data.Branch != dest.Branch {
			dest = f.preview
		}
		if data.Branch != dest.Branch || data.URL != dest.URL || data.Generation != dest.Generation {
			if f.mode != "stale" {
				f.t.Fatalf("incorrect destination %+v", data)
			}
			w.WriteHeader(http.StatusConflict)
			return
		}
		branch := f.git("branch", "--show-current")
		if (branch == "") != (data.SourceBranch == nil) || branch != "" && branch != *data.SourceBranch {
			f.t.Fatalf("incorrect source branch %+v", data)
		}
		f.recorded = &hosting.Source{Commit: data.Commit, SourceBranch: branch}
		id := f.upload
		if f.mode == "mismatch" {
			id = statusOperation
		}
		fmt.Fprintf(w, `{"version":1,"upload_id":%q}`, id)
	default:
		f.t.Fatalf("unexpected service request %s %s", r.Method, r.URL)
	}
}

func (f *deployFixture) transfer(s execx.Spec) execx.Result {
	f.t.Helper()
	dest := &f.live
	if slices.Contains(s.Args, f.preview.Branch) {
		dest = &f.preview
	}
	if !slices.Contains(s.Args, dest.Branch) {
		f.t.Fatalf("missing hosting key %s", s.Args)
	}
	switch {
	case slices.Contains(s.Args, "prepare-deploy"):
		f.phases = append(f.phases, "prepare")
		return execx.Result{Stdout: `{"cdn_url":"https://cdn.example.org/assets/"}`}
	case slices.Contains(s.Args, "upload"):
		f.phases = append(f.phases, "upload")
		f.transfers++
		f.upload = statusUpload
		if f.transfers > 1 {
			f.upload = fmt.Sprintf("ca69c16d-5877-4531-842c-%012d", f.transfers)
		}
		f.recorded = nil
		if f.mode == "stale" {
			dest.Generation++
		}
		if f.mode == "changed" {
			f.write("later", "unexpected edit")
		}
		return execx.Result{Stdout: `{"upload_id":"` + f.upload + `"}`}
	case slices.Contains(s.Args, "finalize"):
		f.phases = append(f.phases, "finalize")
		if f.recorded == nil {
			f.t.Fatal("finalized without evidence")
		}
		if !slices.Contains(s.Args, f.upload) {
			f.t.Fatalf("lost original upload %s", s.Args)
		}
		if f.mode == "lost" {
			return execx.Result{Stdout: "truncated"}
		}
		dest.Generation++
		id := dest.Generation + 100
		dest.ReleaseID, dest.UploadID, dest.Source = &id, f.upload, f.recorded
		if f.mode == "superseded" {
			dest.UploadID = statusOperation
		}
		env := "preview"
		if dest == &f.live {
			env = "live"
		}
		return execx.Result{Stdout: fmt.Sprintf(`{"branch":%q,"environment":%q,"url":%q,"upload_id":%q,"operation_id":%q,"manifest_id":%q}`, dest.Branch, env, dest.URL, f.upload, statusOperation, strings.Repeat("b", 64))}
	default:
		f.t.Fatalf("unexpected transfer %s", s.Args)
		return execx.Result{}
	}
}

// Observe the exact bytes and bare refs when the real build task starts.
type buildObserver struct {
	execx.Runner
	fixture *deployFixture
}

func (b buildObserver) Run(ctx context.Context, s execx.Spec) (execx.Result, error) {
	f := b.fixture
	if !slices.Contains(s.Args, "deploy-build") {
		return b.Runner.Run(ctx, s)
	}
	f.phases = append(f.phases, "build")
	rev := f.git("rev-parse", "HEAD")
	if branch := f.git("branch", "--show-current"); branch != "" && runGitOrFail(f.t, f.env, f.website, "rev-parse", "refs/heads/"+branch) != rev {
		f.t.Fatal("built before remote proof")
	}
	if s.Dir == f.dir {
		f.t.Fatal("built in mutable checkout")
	}
	if f.mode == "build failure" {
		return execx.Result{ExitCode: 1}, fmt.Errorf("failed build")
	}
	res, err := b.Runner.Run(ctx, s)
	data, readErr := os.ReadFile(filepath.Join(s.Dir, "_site", "index.html"))
	if readErr != nil || strings.TrimSpace(string(data)) != f.git("show", rev+":index.html") {
		f.t.Fatalf("wrong build %s %v %v %s", data, readErr, err, res.Stderr)
	}
	f.built = string(data)
	return res, err
}

func (f *deployFixture) command(args ...string) (int, deploymentReport) {
	f.t.Helper()
	if f.Runner == nil {
		f.Runner = buildObserver{execx.NewOSRunner(f.env), f}
	}
	code, out, diag := f.invoke(append(args, "--json", "--verbose")...)
	var got deploymentReport
	if json.Unmarshal([]byte(out), &got) != nil || (code == 0) != (got.Error == nil) {
		f.t.Fatalf("invalid result: %d %s %s", code, out, diag)
	}
	return code, got
}

func TestManagedSourceBinding(t *testing.T) {
	for _, tc := range []struct {
		command  string
		detached bool
	}{{"share", false}, {"share", true}, {"publish", false}, {"publish", true}} {
		t.Run(fmt.Sprintf("%s/detached=%t", tc.command, tc.detached), func(t *testing.T) {
			f := newDeployFixture(t, "feature/header")
			rev := f.git("rev-parse", "HEAD")
			if tc.detached {
				f.git("push", "origin", "HEAD:refs/heads/archive")
				f.git("switch", "--detach")
			}
			before := runGitOrFail(t, f.env, f.website, "show-ref")
			args := []string{"share", "--name", "client"}
			if tc.command == "publish" {
				if _, got := f.command("publish"); got.Plan == nil {
					t.Fatalf("review: %+v", got.Error)
				}
				args = []string{"publish", "--confirm"}
			}
			code, got := f.command(args...)
			if code != 0 || got.UploadID != statusUpload || !slices.Equal(f.phases, []string{"prepare", "build", "upload", "source", "finalize"}) || f.recorded == nil || f.recorded.Commit != rev || f.recorded.SourceBranch != f.git("branch", "--show-current") {
				t.Fatalf("incorrect binding: %+v %+v %s", got, got.Error, f.phases)
			}
			if tc.detached && before != runGitOrFail(t, f.env, f.website, "show-ref") {
				t.Fatal("pushed detached revision")
			}
		})
	}
}

func TestReportSelectedRelease(t *testing.T) {
	f := newDeployFixture(t, "v2")
	code, shared := f.command("share", "--name", "client")
	if code != 0 || shared.Name != "client" || shared.Source == nil || shared.Source.SourceBranch != "v2" || shared.Source.Commit != shared.Revision || *shared.ReleaseID != 101 || *shared.Generation != 1 {
		t.Fatalf("incorrect share identity %+v %+v", shared, shared.Error)
	}
	// A separate checkout sees the original release after a later push.
	f.git("commit", "--allow-empty", "-m", "Later work")
	f.git("push", "origin", "HEAD:refs/heads/v2")
	other := newHostingFixture(t, "unrelated")
	other.serve = f.handle
	status := other.status("--name", "client")
	if s := status.SharedPreview; s == nil || s.Source == nil || *s.Source != *shared.Source || s.URL != shared.URL || *s.ReleaseID != *shared.ReleaseID || s.UploadID != shared.UploadID {
		t.Fatalf("incorrect selection %+v", s)
	}
	code, out, diag := other.invoke("status", "--name", "client")
	if code != 0 || !strings.Contains(out, "client (shared) "+shared.URL) || !strings.Contains(out, "Release 101 (generation 1)") || !strings.Contains(out, shared.Revision+" from v2") {
		t.Fatalf("human status %s %s", out, diag)
	}
	f.git("switch", "--detach", shared.Revision)
	_, review := f.command("publish")
	if review.Plan == nil {
		t.Fatalf("review %+v", review.Error)
	}
	code, live := f.command("publish", "--confirm")
	if code != 0 || live.HTTPSReady != nil || live.Source == nil || live.Source.SourceBranch != "" || live.Source.Commit != shared.Revision || live.Name != "" || *live.ReleaseID != 101 {
		t.Fatalf("incorrect detached live source %+v %+v", live, live.Error)
	}
	f.preview.Generation++
	id := int64(31)
	f.preview.ReleaseID, f.preview.Source, f.preview.UploadID = &id, nil, ""
	status = other.status("--name", "client")
	if status.SharedPreview.Source != nil || *status.SharedPreview.ReleaseID != id || status.SharedPreview.UploadID != "" || *status.LiveWebsite.Source != *live.Source {
		t.Fatalf("incorrect rollback status %+v", status)
	}
	code, out, diag = other.invoke("status", "--name", "client")
	if code != 0 || !strings.Contains(out, "Release 31 (generation 2)") || strings.Count(out, shared.Revision) != 1 || strings.Contains(out, "from v2") {
		t.Fatalf("invented source %s %s", out, diag)
	}
}

func TestReportManagedHuman(t *testing.T) {
	f := newDeployFixture(t, "feature/redesign")
	code, out, diag := f.invoke("share", "--name", "client")
	if code != 0 || !strings.Contains(out, "Shared Preview is ready.") || !strings.Contains(out, "Shared Preview name: client") || !strings.Contains(out, f.preview.URL) ||
		!strings.Contains(out, "Release 101 (generation 1)") || !strings.Contains(out, f.git("rev-parse", "HEAD")+" from feature/redesign") {
		t.Fatalf("incorrect human result %s %s", out, diag)
	}
	f.git("switch", "--detach")
	if _, review := f.command("publish"); review.Plan == nil {
		t.Fatalf("missing review %+v", review.Error)
	}
	code, out, diag = f.invoke("publish", "--confirm")
	if code != 0 || !strings.Contains(out, f.live.URL) || !strings.Contains(out, "Release 101 (generation 1)") ||
		!strings.Contains(out, f.git("rev-parse", "HEAD")) || strings.Contains(out, "feature/redesign") {
		t.Fatalf("incorrect human result %s %s", out, diag)
	}
}

func TestReportSupersededUpload(t *testing.T) {
	f := newDeployFixture(t, "client")
	f.mode = "superseded"
	code, got := f.command("share")
	if code == 0 || got.Deploy != "unverified" || got.UploadID != statusUpload || got.ReleaseID != nil || got.Source != nil || got.URL != "" || !strings.Contains(got.Recovery, statusUpload) || got.HTTPSReady != nil || f.edge.handshakes.Load() != 0 {
		t.Fatalf("mixed release identities %+v", got)
	}
}

func TestManagedDeployRecovery(t *testing.T) {
	for _, mode := range []string{"build failure", "stale", "changed", "lost", "reject push", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			f := newDeployFixture(t, "draft")
			f.mode = mode
			if mode == "reject push" {
				f.write(filepath.Join(f.website, "hooks/pre-receive"), "#!/bin/sh\nexit 1\n")
			}
			if _, got := f.command("publish"); got.Plan == nil {
				t.Fatalf("could not review: %+v", got.Error)
			}
			code, got := f.command("publish", "--confirm")
			if code == 0 || got.URL != "" || f.git("branch", "--show-current") != "draft" || runGitOrFail(t, f.env, f.website, "rev-parse", "main") != f.base {
				t.Fatalf("unsafe publication %+v", got)
			}
			switch mode {
			case "reject push":
				if got.Push != gitx.PushRejected || len(f.phases) != 0 {
					t.Fatalf("built after rejected push: %+v %s", got, f.phases)
				}
			case "build failure":
				if got.Deploy != "failed" || !slices.Equal(f.phases, []string{"prepare", "build"}) {
					t.Fatalf("build failure %+v %+v %s", got, got.Error, f.phases)
				}
			default:
				if got.UploadID != statusUpload || !strings.Contains(got.Recovery, "pfly status --upload "+statusUpload) || (mode == "lost") != (got.Deploy == "unverified") || (mode == "lost") != slices.Contains(f.phases, "finalize") {
					t.Fatalf("incorrect recovery %+v %+v %s", got, got.Error, f.phases)
				}
			}
		})
	}
}
