package misex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const commonTasks = `[tasks.preview]
run = "true"
[tasks.local-status]
run = "true"
[tasks.remote-status]
run = "true"
`

const genericConfig = commonTasks + `[tasks.deploy]
run = "true"
`

const managedConfig = `[env]
PFLY_REPOSITORY = "https://r2ware.dev/git/test.git"
` + commonTasks + `[tasks.deploy-prepare]
run = "true"
[tasks.deploy-build]
run = "true"
[tasks.deploy-upload]
run = "true"
[tasks.deploy-finalize]
run = "true"
`

func genericRoot(t *testing.T) string {
	t.Helper()
	return contractRoot(t, genericConfig)
}

func managedRoot(t *testing.T) string {
	t.Helper()
	return contractRoot(t, managedConfig)
}

func contractRoot(t *testing.T, text string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "mise.toml"), []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
	if repository, err := ReadRepository(root); err == nil && repository != "" {
		origin, site, _ := strings.Cut(repository, "/git/")
		writeTarget(t, root, origin, strings.TrimSuffix(site, ".git"))
	}
	return root
}

func writeTarget(t *testing.T, dir, origin, site string) {
	t.Helper()
	cfg := fmt.Sprintf("[takeoff.default]\nsite = %q\nurl = %q\ndirectory = './_site'\n", site, origin)
	if err := os.WriteFile(filepath.Join(dir, "project.toml"), []byte(cfg), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestReadRepository(t *testing.T) {
	const repository = "https://test.r2ware.dev:8443/git/my-site.git"
	const assertion = "[env]\nPFLY_REPOSITORY = '" + repository + "'\n"
	root := t.TempDir()
	if got, err := ReadRepository(root); err != nil || got != "" {
		t.Fatalf("absent file: %q, %v", got, err)
	}
	for _, config := range []string{"[tools]\n", "[[env]]\nLOCAL_ONLY = 'yes'\n"} {
		if got, err := ReadRepository(contractRoot(t, config)); err != nil || got != "" {
			t.Fatalf("unmanaged %q: %q, %v", config, got, err)
		}
	}
	for _, config := range []string{assertion, assertion + "[tasks.deploy]\nrun = []\n"} {
		site := contractRoot(t, config)
		if got, err := ReadRepository(site); err != nil || got != repository {
			t.Fatalf("repository without website tasks: %q, %v", got, err)
		}
		if _, err := ReadContract(site); !errors.Is(err, ErrMiseTasksFailed) {
			t.Fatalf("incomplete contract accepted: %v", err)
		}
	}
	if err := os.Symlink(filepath.Join(managedRoot(t), "mise.toml"), filepath.Join(root, "mise.toml")); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadRepository(root); got != "" || !errors.Is(err, ErrMissingMiseTOML) || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("symlink treated as absent or valid: %q, %v", got, err)
	}
	for name, config := range map[string]string{
		"invalid TOML":  "[env\n",
		"empty":         "[env]\nPFLY_REPOSITORY = ''",
		"non-string":    "[env]\nPFLY_REPOSITORY = false",
		"template":      "[env]\nPFLY_REPOSITORY = '{{env.URL}}'",
		"duplicate":     assertion + "PFLY_REPOSITORY = 'private-value'",
		"case conflict": assertion + "pfly_repository = 'private-value'",
		"wrong case":    strings.ToLower(assertion),
		"noncanonical":  strings.Replace(assertion, ":8443", ":443", 1),
		"misplaced":     "PFLY_REPOSITORY = 'private-value'",
		"task override": assertion + "[tasks.x.env]\nPFLY_REPOSITORY = 'private-value'",
		"array":         strings.Replace(assertion, "[env]", "[[env]]", 1),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ReadRepository(contractRoot(t, config))
			if got != "" || !errors.Is(err, ErrMiseTasksFailed) || strings.Contains(err.Error(), "private-value") {
				t.Fatalf("unsafe lookup: %q, %v", got, err)
			}
		})
	}
}

