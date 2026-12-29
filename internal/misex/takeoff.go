package misex

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/execx"
)

// The build's literal dir selects the one project.toml used for all four
// Takeoff commands. Never evaluate a task to discover a target.
func (p *project) readTarget(root string) error {
	dir, ok := literalDir(p.tasks[TaskDeployBuild]["dir"], ".")
	if !ok || !within(root, dir) {
		return invalidContract("Use a literal deploy-build directory within the website.")
	}
	p.siteDir = dir
	siteRoot := filepath.Join(root, dir)
	path := filepath.Join(siteRoot, "project.toml")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return invalidContract("Place project.toml in the deploy-build directory.")
	}
	raw, err := os.ReadFile(path)
	var config table
	if err != nil || toml.Unmarshal(raw, &config) != nil {
		return invalidContract("Could not read project.toml.")
	}
	targets, _ := config["takeoff"].(table)
	target, _ := targets["default"].(table)
	origin, slug, _ := strings.Cut(p.Repository, "/git/")
	slug = strings.TrimSuffix(slug, ".git")
	// Takeoff also accepts [takeoff] default = "https://origin/slug".
	short, _ := targets["default"].(string)
	url := target["url"]
	if strings.TrimSuffix(short, "/") != origin+"/"+slug &&
		(target["site"] != slug || url != nil && url != origin && url != origin+"/") {
		return invalidContract("Match the default Takeoff site and service to PFLY_REPOSITORY.")
	}
	output, ok := literalDir(target["directory"], "_site")
	if !ok || output == "." || !within(siteRoot, output) {
		return invalidContract("Use a build output directory within the website.")
	}
	p.Fingerprint += fmt.Sprintf(":%x", sha256.Sum256(raw))
	return nil
}

func literalDir(value any, fallback string) (string, bool) {
	if value == nil {
		return fallback, true
	}
	dir, ok := value.(string)
	if !ok || !filepath.IsLocal(dir) || strings.ContainsAny(dir, "{}$~\\\x00") || strings.Contains("/"+dir+"/", "/../") {
		return "", false
	}
	return filepath.Clean(dir), true
}

// Reject symlinked components, even inside the tree. The output directory
// need not exist yet when preparing a clean checkout.
func within(root, dir string) bool {
	for part := range strings.SplitSeq(dir, "/") {
		root = filepath.Join(root, part)
		info, err := os.Lstat(root)
		if os.IsNotExist(err) {
			return true
		}
		if err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}

// PinTakeoff checks the original checkout before running any website code.
// Each subsequent invocation must resolve to the same installation, including
// when the build runs in a different, temporary checkout.
func (c *Client) PinTakeoff(root string) error {
	_, _, err := c.resolveTakeoff(root)
	return err
}

func (c *Client) resolveTakeoff(root string) (string, string, error) {
	root, err := filepath.Abs(root)
	if err == nil {
		root, err = filepath.EvalSymlinks(root)
	}
	if err != nil {
		return "", "", errors.New("invalid website directory")
	}
	binary, err := c.takeoffBinary.Resolve(c.runner, c.env, root, "takeoff")
	return binary, root, err
}

// Command flags take precedence over project.toml. --expect-site additionally
// requires Takeoff's own parser to agree with our verified repository assertion.
func (c *Client) takeoff(root string, contract Contract, command, origin, site, token, branch, upload string) (execx.Spec, error) {
	if !contract.Managed || contract.Repository != origin+"/git/"+site+".git" ||
		!auth.ValidDashOrigin(origin) || !auth.ValidHostingToken(token) {
		return execx.Spec{}, errors.New("invalid hosting credential or website")
	}
	binary, root, err := c.resolveTakeoff(root)
	if err != nil {
		return execx.Spec{}, err
	}
	args := []string{command, "--json", "--api-key-env", "PFLY_API_TOKEN", "--url", origin, "--expect-site", site}
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	if upload != "" {
		args = append(args, "--upload", upload)
	}
	env := []string{}
	if ca, ok := execx.EnvValue(c.env, "SSL_CERT_FILE"); ok && ca != "" {
		path, err := filepath.EvalSymlinks(ca)
		if err != nil || !filepath.IsAbs(path) || strings.HasPrefix(path, root+"/") {
			return execx.Spec{}, errors.New("use a trusted TLS certificate file outside the website")
		}
		env = append(env, "SSL_CERT_FILE="+path)
	}
	return execx.Spec{
		Name: binary, Dir: filepath.Join(root, contract.siteDir), Args: args,
		Env: env, ExtraEnv: []string{"PFLY_API_TOKEN=" + token}, CaptureLimit: deployOutputLimit,
	}, nil
}
