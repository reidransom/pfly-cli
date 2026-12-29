package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

func (f *shareFixture) addFallback() string {
	f.t.Helper()
	website := filepath.Join(f.t.TempDir(), "website.git")
	f.git("clone", "--bare", f.bare, website)
	f.git("remote", "add", "pfly", website)
	return website
}

const dashSite = serviceOrigin + "/git/site.git"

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
