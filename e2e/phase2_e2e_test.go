//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	previewURL = "https://preview.directory.test"
	liveURL    = "https://main.directory.test"
)

type website struct {
	t                                       *testing.T
	env                                     []string
	gitBin, origin, hosting, localURL, base string
}

func newWebsite(t *testing.T) *website {
	t.Helper()
	git, mise := requireHostTools(t)
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(local.Close)
	w := &website{t: t, gitBin: git, hosting: t.TempDir(), localURL: local.URL}
	for _, provider := range []string{"directory", "archive"} {
		if err := os.MkdirAll(filepath.Join(w.hosting, provider, "main"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	path := strings.Join([]string{filepath.Dir(mise), filepath.Dir(git), "/usr/bin", "/bin"}, string(os.PathListSeparator))
	w.env = isolatedEnv(t, t.TempDir(), path, "GORACE=atexit_sleep_ms=0",
		"GIT_TERMINAL_PROMPT=0", "GIT_AUTHOR_NAME=Editor", "GIT_AUTHOR_EMAIL=editor@example.test",
		"GIT_COMMITTER_NAME=Editor", "GIT_COMMITTER_EMAIL=editor@example.test",
		"HOSTING="+w.hosting, "LOCAL_URL="+w.localURL)
	w.origin = createBareWebsiteRepo(t, git, w.env, "website", w.read("testdata/phase2/mise.toml"))
	w.env = append(w.env, "ORIGIN="+w.origin)
	w.base = w.git(w.origin, "rev-parse", "main")
	return w
}

func (w *website) git(dir string, args ...string) string {
	w.t.Helper()
	return runGitOrFail(w.t, w.gitBin, w.env, dir, args...)
}

func (w *website) write(dir, name, content string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0755); err != nil {
		w.t.Fatal(err)
	}
}

func (w *website) read(path string) string {
	w.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		w.t.Fatal(err)
	}
	return string(data)
}

func (w *website) log(file, want string) {
	w.t.Helper()
	data, err := os.ReadFile(filepath.Join(w.hosting, file))
	if (err != nil && !os.IsNotExist(err)) || string(data) != want {
		w.t.Fatalf("hosting %s = %q (%v), want %q", file, data, err, want)
	}
}

type result map[string]any

func (r result) check(t *testing.T, want result) {
	t.Helper()
	for key, value := range want {
		if got, ok := r[key]; !ok || !reflect.DeepEqual(got, value) {
			t.Fatalf("want %s=%v, got %#v", key, value, r)
		}
	}
}

func (r result) section(t *testing.T, key string) result {
	t.Helper()
	obj, ok := r[key].(map[string]any)
	if !ok {
		t.Fatalf("missing %q in %+v", key, r)
	}
	return obj
}

func (w *website) run(dir, wantError string, args ...string) result {
	w.t.Helper()
	stdout, stderr, exit := runPfly(w.t, w.env, dir, append(args, "--no-browser", "--json", "--verbose")...)
	return w.parse(stdout, stderr, exit, args[0], wantError)
}

func (w *website) parse(stdout, stderr string, exit int, command, wantError string) result {
	w.t.Helper()
	assertNoSecrets(w.t, command, stdout+stderr, "fixture-secret")
	var r result
	if err := json.Unmarshal([]byte(stdout), &r); err != nil || (exit == 0) != (wantError == "") ||
		strings.Contains(stderr, "[y/N]") || strings.Contains(stderr, "Ready to publish your website.") {
		w.t.Fatalf("pfly %s expected %q, got exit %d: %s\n%s", command, wantError, exit, stdout, stderr)
	}
	r.check(w.t, result{"ok": exit == 0, "command": command})
	if wantError != "" {
		r.section(w.t, "error").check(w.t, result{"code": wantError})
	}
	return r
}

func (w *website) open() string {
	w.t.Helper()
	parent := w.t.TempDir()
	w.run(parent, "", "open", w.origin).check(w.t, result{"branch": "preview", "local_preview_url": w.localURL})
	return filepath.Join(parent, "website")
}

func (w *website) reviewPublish(dir string) result {
	w.t.Helper()
	review := w.run(dir, "authorization_required", "publish")
	review.section(w.t, "plan").check(w.t, result{"remote": "origin", "target_url": liveURL, "source_branch": "preview",
		"revision": w.git(dir, "rev-parse", "HEAD")})
	return review
}

func (w *website) state(dir, main, preview string) {
	w.t.Helper()
	refs := main + " refs/heads/main"
	if preview != "" {
		refs += "\n" + preview + " refs/heads/preview"
	}
	if got := w.git(w.origin, "show-ref"); got != refs {
		w.t.Fatalf("refs %q, want %q", got, refs)
	}
	if w.git(dir, "rev-parse", "main") != main || w.git(dir, "branch", "--show-current") != "preview" || w.git(dir, "status", "--porcelain") != "" {
		w.t.Fatalf("unexpected checkout: %s", w.git(dir, "status", "-sb"))
	}
}

func TestPhase2Lifecycle(t *testing.T) {
	w := newWebsite(t)
	dev := t.TempDir()
	w.git(dev, "clone", w.origin, ".")
	w.git(w.origin, "update-ref", "-d", "refs/heads/main")
	failed := w.run(dev, "doctor_failed", "doctor")
	var remote result
	for _, check := range failed["checks"].([]any) {
		obj := check.(map[string]any)
		if obj["name"] == "remote_main" {
			remote = obj
		}
	}
	remote.check(t, result{"passed": false})
	w.git(w.origin, "update-ref", "refs/heads/main", w.base)
	w.run(dev, "", "doctor").check(t, result{"local_preview_url": w.localURL})
	if w.git(dev, "branch", "--show-current") != "main" {
		t.Fatal("doctor changed checkout")
	}
	w.remove(w.hosting, "previews")
	a, b := w.open(), w.open()
	w.state(a, w.base, "")
	w.write(a, "index.md", "# New title\n")
	w.run(a, "", "preview").check(t, result{"branch": "preview", "local_preview_url": w.localURL})
	w.log("previews", "preview\npreview\npreview\n")
	status := w.run(a, "", "status")
	status.check(t, result{"partial": false, "shared_preview": nil})
	status.section(t, "git").check(t, result{"dirty": true, "upstream_exists": false, "comparison_ref": "origin/main", "revision": w.base})
	status.section(t, "live_website").check(t, result{"url": liveURL, "deployed": false})
	w.log("attempts", "")
	shared := w.run(a, "", "share")
	rev := w.git(a, "rev-parse", "HEAD")
	shared.check(t, result{"url": previewURL, "revision": rev, "commit_created": true, "live_website_changed": false, "push": "updated"})
	w.state(a, w.base, rev)
	w.log("directory/preview/index.html", "<h1>New title</h1>\n")
	w.run(b, "", "sync").check(t, result{"before": w.base, "after": rev, "changed": true, "integrated": []any{"origin/preview"}})
	w.state(b, w.base, rev)
	out, diag, exit := runPfly(t, w.env, a, "publish", "--json")
	review := w.parse(out, diag, exit, "publish", "authorization_required")
	verboseReview := w.reviewPublish(a)
	if exit != 1 || diag != "" || !reflect.DeepEqual(review, verboseReview) {
		t.Fatalf("inconsistent JSON review: exit %d stdout=%q stderr=%q verbose=%v", exit, out, diag, verboseReview)
	}
	w.log("attempts", "preview\n")
	w.write(b, "index.md", "# Another title\n")
	w.run(b, "", "share").check(t, result{"url": previewURL, "commit_created": true, "push": "updated"})
	second := w.git(b, "rev-parse", "HEAD")
	w.run(a, "", "sync").check(t, result{"after": second})
	w.state(a, w.base, second)
	w.run(a, "approval_stale", "publish", "--confirm").check(t, result{"push": "not_attempted", "deploy": "not_attempted"})
	w.state(a, w.base, second)
	w.log("attempts", "preview\npreview\n")
	w.reviewPublish(a)
	w.run(a, "", "publish", "--confirm").check(t, result{"url": liveURL, "revision": second, "live_website_changed": true, "workspace_branch": "preview"})
	status = w.run(a, "", "status")
	status.check(t, result{"partial": false})
	status.section(t, "git").check(t, result{"dirty": false, "revision": second, "branch": "preview"})
	status.section(t, "shared_preview").check(t, result{"url": previewURL, "deployed": true, "branch": "preview"})
	status.section(t, "live_website").check(t, result{"url": liveURL, "deployed": true, "branch": "main"})
	w.state(a, second, second)
	w.log("directory/main/index.html", "<h1>Another title</h1>\n")
	w.log("targets", previewURL+"\n")
	w.log("attempts", "preview\npreview\nmain\n")
	w.log("releases", previewURL+" "+rev+"\n"+previewURL+" "+second+"\n"+liveURL+" "+second+"\n")

	// Replace both the renderer and storage backend in the site's task configuration.
	config := strings.NewReplacer(`"directory"`, `"archive"`, `"heading"`, `"text"`).Replace(w.read(filepath.Join(a, "mise.toml")))
	w.write(a, "mise.toml", config)
	w.run(a, "", "share").check(t, result{"url": "https://preview.archive.test"})
	cmd := exec.Command("tar", "-xOf", filepath.Join(w.hosting, "archive/preview/site.tar"), "index.html")
	cmd.Env = w.env
	if out, err := cmd.Output(); err != nil || string(out) != "<pre># Another title</pre>\n" {
		t.Fatalf("archive: %s %v", out, err)
	}
	if got := w.git(a, "ls-files"); got != "index.md\nmise.toml" {
		t.Fatalf("unexpected site files: %s", got)
	}
}

func TestWorkspaceTrustBoundary(t *testing.T) {
	w := newWebsite(t)
	_, mise := requireHostTools(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, "website")
	w.git(parent, "clone", w.origin, dir)
	w.git(dir, "switch", "-c", "preview")
	root := w.git(dir, "rev-parse", "--show-toplevel")
	nested := filepath.Join(dir, "nested")
	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{parent, nested} {
		w.write(folder, "mise.toml", "[tasks.preview]\nrun = 'exit 93'\n[tasks.local-status]\nrun = 'exit 94'\n")
	}

	checkTrust := func(want ...string) {
		t.Helper()
		cmd := exec.Command(mise, "trust", "--show")
		cmd.Dir, cmd.Env = nested, w.env
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) != len(want) {
			t.Fatalf("unexpected trust report: %s", out)
		}
		for i, state := range want {
			if !strings.HasSuffix(lines[i], ": "+state) {
				t.Fatalf("expected trust states %v, got:\n%s", want, out)
			}
		}
	}
	checkTrust("untrusted", "untrusted", "untrusted")
	before := w.run(nested, "", "status")
	before.check(t, result{"partial": true, "local_preview": nil, "shared_preview": nil, "live_website": nil})
	checkTrust("untrusted", "untrusted", "untrusted")
	w.log("previews", "")

	w.run(parent, "", "open", w.origin, "--dir", dir).check(t, result{"workspace": root, "local_preview_url": w.localURL})
	checkTrust("untrusted", "trusted", "untrusted")
	w.run(nested, "", "preview").check(t, result{"workspace": root, "local_preview_url": w.localURL})
	w.run(nested, "", "status").check(t, result{"partial": false})
	checkTrust("untrusted", "trusted", "untrusted")
	w.log("previews", "preview\npreview\n")
}

