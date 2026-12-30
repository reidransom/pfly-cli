package misex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func TestStarterContract(t *testing.T) {
	const origin = "https://sandbox.r2ware.dev:8443"
	for branch, marker := range map[string]string{"main": "Welcome to your website", "placeholder": "Coming Soon"} {
		t.Run(branch, func(t *testing.T) {
			root := t.TempDir()
			files, err := StarterFiles(origin, "new-site", branch)
			if err != nil {
				t.Fatal(err)
			}
			for name, text := range files {
				if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0644); err != nil {
					t.Fatal(err)
				}
			}
			contract, err := ReadContract(root)
			if err != nil || !contract.Managed || contract.Repository != origin+"/git/new-site.git" {
				t.Fatalf("managed contract: %+v, %v", contract, err)
			}
			var project struct {
				Takeoff struct {
					Default struct{ URL, Site, Directory string }
				}
			}
			if err := toml.Unmarshal([]byte(files["project.toml"]), &project); err != nil {
				t.Fatal(err)
			}
			target := project.Takeoff.Default
			if target.URL != origin || target.Site != "new-site" || target.Directory != "./_site" {
				t.Fatalf("wrong Takeoff target: %+v", target)
			}
			if !strings.Contains(files["index.html"], "<h1>"+marker+"</h1>") {
				t.Fatalf("wrong homepage for %s", branch)
			}
		})
	}
}

func TestStarterSiteLabel(t *testing.T) {
	for _, site := range []string{"1", strings.Repeat("a", 63)} {
		if _, err := StarterFiles("https://r2ware.dev", site, "main"); err != nil {
			t.Fatal(err)
		}
	}
	for _, site := range []string{"", "demo-", "-demo", "Demo", "a_b", strings.Repeat("a", 64)} {
		if _, err := StarterFiles("https://r2ware.dev", site, "main"); err == nil {
			t.Fatalf("accepted site %q", site)
		}
	}
}

func TestStarterRejectsInvalidIdentity(t *testing.T) {
	for _, args := range [][3]string{
		{"https://user@r2ware.dev", "site", "main"},
		{"https://example.org", "site", "main"},
		{"https://r2ware.dev", "site/other", "main"},
		{"https://r2ware.dev", "site\n", "main"},
		{"https://r2ware.dev", "site", "preview"},
	} {
		if _, err := StarterFiles(args[0], args[1], args[2]); err == nil {
			t.Fatalf("accepted invalid starter: %q", args)
		}
	}
}
