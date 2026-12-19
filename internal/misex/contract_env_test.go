package misex

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
)

func TestWorkspaceSpecKeepsGenericCredentialsIndependent(t *testing.T) {
	env := []string{
		"HOSTING=fixture", "MY_API_KEY=provider", "TAKEOFF_API_TOKEN=standalone", "DASH_API_TOKEN=legacy",
		"PFLY_API_TOKEN=grant", "PFLY_GRANT_ID=internal", "PFLY_OTHER=value", "R2WARE_PUBLISH_INTENT=private",
	}
	client := New(Options{Env: env})
	spec, err := client.workspaceSpec(genericRoot(t), "run", TaskDeploy)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range env {
		name, value, _ := strings.Cut(e, "=")
		want := !strings.HasPrefix(name, "PFLY_") && name != "R2WARE_PUBLISH_INTENT"
		if got, ok := execx.EnvValue(spec.Env, name); ok != want || ok && got != value {
			t.Errorf("unexpected generic environment entry for %s", name)
		}
	}
}

func TestManagedWorkspaceUsesCleanEnvironmentWithRealMise(t *testing.T) {
	mise, err := exec.LookPath("mise")
	if err != nil {
		t.Skip("mise not available on PATH")
	}
	home, base := t.TempDir(), t.TempDir()
	root := filepath.Join(base, "site")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0755); err != nil {
			t.Fatal(err)
		}
	}

	// Capture the actual environment before mise reads any configuration.
	wrapper := filepath.Join(home, "mise-wrapper")
	write(wrapper, fmt.Sprintf(`#!/bin/sh
set -eu
env > "$HOME/mise-$1"
exec "%s" "$@"
`, mise))
	write(filepath.Join(home, ".config/mise/config.toml"), "[env]\nCUSTOM = 'ambient'\n")
	write(filepath.Join(home, ".config/mise/conf.d/global.toml"), "[env]\nDASH_API_TOKEN = 'ambient'\n")
	write(filepath.Join(base, "mise.toml"), "[env]\nTAKEOFF_API_TOKEN = 'ambient'\n")
	write(filepath.Join(root, "mise.local.toml"), "[tasks.preview]\nrun = 'exit 99'\n")
	write(filepath.Join(root, "mise-tasks/other"), "#!/bin/sh\n#MISE alias='preview'\nexit 97\n")
	write(filepath.Join(root, "project.toml"), "invalid provider config {{{")
	config := strings.Replace(managedConfig, `[tasks.preview]
run = "true"`, `[tasks.preview]
run = '''
env > "$HOME/preview"
echo '{"url":"http://localhost:4012"}'
'''`, 1)
	config = strings.Replace(config, `[tasks.local-status]
run = "true"`, `[tasks.local-status]
run = '''
env > "$HOME/local-status"
echo '{"running":false}'
'''`, 1)
	write(filepath.Join(root, "mise.toml"), config)

	env := []string{
		"HOME=" + home, "PATH=" + os.Getenv("PATH"), "TMPDIR=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"MISE_OFFLINE=true", "MISE_SELF_UPDATE_AVAILABLE=false", "MISE_TRUSTED_CONFIG_PATHS=",
		"MISE_YES=false", "MISE_AUTO_INSTALL=false", "MISE_TASK_RUN_AUTO_INSTALL=false",
		"MISE_EXEC_AUTO_INSTALL=false", "MISE_NOT_FOUND_AUTO_INSTALL=false",
		"PFLY_API_TOKEN=ambient", "PFLY_GRANT_ID=ambient", "PFLY_OTHER=ambient", "PFLY_BRANCH=ambient",
		"PFLY_REPOSITORY=ambient", "TAKEOFF_API_TOKEN=ambient", "DASH_API_TOKEN=ambient",
		"R2WARE_PUBLISH_INTENT=ambient", "AWS_SECRET_ACCESS_KEY=ambient", "CUSTOM=ambient",
		"MISE_ENV_FILE=ambient", "MISE_CONFIG_FILE=ambient", "MISE_SYSTEM_CONFIG_FILE=ambient",
		"MISE_LOG_LEVEL=ambient", "__MISE_DIFF=ambient", "BASH_ENV=ambient",
	}
	client := New(Options{Env: env, MisePath: wrapper})
	if err := client.PrepareWorkspace(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	if err := client.CheckStatusTrust(t.Context(), root, DefaultTaskTimeout); err != nil {
		t.Fatal(err)
	}
	if _, err := client.RunPreview(t.Context(), root, DefaultTaskTimeout); err != nil {
		t.Fatal(err)
	}
	if _, err := client.RunLocalStatus(t.Context(), root, DefaultTaskTimeout); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"mise-trust", "mise-install", "mise-run", "preview", "local-status"} {
		data, err := os.ReadFile(filepath.Join(home, file))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "ambient") {
			t.Errorf("%s inherited an ambient secret or configuration", file)
		}
		child := strings.Split(string(data), "\n")
		for key, value := range map[string]string{
			"HOME": home, "TMPDIR": home, "MISE_TASK_RUN_AUTO_INSTALL": "false", "MISE_OFFLINE": "true", "MISE_YES": "false",
		} {
			if got, ok := execx.EnvValue(child, key); !ok || got != value {
				t.Errorf("%s did not preserve %s", file, key)
			}
		}
	}
}
