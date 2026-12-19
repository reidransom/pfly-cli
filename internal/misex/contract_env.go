package misex

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/reidransom/pfly-cli/internal/execx"
)

// Never infer provider key names from the site's tools. The managed runtime
// gets only system paths, locale, trust state and mise's installation controls.
// In particular, never inherit mise's serialized activation environment.
func managedVariable(name string) bool {
	switch name {
	case "HOME", "USER", "LOGNAME", "SHELL", "PATH", "LANG", "LC_ALL", "LC_CTYPE", "TZ",
		"TMP", "TEMP", "TMPDIR", "SSL_CERT_FILE", "SSL_CERT_DIR",
		"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME",
		"MISE_DATA_DIR", "MISE_CACHE_DIR", "MISE_STATE_DIR", "MISE_TRUSTED_CONFIG_PATHS",
		"MISE_CEILING_PATHS", "MISE_PARANOID", "MISE_YES", "MISE_OFFLINE", "MISE_SELF_UPDATE_AVAILABLE",
		"MISE_AUTO_INSTALL", "MISE_TASK_RUN_AUTO_INSTALL", "MISE_EXEC_AUTO_INSTALL", "MISE_NOT_FOUND_AUTO_INSTALL",
		"GIT_TERMINAL_PROMPT", "GIT_NO_LAZY_FETCH", "GIT_OPTIONAL_LOCKS", "R2WARE_GIT_NO_BROWSER":
		return true
	}
	return false
}

func (p *project) workspaceEnv(root string, base []string) []string {
	env := make([]string, 0, len(base))
	for _, entry := range base {
		name, _, ok := strings.Cut(entry, "=")
		key := strings.ToUpper(name)
		if !ok || strings.HasPrefix(key, "PFLY_") || key == "R2WARE_PUBLISH_INTENT" {
			continue
		}
		if !p.Managed || managedVariable(name) {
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