func TestPhase2Conflict(t *testing.T) {
	w := newWebsite(t)
	a, b := w.open(), w.open()
	w.write(a, "index.md", "# Alice\n")
	w.write(b, "index.md", "# Bob\n")
	remote := w.run(a, "", "share")["revision"].(string)
	w.run(b, "dirty_worktree", "sync")
	local := w.run(b, "sync_required", "share")
	local.check(t, result{"push": "rejected", "deploy": "not_attempted", "commit_created": true})
	w.run(b, "sync_conflict", "sync").check(t, result{"conflicting_files": []any{"index.md"}, "merge_aborted": true, "after": local["revision"]})
	w.state(b, w.base, remote)
	if w.git(b, "show", "HEAD:index.md") != "# Bob" || w.git(w.origin, "show", "preview:index.md") != "# Alice" {
		t.Fatal("lost an editor's work")
	}
	w.log("attempts", "preview\n")
}

func TestPhase2PartialSync(t *testing.T) {
	w := newWebsite(t)
	a, b, c := w.open(), w.open(), w.open()
	w.write(a, "index.md", "# Shared\n")
	rev := w.run(a, "", "share")["revision"].(string)
	w.git(a, "switch", "main")
	w.write(a, "index.md", "# Online but not published\n")
	w.git(a, "commit", "-am", "Conflicting change")
	w.git(a, "push", "origin", "main")

	const recovery = "Your saved work is intact. Reconcile the changes with the other editor before syncing again."
	out, diag, exit := runPfly(t, w.env, b, "sync")
	if exit != 1 || out != "Updated preview with changes from the online copy of preview.\n" ||
		diag != "Could not apply changes from the Live Website.\nConflicting file \"index.md\"\nError: Your changes conflict with online changes.\n"+recovery+"\n" {
		t.Fatalf("sync: exit %d stdout=%q stderr=%q", exit, out, diag)
	}
	out, diag, exit = runPfly(t, w.env, b, "status")
	if exit != 0 || diag != "" || !strings.Contains(out, "Saved revision: "+rev[:7]+"\n") ||
		!strings.Contains(out, "Compared with the last known online copy of preview: 0 ahead, 0 behind.") ||
		!strings.Contains(out, "Shared Preview: preview (shared) "+previewURL) ||
		!strings.Contains(out, "Live Website: main (not published) "+liveURL) {
		t.Fatalf("status: exit %d stdout=%q stderr=%q", exit, out, diag)
	}
	assertNoRoutineJargon(t, "status", out)
	out, diag, exit = runPfly(t, w.env, b, "status", "--json", "--verbose")
	w.parse(out, diag, exit, "status", "").section(t, "git").check(t, result{"dirty": false, "comparison_ref": "origin/preview", "revision": rev})
	if strings.Count(diag, "[verbose] Saved revision: "+rev) != 1 {
		t.Fatalf("missing full revision in verbose status: %q", diag)
	}

	// Use the third checkout at the original revision to verify the JSON result.
	out, diag, exit = runPfly(t, w.env, c, "sync", "--json", "--verbose")
	w.parse(out, diag, exit, "sync", "sync_conflict").check(t, result{
		"before": w.base, "after": rev, "changed": true, "integrated": []any{"origin/preview"},
		"failed_source": "origin/main", "conflicting_files": []any{"index.md"}, "merge_aborted": true, "recovery": recovery,
	})
	if strings.Count(diag, "[verbose] Sync revision: "+w.base+" -> "+rev) != 1 {
		t.Fatalf("missing retained revision in verbose sync: %q", diag)
	}
	w.log("releases", previewURL+" "+rev+"\n")
}

