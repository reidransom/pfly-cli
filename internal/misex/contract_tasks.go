package misex

import (
	"regexp"
	"strings"
)

var (
	taskName   = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:-]*$`)
	envName    = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	secretName = regexp.MustCompile(`(^|_)(TOKEN|KEY|PASSWORD|PASSWD|SECRET|CREDENTIALS?|BEARER)(_|$)`)
)

func staticName(name string) bool {
	return taskName.MatchString(name) && !strings.Contains(name, "::")
}

func (p *project) checkEnv(value any, root bool) error {
	if value == nil {
		return nil
	}
	env, ok := value.(table)
	if !ok {
		return invalidContract("Use literal environment assignments in a table.")
	}
	for key, v := range env {
		if root && key == "PFLY_REPOSITORY" {
			continue
		}
		name := strings.ToUpper(key)
		if strings.HasPrefix(name, "PFLY_") || name == "R2WARE_PUBLISH_INTENT" {
			return invalidContract("Remove reserved pFly environment overrides.")
		}
		if !p.Managed {
			continue
		}
		if !envName.MatchString(key) || name == "_" || name == "MISE" || strings.HasPrefix(name, "MISE_") ||
			secretName.MatchString(name) || strings.HasPrefix(name, "TAKEOFF_") || strings.HasPrefix(name, "DASH_") {
			return invalidContract("Remove external environment assignments and hosting credentials from managed tasks.")
		}
		switch v.(type) {
		case string, bool, int64:
		default:
			return invalidContract("Use simple managed environment assignments.")
		}
	}
	return nil
}

// A grant is inherited by every dependency of its task. Hosting tasks must
// therefore be leaves. Local tasks may share ordinary uncredentialed helpers,
// but no task may dispatch another phase or resolve a task from elsewhere.
func (p *project) checkDependencies() error {
	visiting, done := map[string]bool{}, map[string]bool{}
	var visit func(string) error
	visit = func(name string) error {
		if done[name] {
			return nil
		}
		task := p.tasks[name]
		if visiting[name] || !rootTask(task) {
			return invalidContract("Website dependencies must resolve to non-recursive root tasks.")
		}
		visiting[name] = true
		for _, field := range []string{"daemons", "secrets", "run_windows", "depends-post", "wait-for", "aliases"} {
			if task[field] != nil {
				return invalidContract("Use statically declared website tasks without alternate sources.")
			}
		}
		var edges []any
		edges = append(edges, items(task["depends"])...)
		edges = append(edges, items(task["depends_post"])...)
		edges = append(edges, items(task["wait_for"])...)
		for _, step := range items(task["run"]) {
			if ref, ok := step.(table); ok {
				edges = append(edges, ref)
			}
		}
		if p.Managed && len(edges) > 0 && (name == TaskRemoteStatus || isPhase(name) && name != TaskDeployBuild) {
			return invalidContract("Credentialed website tasks cannot run other tasks.")
		}
		for _, edge := range edges {
			switch e := edge.(type) {
			case table:
				if err := p.checkEnv(e["env"], false); err != nil {
					return err
				}
				edge = e["task"]
			case []any:
				if len(e) == 0 {
					return invalidContract("Empty task dependency.")
				}
				edge = e[0]
			}
			target, ok := edge.(string)
			if !ok || !staticName(target) {
				return invalidContract("Use literal names for website task dependencies.")
			}
			if original, alias := p.aliases[target]; alias {
				target = original
			}
			if workflowTask(target) {
				return invalidContract("Do not run one website task from another.")
			}
			if err := visit(target); err != nil {
				return err
			}
		}
		visiting[name], done[name] = false, true
		return nil
	}
	for name := range p.tasks {
		if workflowTask(name) {
			if err := visit(name); err != nil {
				return err
			}
		}
	}
	return nil
}
