package misex

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/reidransom/pfly-cli/internal/execx"
)

func (p *project) workspaceEnv(root string, base []string) []string {
	env := make([]string, 0, len(base))
	for _, entry := range base {
		name, _, ok := strings.Cut(entry, "=")
		key := strings.ToUpper(name)
		if !ok || strings.HasPrefix(key, "PFLY_") || key == "R2WARE_PUBLISH_INTENT" {
			continue
		}
		if !p.Managed || execx.ToolVariable(name) {
			env = append(env, entry)
		}
	}
	// The project ceiling alone does not suppress global/system config or
	// file tasks in mise-tasks/, .mise/tasks/, etc. Disable those sources
	// explicitly so aliases and env from other files cannot change the run.
	env = execx.MergeEnv(env,
		"MISE_CONFIG_DIR="+os.DevNull,
		"MISE_GLOBAL_CONFIG_FILE="+filepath.Join(os.DevNull, "config.toml"),
		"MISE_SYSTEM_CONFIG_DIR="+os.DevNull,
		"MISE_SYSTEM_CONFIG_FILE="+filepath.Join(os.DevNull, "config.toml"),
		"MISE_OVERRIDE_CONFIG_FILENAMES=mise.toml",
		"MISE_OVERRIDE_TOOL_VERSIONS_FILENAMES=none",
		"MISE_TASK_DISABLE_PATHS="+root,
	)
	if p.Managed {
		env = execx.MergeEnv(env, "MISE_NO_HOOKS=true", "MISE_TASK_HISTORY=false", "MISE_TASK_LOGS=false")
	}
	if parent := filepath.Dir(root); parent != root {
		ceiling, _ := execx.EnvValue(env, "MISE_CEILING_PATHS")
		paths := append(filepath.SplitList(ceiling), parent)
		env = execx.MergeEnv(env, "MISE_CEILING_PATHS="+strings.Join(paths, string(os.PathListSeparator)))
	}
	return env
}