func TestPhase2HostingErrors(t *testing.T) {
	for _, tc := range []struct{ command, marker, message string }{
		{"share", "deny", "Could not update your Shared Preview."},
		{"share", "malformed", "Could not confirm whether your Shared Preview was updated."},
		{"publish", "deny", "Could not publish your Live Website."},
		{"publish", "malformed", "Could not confirm whether your Live Website was published."},
	} {
		t.Run(tc.command+"/"+tc.marker, func(t *testing.T) {
			w := newWebsite(t)
			dir := w.open()
			w.write(dir, "index.md", "# Saved\n")
			w.write(w.hosting, tc.marker, "")
			args := []string{tc.command}
			progress := "✓ Saved your website revision.\n✓ Saved your changes online.\n"
			if tc.command == "publish" {
				w.reviewPublish(dir)
				args = append(args, "--confirm")
				progress = "✓ Saved your changes online.\n"
			}
			out, diag, exit := runPfly(t, w.env, dir, args...)
			assertNoSecrets(t, tc.command, out+diag, "fixture-secret")
			if exit != 1 || out != progress || strings.Count(diag, "building password=[REDACTED]") != 1 ||
				strings.Contains(diag, "bad response") || strings.Count(diag, "pfly status") != 1 ||
				!strings.HasSuffix(diag, "Error: "+tc.message+"\nRun pfly status to check the website before trying again.\n") {
				t.Fatalf("exit %d stdout=%q stderr=%q", exit, out, diag)
			}
			rev := w.git(dir, "rev-parse", "HEAD")
			if tc.command == "publish" {
				w.state(dir, w.base, rev)
				w.log("attempts", "main\n")
			} else {
				w.state(dir, w.base, rev)
				w.log("attempts", "preview\n")
			}
			w.log("releases", "")
		})
	}
}

