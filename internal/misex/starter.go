package misex

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"

	"github.com/reidransom/pfly-cli/internal/auth"
)

//go:embed starter/main.html
var mainPage string

//go:embed starter/placeholder.html
var placeholderPage string

// StarterFiles returns only the files to commit for one new Dash website branch.
func StarterFiles(origin, site, branch string) (map[string]string, error) {
	path := "/git/" + site + ".git"
	if !auth.ValidDashOrigin(origin) || !auth.ValidRepositoryPath(path) || strings.HasSuffix(site, "-") {
		return nil, errors.New("use the canonical Dash website repository URL")
	}
	var page string
	switch branch {
	case "main":
		page = mainPage
	case "placeholder":
		page = placeholderPage
	default:
		return nil, errors.New("unknown starter branch")
	}
	return map[string]string{
		"index.html": page,
		".gitignore": "_site/\n.env*\nmise.local.toml\n",
		"_config.yml": `exclude:
  - _site
  - mise.toml
  - mise.local.toml
  - mise.lock
  - project.toml
`,
		"mise.toml": fmt.Sprintf(`[tools]
"github:reidransom/jigyll" = { version = "1.19.0", matching = "jigyll" }

[env]
PFLY_REPOSITORY = %q

[tasks.preview]
run = "jigyll up --json"

[tasks.local-status]
run = "jigyll status --json"

[tasks.deploy-build]
run = "jigyll build -q >&2"
`, origin+path),
		"project.toml": fmt.Sprintf(`[takeoff.default]
url = %q
site = %q
directory = "./_site"
cdn_prefixes = []
`, origin, site),
	}, nil
}
