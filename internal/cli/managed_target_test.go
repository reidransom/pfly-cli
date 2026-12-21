package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/gitx"
)

func (f *shareFixture) addFallback() string {
	f.t.Helper()
	website := filepath.Join(f.t.TempDir(), "website.git")
	f.git("clone", "--bare", f.bare, website)
	f.git("remote", "add", "pfly", website)
	return website
}

func TestShareManagedFallback(t *testing.T) {
	f := newShareFixture(t, "draft")
	f.git("push", "--set-upstream", "origin", "draft")
	website := f.addFallback()
	managedFixture(f)
	before := runGitOrFail(t, f.env, f.bare, "show-ref")
	r := &approvalRunner{f: f, pfly: website, share: true}
	if code, out, diag := r.run("--json"); code != 0 || r.pushes != 1 || r.deployments != 1 {
		t.Fatalf("share exit %d: %s %s", code, out, diag)
	}
	if runGitOrFail(t, f.env, website, "rev-parse", "draft") != f.git("rev-parse", "HEAD") ||
		runGitOrFail(t, f.env, f.bare, "show-ref") != before || f.git("rev-parse", "origin/draft") != f.base ||
		f.git("rev-parse", "--abbrev-ref", "@{upstream}") != "origin/draft" {
		t.Fatal("share did not isolate the website remote and preserve the forge upstream")
	}
}

func TestManagedTarget(t *testing.T) {
	const path = "/git/site-1.git"
	for _, origin := range []string{"https://r2ware.dev", "https://dev.team.r2ware.dev", "https://team.r2ware.dev:8443"} {
		dest := origin + path
		target, err := managedTarget(dest, dest)
		if err != nil || target.Origin != origin || target.Slug != "site-1" || target.Raw != dest || target.RepoURL != dest {
			t.Errorf("unexpected target for %q: %+v %v", dest, target, err)
		}
	}
	for _, dest := range []string{
		"", "site", "/tmp/site.git", "git@src.r2ware.dev:reid/site.git", "ssh://src.r2ware.dev/git/site.git",
		"http://r2ware.dev" + path, "HTTPS://r2ware.dev" + path, "https://R2WARE.dev" + path,
		"https://r2ware.dev.example.org" + path, "https://notr2ware.dev" + path, "https://r2ware.dev." + path,
		"https://.r2ware.dev" + path, "https://team..r2ware.dev" + path, "https://-team.r2ware.dev" + path,
		"https://r2ware.dev:" + path, "https://r2ware.dev:443" + path, "https://r2ware.dev:080" + path,
		"https://r2ware.dev:0" + path, "https://r2ware.dev:65536" + path, "https://r2ware.dev:abc" + path,
		"https://user:secret@r2ware.dev" + path, "https://@r2ware.dev" + path, " https://r2ware.dev" + path,
		dashSite + " ", dashSite + "#", dashSite + "?", dashSite + "?secret", dashSite + "/",
		"https://r2ware.dev/git/site", "https://r2ware.dev/git/-site.git", "https://r2ware.dev/git/Site.git",
		"https://r2ware.dev/git/" + strings.Repeat("s", 65) + ".git", "https://r2ware.dev/git/%73ite.git",
		"https://r2ware.dev/foo/../git/site.git", "https://r2ware.dev/git//site.git",
	} {
		target, err := managedTarget(dest, dest)
		if err == nil || target.Origin != "" || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "HTTPS") {
			t.Errorf("invalid target %q: %+v %v", dest, target, err)
		}
	}
	for _, assertion := range []string{"", dashSite + "/", "https://r2ware.dev/git/site.git", "https://team.r2ware.dev:8443/git/site.git", "https://team.r2ware.dev/git/other.git"} {
		if _, err := managedTarget(dashSite, assertion); err == nil {
			t.Errorf("accepted mismatched assertion %q", assertion)
		}
	}
}

func TestApprovalRequiresUnchangedDestination(t *testing.T) {
	f, app, w := reviewFixture(t)
	runner := &approvalRunner{Runner: app.Runner, f: f, mode: "ordinary"}
	app.Runner = runner
	f.git("remote", "set-url", "origin", dashSite)
	s, err := w.git.Snapshot(t.Context(), f.dir)
	if err != nil {
		t.Fatal(err)
	}
	target, err := managedTarget(dashSite, dashSite)
	if err != nil {
		t.Fatal(err)
	}
	p := &publishPlan{source: s, destination: dashSite, dash: target}
	for _, dest := range []string{strings.TrimSuffix(dashSite, ".git"), dashSite + "?secret"} {
		f.git("remote", "set-url", "origin", dest)
		if _, err := app.approvePublish(t.Context(), w, p); err == nil || runner.approvals != 0 ||
			translateError(err, "", "").Code != gitx.CodeWorkspaceChanged || strings.Contains(err.Error(), "secret") {
			t.Fatalf("approval after destination change: %v", err)
		}
	}
}