func (w *website) remove(dir, name string) {
	w.t.Helper()
	if err := os.Remove(filepath.Join(dir, name)); err != nil {
		w.t.Fatal(err)
	}
}

func TestPhase2Retry(t *testing.T) {
	w := newWebsite(t)
	dir := w.open()
	w.write(dir, "index.md", "# Saved\n")
	w.write(w.hosting, "malformed", "")
	w.run(dir, "deploy_unverified", "share").check(t, result{"push": "updated", "deploy": "unverified", "live_website_changed": nil})
	rev := w.git(dir, "rev-parse", "HEAD")
	w.state(dir, w.base, rev)
	w.log("releases", "")
	w.remove(w.hosting, "malformed")
	w.run(dir, "", "share").check(t, result{"revision": rev, "commit_created": false, "push": "up_to_date", "url": previewURL})
	w.log("targets", previewURL+"\n")

	w.write(w.hosting, "offline", "")
	status := w.run(dir, "", "status")
	status.check(t, result{"partial": true, "shared_preview": nil, "live_website": nil})
	status.section(t, "local_preview").check(t, result{"running": true, "url": w.localURL})
	w.run(dir, "live_target_unavailable", "publish")
	w.remove(w.hosting, "offline")
	w.write(dir, "index.md", "# Ready to publish\n")
	w.reviewPublish(dir)
	liveRev := w.git(dir, "rev-parse", "HEAD")
	w.write(w.origin, "hooks/pre-receive", "#!/bin/sh\necho 'permission denied password=fixture-secret' >&2\nexit 1\n")
	w.run(dir, "access_denied", "publish", "--confirm").check(t, result{"push": "rejected", "deploy": "not_attempted"})
	w.state(dir, w.base, rev)
	w.log("attempts", "preview\npreview\n")
	w.log("directory/main/index.html", "")
	w.remove(w.origin, "hooks/pre-receive")
	w.write(w.hosting, "deny", "")
	w.reviewPublish(dir)
	w.run(dir, "deploy_failed", "publish", "--confirm").check(t, result{"push": "updated", "deploy": "failed", "live_website_changed": nil})
	w.state(dir, w.base, liveRev)
	w.run(dir, "", "status").section(t, "live_website").check(t, result{"deployed": false})
	w.run(dir, "approval_stale", "publish", "--confirm").check(t, result{"push": "not_attempted", "deploy": "not_attempted"})
	w.log("attempts", "preview\npreview\nmain\n")
	w.log("releases", previewURL+" "+rev+"\n")
	w.log("directory/main/index.html", "")
	w.remove(w.hosting, "deny")
	w.write(dir, ".git/hooks/pre-push", "#!/bin/sh\nexit 1\n")
	w.reviewPublish(dir)
	w.run(dir, "", "publish", "--confirm").check(t, result{"revision": liveRev, "push": "up_to_date", "url": liveURL})
	w.state(dir, w.base, liveRev)
	w.log("releases", previewURL+" "+rev+"\n"+liveURL+" "+liveRev+"\n")
	w.log("directory/main/index.html", "<h1>Ready to publish</h1>\n")
	w.log("directory/preview/index.html", "<h1>Saved</h1>\n")
}