func TestReadContractDoesNotRunMise(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "executed")
	root := contractRoot(t, "[env]\nTEST = '''{{exec(command=\"touch "+sentinel+"\")}}'''\n"+genericConfig+
		"[tasks.unrelated]\nrun = 'echo harmless'\nalias = 'other'\n")
	runner := &fakeRunner{}
	client := New(Options{Runner: runner})
	tasks, err := client.ListTasks(t.Context(), root)
	if err != nil || !slices.Equal(tasks, []string{"deploy", "local-status", "preview", "remote-status", "unrelated"}) {
		t.Fatalf("ListTasks = %v, %v", tasks, err)
	}
	if err := client.CheckDeployTask(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	generic, err := ReadContract(root)
	if err != nil || generic.Managed || generic.Repository != "" || generic.Fingerprint == "" {
		t.Fatalf("generic contract = %+v, %v", generic, err)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) || len(runner.calls) != 0 {
		t.Fatalf("project executed during discovery: err=%v, calls=%d", err, len(runner.calls))
	}

	url := "https://test.r2ware.dev:8443/git/my-site.git"
	text := strings.Replace(managedConfig, "https://r2ware.dev/git/test.git", url, 1)
	managed, err := ReadContract(contractRoot(t, text))
	if err != nil || !managed.Managed || managed.Repository != url || managed.Fingerprint == "" {
		t.Fatalf("managed contract = %+v, %v", managed, err)
	}
	changed, err := ReadContract(contractRoot(t, text+"# changed\n"))
	if err != nil || changed == managed {
		t.Fatalf("changed contract = %+v, %v", changed, err)
	}
}

func TestRootTaskSources(t *testing.T) {
	parent := genericRoot(t)
	root := filepath.Join(parent, "site")
	if err := os.MkdirAll(filepath.Join(root, "mise-tasks"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"mise.local.toml", "mise-tasks/deploy"} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(genericConfig), 0755); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "mise.toml")
	if err := os.WriteFile(path, []byte(commonTasks), 0644); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{}
	client := New(Options{Runner: runner})
	err := client.CheckDeployTask(t.Context(), root)
	if !errors.Is(err, ErrDeployTaskMissing) || !errors.Is(err, ErrMiseTasksFailed) || len(runner.calls) != 0 {
		t.Fatalf("inherited task accepted: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(parent, "mise.toml"), path); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadContract(root); !errors.Is(err, ErrMissingMiseTOML) {
		t.Fatalf("symlink accepted: %v", err)
	}
}

