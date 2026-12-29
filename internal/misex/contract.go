package misex

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/reidransom/pfly-cli/internal/auth"
)

const (
	TaskDeployPrepare  = "deploy-prepare"
	TaskDeployBuild    = "deploy-build"
	TaskDeployUpload   = "deploy-upload"
	TaskDeployFinalize = "deploy-finalize"
)

// Contract binds a review to the root tasks and managed project.toml.
// A generic provider has no repository assertion or Dash credential exchange.
type Contract struct {
	Managed     bool
	Repository  string
	Fingerprint string
	siteDir     string
}

// ReadRepository reads only the root repository assertion for sync. A missing
// file or declaration leaves the checkout unmanaged. Never run mise here.
func ReadRepository(root string) (string, error) {
	_, contract, err := readRootConfig(root)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return contract.Repository, err
}

// IsUnmanaged lets independent Git checks use origin when website tasks
// are incomplete. An unreadable or invalid repository declaration blocks it.
func IsUnmanaged(root string) bool {
	repository, err := ReadRepository(root)
	return err == nil && repository == ""
}

// ReadContract checks the entire deployment contract without starting mise,
// evaluating templates or loading configuration outside the root file.
func ReadContract(root string) (Contract, error) {
	p, err := readProject(root)
	if err != nil {
		return Contract{}, err
	}
	if p.Managed {
		if err := p.readTarget(root); err != nil {
			return Contract{}, err
		}
	} else if err := p.requireContract(); err != nil {
		return Contract{}, err
	}
	return p.Contract, nil
}

// CheckDeployTask accepts either complete root deployment contract.
func (c *Client) CheckDeployTask(_ context.Context, root string) error {
	_, err := ReadContract(root)
	return err
}

// ListTasks reports literal root declarations, never inherited tasks or aliases.
func (c *Client) ListTasks(_ context.Context, root string) ([]string, error) {
	p, err := readProject(root)
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(p.tasks)), nil
}

// Decode into maps to preserve exact TOML keys. Decoding into Go structs can
// match fields case-insensitively and hide competing declarations.
type table = map[string]any

type project struct {
	Contract
	tasks   map[string]table
	aliases map[string]string
}

func invalidContract(reason string) error {
	return newError(CodeMiseTasksFailed, ErrMiseTasksFailed, "Check the root mise.toml website tasks.", reason)
}

// After consuming the one permitted assertion, reject case aliases and
// misplaced declarations (including task environment overrides) even in sync.
func hasRepositoryOverride(value any) bool {
	switch v := value.(type) {
	case table:
		for key, child := range v {
			if strings.EqualFold(key, "PFLY_REPOSITORY") || hasRepositoryOverride(child) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if hasRepositoryOverride(child) {
				return true
			}
		}
	}
	return false
}

func readRootConfig(root string) (table, Contract, error) {
	path, err := rootMiseTOML(root)
	if err != nil {
		return nil, Contract{}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, Contract{}, invalidContract("Could not read the configuration.")
	}
	var config table
	if err := toml.Unmarshal(raw, &config); err != nil {
		// A TOML diagnostic can contain secrets and executable project code.
		return nil, Contract{}, invalidContract("Invalid TOML or duplicate declarations.")
	}
	// Only the root [env] table may assert a repository. Leave unrelated
	// environment validation to readProject so unmanaged sync stays Git-only.
	env, _ := config["env"].(table)
	value, found := env["PFLY_REPOSITORY"]
	delete(env, "PFLY_REPOSITORY")
	if hasRepositoryOverride(config) {
		return nil, Contract{}, invalidContract("Declare PFLY_REPOSITORY only once in the root [env] table.")
	}
	contract := Contract{Fingerprint: fmt.Sprintf("%x", sha256.Sum256(raw))}
	if found {
		repo, literal := value.(string)
		origin, site, exact := strings.Cut(repo, "/git/")
		if !literal || !exact || !auth.ValidDashOrigin(origin) || !auth.ValidRepositoryPath("/git/"+site) {
			return nil, Contract{}, invalidContract("Set PFLY_REPOSITORY to the literal canonical HTTPS repository URL in [env].")
		}
		contract.Managed, contract.Repository = true, repo
	}
	return config, contract, nil
}