// A real Git hook or deployment task interrupts the CLI after recording the
// external effect but before returning its result. Avoid timing the signal.
func (w *website) interrupt(dir, wantError string, args ...string) result {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(w.t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", `export CLI_PID=$$; exec "$@"`, "sh", pflyBinaryPath, "--json"}, args...)...)
	cmd.Dir, cmd.Env = dir, w.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err == nil || ctx.Err() != nil {
		w.t.Fatalf("expected interruption: %v %s %s", err, &stdout, &stderr)
	}
	pid := strings.TrimSpace(w.read(filepath.Join(w.hosting, "pid")))
	number, err := strconv.Atoi(pid)
	if err != nil || number <= 1 {
		w.t.Fatalf("invalid task pid %q", pid)
	}
	// A killed orphan can be a zombie until the system reaps it.
	if syscall.Kill(number, 0) != syscall.ESRCH {
		out, err := exec.Command("ps", "-o", "stat=", "-p", pid).Output()
		if !strings.HasPrefix(strings.TrimSpace(string(out)), "Z") && syscall.Kill(number, 0) != syscall.ESRCH {
			_ = syscall.Kill(number, syscall.SIGKILL)
			w.t.Fatalf("fixture process %s still running (%s, %v)", pid, out, err)
		}
	}
	w.remove(w.hosting, "pid")
	return w.parse(stdout.String(), stderr.String(), cmd.ProcessState.ExitCode(), args[0], wantError)
}

func TestPhase2Interruption(t *testing.T) {
	w := newWebsite(t)
	dir := w.open()
	const interruptHook = `#!/bin/sh
echo $$ > "$HOSTING/pid"
kill -INT "$CLI_PID"
exec sleep 20
`
	w.write(w.hosting, "interrupt-fetch", interruptHook)
	w.git(dir, "config", "remote.origin.uploadpack", `"$HOSTING/interrupt-fetch"`)
	w.interrupt(dir, "git_command_failed", "sync").check(t, result{"changed": false})
	w.git(dir, "config", "--unset", "remote.origin.uploadpack")
	w.state(dir, w.base, "")
	w.run(dir, "", "sync").check(t, result{"changed": false})

	w.write(dir, "index.md", "# Keep this revision\n")
	w.write(w.origin, "hooks/post-receive", interruptHook)
	w.interrupt(dir, "push_unknown", "share").check(t, result{"push": "unknown", "deploy": "not_attempted", "commit_created": true})
	rev := w.git(dir, "rev-parse", "HEAD")
	w.state(dir, w.base, rev)
	w.log("attempts", "")
	w.remove(w.origin, "hooks/post-receive")
	w.run(dir, "", "share").check(t, result{"push": "up_to_date", "commit_created": false, "revision": rev})
	w.write(w.hosting, "interrupt-status", "")
	w.interrupt(dir, "live_target_unavailable", "publish")
	w.state(dir, w.base, rev)
	w.remove(w.hosting, "interrupt-status")
	w.write(w.origin, "hooks/post-receive", interruptHook)
	w.write(dir, "index.md", "# Publish this revision\n")
	w.reviewPublish(dir)
	liveRev := w.git(dir, "rev-parse", "HEAD")
	w.interrupt(dir, "push_unknown", "publish", "--confirm").check(t, result{"push": "unknown", "deploy": "not_attempted"})
	w.state(dir, w.base, liveRev)
	w.log("attempts", "preview\n")
	w.log("directory/main/index.html", "")
	w.remove(w.origin, "hooks/post-receive")

	w.write(w.hosting, "interrupt", "")
	w.reviewPublish(dir)
	w.interrupt(dir, "deploy_unverified", "publish", "--confirm").check(t, result{"push": "up_to_date", "deploy": "unverified", "live_website_changed": nil})
	w.state(dir, w.base, liveRev)
	w.run(dir, "", "status").section(t, "live_website").check(t, result{"deployed": true, "url": liveURL})
	w.run(dir, "approval_stale", "publish", "--confirm").check(t, result{"push": "not_attempted", "deploy": "not_attempted"})
	w.log("attempts", "preview\nmain\n")
	w.log("releases", previewURL+" "+rev+"\n"+liveURL+" "+liveRev+"\n")
	w.log("directory/main/index.html", "<h1>Publish this revision</h1>\n")
	w.log("directory/preview/index.html", "<h1>Keep this revision</h1>\n")
}

func TestPhase2PublishNeverSwitches(t *testing.T) {
	w := newWebsite(t)
	dir := w.open()
	w.write(dir, "index.md", "# Publish directly\n")
	w.git(dir, "commit", "-am", "Reviewed")
	rev := w.git(dir, "rev-parse", "HEAD")
	w.write(dir, ".git/hooks/post-checkout", `#!/bin/sh
echo switched >> "$HOSTING/checkouts"
exit 1
`)
	w.reviewPublish(dir)
	r := w.run(dir, "", "publish", "--confirm")
	r.check(t, result{"url": liveURL, "deploy": "succeeded", "live_website_changed": true, "workspace_branch": "preview"})
	w.log("checkouts", "")
	w.state(dir, w.base, rev)
	w.log("releases", liveURL+" "+rev+"\n")
}

func TestPhase2DirectPublishWithoutShare(t *testing.T) {
	w := newWebsite(t)
	dir := w.open()
	w.write(dir, "index.md", "# Skip Shared Preview\n")
	w.run(dir, "", "preview").check(t, result{"branch": "preview", "local_preview_url": w.localURL})

	// Publish saves unsaved local edits before preparing review, without creating origin/preview.
	review := w.run(dir, "authorization_required", "publish", "-m", "Update homepage headline")
	rev := w.git(dir, "rev-parse", "HEAD")
	review.check(t, result{"commit_created": true, "revision": rev, "push": "not_attempted", "deploy": "not_attempted", "live_website_changed": false})
	review.section(t, "plan").check(t, result{
		"source_branch": "preview",
		"remote":        "origin",
		"target_url":    liveURL,
		"revision":      rev,
		"summary":       "M\tindex.md",
		"subject":       "Update homepage headline",
	})
	w.state(dir, w.base, "")
	w.log("attempts", "")

	// Confirm pushes the source branch but updates only the live address.
	published := w.run(dir, "", "publish", "--confirm")
	published.check(t, result{
		"url":                  liveURL,
		"revision":             rev,
		"commit_created":       false,
		"push":                 "updated",
		"deploy":               "succeeded",
		"live_website_changed": true,
		"workspace_branch":     "preview",
	})
	w.state(dir, w.base, rev)
	w.log("directory/main/index.html", "<h1>Skip Shared Preview</h1>\n")
	w.log("attempts", "main\n")
	w.log("releases", liveURL+" "+rev+"\n")
}

func TestPhase2NonTerminalPublish(t *testing.T) {
	w := newWebsite(t)
	dir := w.open()
	w.write(dir, "index.md", "# Ready\n")
	w.git(dir, "commit", "-am", "Update homepage")
	rev := w.git(dir, "rev-parse", "HEAD")

	out, diag, exit := runPfly(t, w.env, dir, "publish")
	want := "Ready to publish your website.\n\nWorking version: preview\nRevision: " + rev + "\nSubject: \"Update homepage\"\n" +
		"Changed files:\nM\tindex.md\nWebsite remote: origin\n" +
		"Live Website: " + liveURL + "\n\nThese changes will become publicly visible.\n" +
		"Error: Review the proposed update and live address, then run pfly publish --confirm.\n"
	if exit != 1 || out != "" || diag != want {
		t.Fatalf("review: exit %d stdout=%q stderr=%q", exit, out, diag)
	}
	w.state(dir, w.base, "")
	w.log("attempts", "")
	w.log("releases", "")

	out, diag, exit = runPfly(t, w.env, dir, "publish", "--confirm")
	if exit != 0 || out != "✓ Saved your changes online.\nYour Live Website has been published.\n"+liveURL+"\n" ||
		diag != "building password=[REDACTED]\n" {
		t.Fatalf("confirmation: exit %d stdout=%q stderr=%q", exit, out, diag)
	}
	w.state(dir, w.base, rev)
	w.log("releases", liveURL+" "+rev+"\n")
}

func TestWebsiteTrustScope(t *testing.T) {
	w := newWebsite(t)
	_, mise := requireHostTools(t)
	parent := t.TempDir()
	root := filepath.Join(parent, "website")
	w.git(parent, "clone", w.origin, root)
	w.git(root, "switch", "-c", "preview")
	nested := filepath.Join(root, "pages")
	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{parent, nested} {
		w.write(dir, "mise.toml", "[env]\nOUTSIDE_WEBSITE = 'unexpected'\n")
	}

	// A sibling configuration would otherwise override the root preview task.
	w.write(root, "mise.local.toml", "[tasks.preview]\nrun = 'exit 99'\n")

	// Inspect from the nested folder without pFly's environment overrides.
	// The fixture enables MISE_YES, so even install or run can grant trust.
	checkTrust := func(rootState string) {
		t.Helper()
		cmd := exec.Command(mise, "trust", "--show")
		cmd.Dir, cmd.Env = nested, w.env
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		for path, state := range map[string]string{parent: "untrusted", root: rootState, nested: "untrusted"} {
			real, err := filepath.EvalSymlinks(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(out), real+": "+state+"\n") {
				t.Fatalf("expected %s to be %s, got %s", real, state, out)
			}
		}
	}

	checkTrust("untrusted")
	w.run(nested, "", "status").check(t, result{"partial": true, "local_preview": nil, "live_website": nil})
	checkTrust("untrusted")
	w.run(parent, "", "open", w.origin).check(t, result{"local_preview_url": w.localURL})
	checkTrust("trusted")
	w.run(nested, "", "status").section(t, "local_preview").check(t, result{"url": w.localURL})
	w.run(nested, "", "preview").check(t, result{"local_preview_url": w.localURL})
	w.run(nested, "", "share").check(t, result{"url": previewURL})
	checkTrust("trusted")
}
