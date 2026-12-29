package execx

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ToolVariable permits tool discovery and managed website tasks without inheriting
// provider credentials or mise's serialized activation environment.
func ToolVariable(name string) bool {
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

// EffectivePath returns a PATH string with ~/.local/bin and mise shims prepended
// in priority order without duplicates.
func EffectivePath(home, miseDataDir, xdgDataHome, currentPath string) string {
	var localBin string
	if home != "" {
		localBin = filepath.Join(home, ".local", "bin")
	}

	miseShims := MiseShimsDir(home, miseDataDir, xdgDataHome)

	var candidates []string
	if localBin != "" {
		candidates = append(candidates, localBin)
	}
	if miseShims != "" {
		candidates = append(candidates, miseShims)
	}
	if currentPath != "" {
		candidates = append(candidates, filepath.SplitList(currentPath)...)
	}

	seen := make(map[string]struct{}, len(candidates))
	result := make([]string, 0, len(candidates))
	for _, entry := range candidates {
		if entry == "" {
			continue
		}
		clean := filepath.Clean(entry)
		if _, exists := seen[clean]; exists {
			continue
		}
		seen[clean] = struct{}{}
		result = append(result, clean)
	}

	return strings.Join(result, string(os.PathListSeparator))
}

// MiseShimsDir returns the shim directory for the effective mise data location.
func MiseShimsDir(home, miseDataDir, xdgDataHome string) string {
	switch {
	case miseDataDir != "":
		return filepath.Join(miseDataDir, "shims")
	case xdgDataHome != "":
		return filepath.Join(xdgDataHome, "mise", "shims")
	case home != "":
		return filepath.Join(home, ".local", "share", "mise", "shims")
	default:
		return ""
	}
}

// LookPathIn searches for an executable named file in the directories named by pathEnv.
func LookPathIn(file, pathEnv string) (string, error) {
	if file == "" {
		return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
	}
	if strings.ContainsRune(file, os.PathSeparator) || strings.ContainsRune(file, '/') {
		if isExecutableFile(file) {
			return file, nil
		}
		return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
	}

	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, file)
		if isExecutableFile(candidate) {
			return candidate, nil
		}
	}
	return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	if info.IsDir() {
		return false
	}
	return info.Mode()&0o111 != 0
}

// MergeEnv returns a copy of base with KEY=VALUE entries in overrides replacing existing keys
// or appending new ones.
func MergeEnv(base []string, overrides ...string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	index := make(map[string]int, len(base)+len(overrides))

	apply := func(entry string) {
		k, _, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			return
		}
		if idx, exists := index[k]; exists {
			out[idx] = entry
			return
		}
		index[k] = len(out)
		out = append(out, entry)
	}

	for _, entry := range base {
		apply(entry)
	}
	for _, entry := range overrides {
		apply(entry)
	}
	return out
}

// EnvValue looks up key in an environment slice (KEY=VALUE entries).
// If key appears multiple times, the last value wins.
func EnvValue(env []string, key string) (string, bool) {
	prefix := key + "="
	found := false
	var val string
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			val = entry[len(prefix):]
			found = true
		}
	}
	return val, found
}