func TestInvalidContracts(t *testing.T) {
	for name, text := range map[string]string{
		"settings environment file":    "[settings]\nenv_file = '.env'\n" + managedConfig,
		"missing common task":          strings.Replace(genericConfig, "local-status", "status", 1),
		"generic missing deploy":       commonTasks,
		"missing assertion":            managedConfig[strings.Index(managedConfig, "[tasks.preview]"):],
		"missing build":                strings.Replace(managedConfig, "deploy-build", "other", 1),
		"assertion with single deploy": "[env]\nPFLY_REPOSITORY = 'https://r2ware.dev/git/test.git'\n" + genericConfig,
		"mixed deployments":            managedConfig + "[tasks.deploy]\nrun = 'true'\n",
		"external source":              strings.Replace(genericConfig, "[tasks.deploy]", "[tasks.deploy]\nfile = './deploy'", 1),
		"external inheritance":         strings.Replace(managedConfig, "[tasks.preview]", "[tasks.preview]\nextends = 'other'", 1),
		"included source":              "[task_config]\nincludes = ['other.toml']\n" + managedConfig,
		"empty task":                   strings.Replace(genericConfig, `run = "true"`, "run = []", 1),
		"alias replacement":            genericConfig + "[tasks.other]\nalias = 'deploy'\nrun = 'true'\n",
		"aliased phase":                genericConfig + "[tasks.other]\nalias = ['deploy-build']\nrun = 'true'\n",
		"duplicate assertion":          "[env]\nPFLY_REPOSITORY = 'private-value'\nPFLY_REPOSITORY = 'dup'\n" + genericConfig,
		"dynamic assertion":            strings.Replace(managedConfig, "https://r2ware.dev/git/test.git", "{{env.URL}}", 1),
		"conflicting case":             strings.Replace(managedConfig, "[env]", "[env]\npfly_repository = 'other'", 1),
		"multiple env tables":          strings.Replace(managedConfig, "[env]", "[[env]]", 1),
		"non-string assertion":         strings.Replace(managedConfig, `"https://r2ware.dev/git/test.git"`, "false", 1),
		"generic task assertion":       genericConfig + "env.PFLY_REPOSITORY = 'https://r2ware.dev/git/test.git'\n",
		"redeclared task":              genericConfig + "[tasks.deploy]\nrun = 'private-value'\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ReadContract(contractRoot(t, text))
			if !errors.Is(err, ErrMiseTasksFailed) || strings.Contains(err.Error(), "private-value") {
				t.Fatalf("unexpected contract validation error: %v", err)
			}
		})
	}
	for _, bad := range []string{
		"https://r2ware.dev/git/site.git ", "ssh://r2ware.dev/git/test.git", "https://fake-r2ware.dev/git/test.git",
		"https://r2ware.dev/git/test.git?", "https://r2ware.dev/git/test.git#frag", "https://user@r2ware.dev/git/test.git",
		"https://r2ware.dev:443/git/test.git", "https://r2ware.dev:98765/git/test.git", "https://r2ware.dev/git/%73ite.git",
		"https://r2ware.dev/git/../test.git", "https://r2ware.dev/git/test", "https://r2ware.dev/git/Test.git",
	} {
		text := strings.Replace(managedConfig, "https://r2ware.dev/git/test.git", bad, 1)
		if _, err := ReadContract(contractRoot(t, text)); !errors.Is(err, ErrMiseTasksFailed) {
			t.Errorf("accepted invalid repository %q", bad)
		}
	}
}

func TestGenericStatusCannotDispatchDeploy(t *testing.T) {
	for _, name := range []string{TaskPreview, TaskLocalStatus, TaskRemoteStatus} {
		header := "[tasks." + name + "]"
		text := strings.Replace(genericConfig, header, header+"\ndepends = ['check']", 1)
		text += "[tasks.check]\nrun = 'true'\ndepends_post = ['deploy']\n"
		if _, err := ReadContract(contractRoot(t, text)); !errors.Is(err, ErrMiseTasksFailed) {
			t.Errorf("accepted %s dispatching deploy", name)
		}
	}
}

