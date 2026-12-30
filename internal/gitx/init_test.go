package gitx

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitWebsiteRequiresGuardedSmartHTTP(t *testing.T) {
	g := newTestGitEnv(t)
	dir := t.TempDir()
	bare, target := filepath.Join(dir, "site.git"), filepath.Join(dir, "site")
	g.runGit(dir, "init", "--bare", "--initial-branch=main", bare)
	g.runGit(bare, "config", "receive.advertisePushOptions", "true")
	if err := g.client.InitWebsite(t.Context(), target, bare, map[string]string{"page": "main"}, map[string]string{"page": "soon"}); err == nil {
		t.Fatal("accepted a bare Git remote")
	}
	if got := g.runGit(bare, "for-each-ref"); got != "" {
		t.Fatalf("partial initialization: %s", got)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("left a partial local checkout")
	}
}

func TestInitReceiveCapabilities(t *testing.T) {
	packet := func(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }
	const caps = "atomic push-options walgit-require-empty"
	header := packet("# service=git-receive-pack\n") + "0000"
	ref := strings.Repeat("0", 40) + " capabilities^{}\x00"
	valid := header + packet(ref+caps+"\n") + "0000"
	if !guardedAdvertisement(strings.NewReader(valid)) {
		t.Fatal("unrecognized unborn advertisement")
	}
	for _, bad := range []string{
		header + packet(ref+"atomic push-options agent=walgit-require-empty") + "0000",
		header + packet(ref+"atomic walgit-require-empty") + "0000",
		header + packet(ref+"push-options walgit-require-empty") + "0000",
		header + packet(ref+"atomic push-options") + packet(caps) + "0000",
		strings.Replace(valid, "receive-pack", "upload-pack", 1),
		strings.TrimSuffix(valid, "0000"),
	} {
		if guardedAdvertisement(strings.NewReader(bad)) {
			t.Errorf("accepted %q", bad)
		}
	}
}