func readProject(root string) (*project, error) {
	config, contract, err := readRootConfig(root)
	if err != nil {
		return nil, err
	}
	p := &project{
		Contract: contract,
		tasks:    make(map[string]table),
		aliases:  make(map[string]string),
	}
	if err := p.readDeclarations(config); err != nil {
		return nil, err
	}
	// An asserted site may never fall back to a partial or generic workflow,
	// even when the caller only wants to trust or install the project.
	if p.Managed {
		if err := p.requireContract(); err != nil {
			return nil, err
		}
	}
	// Even a generic status or preview must never dispatch deploy.
	if err := p.checkDependencies(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *project) readDeclarations(config table) error {
	if err := p.checkEnv(config["env"]); err != nil {
		return err
	}
	for _, field := range []string{"task_config", "extends", "includes", "include", "monorepo_root"} {
		if config[field] != nil {
			return invalidContract("Define website tasks directly in the root file without external task sources.")
		}
	}
	settings, _ := config["settings"].(table)
	if p.Managed && (config["env_file"] != nil || config["dotenv"] != nil || config["secrets"] != nil ||
		settings["env_file"] != nil || settings["env"] != nil) {
		return invalidContract("Managed tasks cannot load external environment assignments.")
	}
	tasks, ok := config["tasks"].(table)
	if !ok && config["tasks"] != nil {
		return invalidContract("Define tasks in the root [tasks] table.")
	}
	for name, value := range tasks {
		task, ok := value.(table)
		if !ok {
			// mise also supports [tasks] name = "..." or ["...", "..."].
			task = table{"run": value}
		}
		if err := p.checkEnv(task["env"]); err != nil {
			return err
		}
		for _, raw := range items(task["alias"]) {
			alias, ok := raw.(string)
			if !ok || !staticName(alias) || workflowTask(alias) || tasks[alias] != nil || p.aliases[alias] != "" {
				return invalidContract("Use unambiguous task aliases that do not replace website tasks.")
			}
			p.aliases[alias] = name
		}
		if workflowTask(name) {
			if (name == TaskDeploy && p.Managed) || (isPhase(name) && !p.Managed) {
				return invalidContract("Use deploy for a generic provider or PFLY_REPOSITORY with deploy-build for a managed website.")
			}
			if !rootTask(task) {
				return invalidContract("Define " + name + " with a run command in the root file.")
			}
		}
		p.tasks[name] = task
	}
	return nil
}

func (p *project) requireContract() error {
	required := []string{TaskPreview, TaskLocalStatus, TaskRemoteStatus}
	if p.Managed {
		// Historical transport tasks may remain declared but are never dispatched.
		required = []string{TaskPreview, TaskLocalStatus, TaskDeployBuild}
	} else if p.tasks[TaskDeploy] == nil {
		return newError(CodeMiseTasksFailed, errors.Join(ErrMiseTasksFailed, ErrDeployTaskMissing),
			"Ask the developer to add a deployment task to the website configuration.", "")
	}
	for _, name := range required {
		if p.tasks[name] == nil {
			return invalidContract("Define " + name + " in the root file.")
		}
	}
	return nil
}

func isPhase(name string) bool {
	switch name {
	case TaskDeployPrepare, TaskDeployBuild, TaskDeployUpload, TaskDeployFinalize:
		return true
	}
	return false
}

func workflowTask(name string) bool {
	return name == TaskPreview || name == TaskLocalStatus || name == TaskRemoteStatus || name == TaskDeploy || isPhase(name)
}

func items(value any) []any {
	if value == nil {
		return nil
	}
	if list, ok := value.([]any); ok {
		return list
	}
	return []any{value}
}

func rootTask(task table) bool {
	if task["file"] != nil || task["source"] != nil || task["extends"] != nil || task["global"] == true {
		return false
	}
	run := items(task["run"])
	for _, step := range run {
		switch step := step.(type) {
		case string:
			if strings.TrimSpace(step) == "" {
				return false
			}
		case table:
			if step["task"] == nil {
				return false
			}
		default:
			return false
		}
	}
	return len(run) > 0
}