func TestManagedDependencyBoundaries(t *testing.T) {
	add := func(task, fields string) string {
		header := "[tasks." + task + "]"
		return strings.Replace(managedConfig, header, header+"\n"+fields, 1)
	}
	for name, text := range map[string]string{
		"credential to build":           add(TaskDeployPrepare, "depends = ['deploy-build']"),
		"credential to helper":          add(TaskDeployUpload, "depends = ['helper']") + "[tasks.helper]\nrun = 'true'\n",
		"credential to post dependency": add(TaskDeployFinalize, "depends_post = 'deploy-build'"),
		"status to preview":             add(TaskRemoteStatus, "depends = ['preview']"),
		"local to status":               add(TaskLocalStatus, "depends = [['remote-status', 'foo']]"),
		"build to upload":               add(TaskDeployBuild, "wait_for = ['deploy-upload']"),
		"indirect credential":           add(TaskDeployBuild, "depends = 'helper'") + "[tasks.helper]\nrun = 'true'\ndepends_post = ['deploy-prepare']\n",
		"indirect inline":               add(TaskPreview, "depends = [{task = 'helper'}]") + "[tasks.helper]\nrun = [{task = 'remote-status'}]\n",
		"aliased credential":            strings.Replace(add(TaskDeployFinalize, "alias = ['finish']"), "[tasks.deploy-build]", "[tasks.deploy-build]\ndepends = ['finish']", 1),
		"dynamic":                       add(TaskDeployBuild, "depends = ['{{env.TASK}}']"),
		"pattern":                       add(TaskPreview, "depends = ['deploy-*']"),
		"missing":                       add(TaskDeployBuild, "depends = ['missing']"),
		"cycle":                         add(TaskPreview, "depends = ['helper']") + "[tasks.helper]\nrun = 'true'\ndepends = 'helper'\n",
		"external helper":               add(TaskDeployBuild, "depends = 'helper'") + "[tasks.helper]\nfile = 'other'\n",
		"inline env":                    add(TaskDeployBuild, "depends = 'helper'") + "[tasks.helper]\nrun = [{task = 'test', env = { PFLY_BRANCH = 'main' }}]\n[tasks.test]\nrun = 'true'\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadContract(contractRoot(t, text)); !errors.Is(err, ErrMiseTasksFailed) {
				t.Fatalf("accepted unsafe graph: %v", err)
			}
		})
	}
	valid := add(TaskDeployBuild, "depends = [['compile', '--quiet']]") + `
[tasks.build]
alias = ['compile']
run = ['go build ./...']
[tasks.check]
depends = ['build']
run = 'true'
[tasks.pages-build]
env.GITHUB_PAGES_IMAGE = 'example'
run = 'echo {{env.GITHUB_PAGES_IMAGE}}'
`
	if _, err := ReadContract(contractRoot(t, valid)); err != nil {
		t.Fatalf("safe root helper and unrelated tasks: %v", err)
	}
}

func TestManagedOverridesStopBeforeTrustOrInstall(t *testing.T) {
	for _, field := range []string{
		"PFLY_API_TOKEN", "PFLY_GRANT_ID", "PFLY_UPLOAD_ID", "PFLY_BRANCH", "PFLY_NEW_FIELD",
		"R2WARE_PUBLISH_INTENT", "TAKEOFF_API_TOKEN", "DASH_API_TOKEN", "MY_HOST_API_KEY",
		"HOST_TOKEN", "AWS_SECRET_ACCESS_KEY", "MISE_ENV_FILE", "_.file", "_.source", "mise.file",
	} {
		for _, config := range []string{
			strings.Replace(managedConfig, "[env]", "[env]\n"+field+" = 'private-value'", 1),
			managedConfig + "env." + field + " = 'private-value'\n",
		} {
			runner := &fakeRunner{}
			m := New(Options{Runner: runner})
			root := contractRoot(t, config)
			err := m.PrepareWorkspace(t.Context(), root)
			if err == nil || strings.Contains(err.Error(), "private-value") || len(runner.calls) != 0 {
				t.Fatalf("unsafe %s reached mise or diagnostics: %v, %d calls", field, err, len(runner.calls))
			}
			if err := m.CheckStatusTrust(t.Context(), root, DefaultTaskTimeout); err == nil || len(runner.calls) != 0 {
				t.Fatalf("unsafe %s reached status: %v", field, err)
			}
		}
	}
}

func TestTaskJSONRejectsNestedDuplicates(t *testing.T) {
	for _, text := range []string{
		`{"url":"a","url":"b"}`, `{"url":"a","URL":"b"}`, `{"url":"a","\u0075rl":"b"}`,
		`{"live_website":{"url":"a","url":"b"}}`, `{"a":[{"id":"a","id":"b"}]}`,
	} {
		if err := decodeStrictJSONObject(text, new(any)); err == nil {
			t.Fatalf("accepted %s", text)
		}
	}
}
