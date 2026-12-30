package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/hosting"
	"github.com/reidransom/pfly-cli/internal/misex"
	"github.com/reidransom/pfly-cli/internal/output"
)

type statusReport struct {
	Git           statusGit                      `json:"git"`
	Auth          statusAuth                     `json:"auth"`
	LocalPreview  *misex.LocalPreviewStatus      `json:"local_preview"`
	SharedPreview *misex.RemoteEnvironmentStatus `json:"shared_preview"`
	LiveWebsite   *misex.RemoteEnvironmentStatus `json:"live_website"`
	Outcome       *misex.UploadOutcome           `json:"outcome,omitempty"`
	Partial       bool                           `json:"partial"`
	Warnings      []statusWarning                `json:"warnings"`
}

type statusGit struct {
	Remote         string  `json:"remote,omitempty"`
	Branch         *string `json:"branch"`
	Revision       string  `json:"revision"`
	Dirty          bool    `json:"dirty"`
	UpstreamExists bool    `json:"upstream_exists"`
	ComparisonRef  *string `json:"comparison_ref"`
	Ahead          *int    `json:"ahead"`
	Behind         *int    `json:"behind"`
}

type statusAuth struct {
	UpdatedAt time.Time `json:"updated_at,omitzero"`
}

type statusWarning struct {
	Section string `json:"section"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (r *statusReport) warn(section, code, message string) {
	r.Partial = true
	r.Warnings = append(r.Warnings, statusWarning{section, code, message})
}

func newStatusCommand(app *App) *cobra.Command {
	var dir, name, uploadID string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check saved work, previews and the Live Website",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if timeout <= 0 {
				return NewError("invalid_timeout", "Timeout must be greater than zero.")
			}
			if cmd.Flags().Changed("upload") && !misex.ValidUploadID(uploadID) {
				return NewError("invalid_upload_id", "Use the original lowercase UUID v4 with --upload.")
			}
			if cmd.Flags().Changed("name") && name == "" {
				return NewError("invalid_preview_name", "Choose a nonempty Shared Preview name.")
			}
			start, err := app.resolveDir(dir)
			if err != nil {
				return WrapError("workspace_error", "Could not determine the website folder.", err)
			}
			report, err := app.inspectStatus(cmd.Context(), start, name, uploadID, timeout)
			if err != nil {
				return err
			}
			if uploadID != "" {
				if report.Outcome == nil {
					report.Outcome = &misex.UploadOutcome{UploadID: uploadID, State: "unknown", Result: "unknown"}
				}
				if report.Outcome.Result == "unknown" {
					report.warn("outcome", "outcome_unknown", "Could not verify the original upload outcome.")
				}
			}
			if report.Git.Revision != "" {
				app.Printer.Verbosef("Saved revision: %s", report.Git.Revision)
			}
			if app.Printer.IsJSON() {
				return app.Printer.SuccessJSON("status", report)
			}
			report.print(app.Printer)
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "Path inside your website workspace")
	cmd.Flags().StringVar(&name, "name", "", "Check this Shared Preview instead of the current branch's preview")
	cmd.Flags().StringVar(&uploadID, "upload", "", "Check the original outcome of a managed upload by UUID")
	cmd.Flags().DurationVar(&timeout, "timeout", misex.DefaultTaskTimeout, "Maximum time for each status check")
	return cmd
}

func (a *App) inspectStatus(ctx context.Context, start, name, uploadID string, timeout time.Duration) (*statusReport, error) {
	bs := a.newBootstrapper()
	tools := bs.ExistingTools(ctx)
	if tools.GitPath == "" {
		return nil, NewError("git_missing", "The tool needed to inspect saved revisions is missing. Run pfly open to prepare the workspace.")
	}
	// Apply to Git shims as well as mise run. Disable installs and prompts.
	env := execx.MergeEnv(bs.EffectiveEnv(),
		"GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0", "R2WARE_GIT_NO_BROWSER=1",
		"MISE_YES=false", "MISE_OFFLINE=true", "MISE_AUTO_INSTALL=false", "MISE_TASK_RUN_AUTO_INSTALL=false",
		"MISE_EXEC_AUTO_INSTALL=false", "MISE_NOT_FOUND_AUTO_INSTALL=false")
	g := gitx.New(gitx.Options{Runner: a.Runner, Printer: a.Printer, GitPath: tools.GitPath, Env: env})
	root, err := g.RepoRoot(ctx, start)
	if err != nil {
		return nil, WrapError(gitx.CodeNotGitRepo, "This folder is not a website workspace.", err)
	}
	contract, contractErr := misex.ReadContract(root)
	var s gitx.Snapshot
	var remoteErr error
	// Keep local status available without comparing against an unrelated forge.
	if contractErr != nil && !misex.IsUnmanaged(root) {
		s, err = g.LocalSnapshot(ctx, root)
	} else {
		s, err = g.SnapshotWithContract(ctx, root, contract.Repository)
		if err != nil && contract.Managed {
			remoteErr = err
			s, err = g.LocalSnapshot(ctx, root)
		}
	}
	if err != nil {
		return nil, translateError(err, gitx.CodeGitCommand, "Could not inspect saved website revisions.")
	}

	r := &statusReport{
		Git: statusGit{
			Revision: s.Revision, Dirty: s.Dirty, UpstreamExists: s.UpstreamExists,
			Ahead: s.Ahead, Behind: s.Behind,
		},
		Warnings: []statusWarning{},
	}
	if s.Branch != "" {
		r.Git.Branch = &s.Branch
	}
	if s.Origin != "" {
		r.Git.Remote = s.Remote
	}
	if s.ComparisonRef != "" {
		r.Git.ComparisonRef = &s.ComparisonRef
	}
	if remoteErr != nil {
		failure := translateError(remoteErr, gitx.CodeGitCommand, "Could not verify the website remote.")
		r.warn("remote", failure.Code, firstNonEmpty(failure.Details, failure.Message))
	} else if s.Remote != "" && s.Ahead == nil && s.Branch != "" && (s.Origin == "" || s.UpstreamExists) {
		r.warn("git", "comparison_unavailable", "There is no known online revision to compare with your local work.")
	}
	r.readAccount(s.Origin, env)
	if contractErr != nil {
		code, reason := misex.CodeMiseTasksFailed, "The website task configuration is invalid."
		if errors.Is(contractErr, misex.ErrMissingMiseTOML) {
			code, reason = misex.CodeMissingMiseTOML, "The website configuration is missing."
		}
		r.warn("local_preview", code, reason+" Local Preview status is unavailable.")
		r.warn("remote", code, reason+" Hosted website status is unavailable.")
		return r, nil
	}
	if uploadID != "" && !contract.Managed {
		return nil, NewError("upload_unsupported", "Only a managed website can check an upload with --upload.")
	}
	if name != "" {
		if !contract.Managed {
			return nil, NewError("name_unsupported", "Only a managed website can check a preview with --name.")
		}
		target, err := gitx.ParseRepoTarget(contract.Repository, "")
		if err != nil {
			return nil, err
		}
		if err := validatePreview(target.Slug, name); err != nil {
			return nil, err
		}
	}
	m := misex.New(misex.Options{Runner: a.Runner, Printer: a.Printer, MisePath: tools.MisePath, Env: env})
	// Pin the inspector before any project tasks run. An unavailable client
	// only makes the original outcome unknown; local and Dash reads still work.
	if uploadID != "" && m.PinTakeoff(root) != nil {
		uploadID = ""
	}
	if tools.MisePath == "" {
		r.warn("local_preview", "mise_missing", "The tool needed to check Local Preview is missing.")
		if !contract.Managed {
			r.warn("remote", "mise_missing", "The tool needed to check the hosted website is missing.")
			return r, nil
		}
	} else if err := m.CheckStatusTrust(ctx, root, timeout); err != nil {
		const reason = "The website configuration could not be verified as trusted."
		r.warn("local_preview", misex.CodeMiseTrustFailed, reason+" Local Preview status is unavailable.")
		if !contract.Managed {
			r.warn("remote", misex.CodeMiseTrustFailed, reason+" Hosted website status is unavailable.")
			return r, nil
		}
	} else if local, err := m.RunLocalStatus(ctx, root, timeout); err != nil {
		r.taskFailure("local_preview", "Local Preview", err)
	} else {
		r.LocalPreview = &local
	}
	if remoteErr != nil {
		return r, nil
	}
	manager := auth.New(auth.Options{Runner: a.Runner, Printer: a.Printer, GOOS: a.GOOS, Env: env})
	r.recordRemote(a.remoteStatus(ctx, g, m, manager, root, s, contract, name, uploadID, timeout))
	return r, nil
}

func (r *statusReport) readAccount(origin string, env []string) {
	// NormalizeOrigin defaults empty input to the public service. Local and
	// SSH repositories have no corresponding account origin either.
	if origin == "" {
		return
	}
	home, _ := execx.EnvValue(env, "HOME")
	state, _ := execx.EnvValue(env, "XDG_STATE_HOME")
	path, err := auth.StorePath(home, state)
	if err != nil {
		r.warn("auth", "auth_unavailable", "Could not locate saved account information.")
		return
	}
	acct, found, err := auth.NewStore(path).Get(origin)
	if err != nil && !errors.Is(err, auth.ErrInvalidOrigin) {
		r.warn("auth", "auth_unavailable", "Could not read saved account information.")
	}
	if found {
		r.Auth.UpdatedAt = acct.UpdatedAt
	}
}

func (r *statusReport) recordRemote(remote misex.RemoteStatusResult, err error) {
	if err != nil {
		r.taskFailure("remote", "Shared Preview and Live Website", err)
	}
	for _, message := range remote.Warnings {
		r.warn("remote", "remote_warning", message)
	}
	r.SharedPreview, r.LiveWebsite, r.Outcome = remote.SharedPreview, remote.LiveWebsite, remote.Outcome
	if r.SharedPreview != nil {
		r.checkDeployment("shared_preview", "Shared Preview", r.SharedPreview)
	}
	if r.LiveWebsite != nil || err == nil && len(remote.Warnings) == 0 {
		r.checkDeployment("live_website", "Live Website", r.LiveWebsite)
	}
}

func (r *statusReport) taskFailure(section, name string, err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		r.warn(section, "status_timeout", name+" status check timed out.")
		return
	}
	var cliErr *CLIError
	if errors.As(err, &cliErr) {
		r.warn(section, cliErr.Code, cliErr.Message)
		return
	}
	r.warn(section, misex.CodeStatusFailed, "Could not check "+name+" status.")
}

func (r *statusReport) checkDeployment(section, name string, target *misex.RemoteEnvironmentStatus) {
	if target.Degraded() {
		if target != nil {
			target.Deployed = nil
		}
		r.warn(section, "deployment_unknown", "Could not verify the deployment of "+name+".")
	}
}

func (r *statusReport) print(p *output.Printer) {
	if r.Git.Branch == nil {
		p.Line("Working version: viewing a revision directly")
	} else {
		p.Linef("Working version: %s", *r.Git.Branch)
	}
	p.Linef("Saved revision: %s", shortRevision(r.Git.Revision))
	if r.Git.Dirty {
		p.Line("You have unsaved local changes.")
	} else {
		p.Line("No unsaved local changes.")
	}
	if r.Git.Remote == gitx.FallbackRemote {
		p.Linef("Website remote: %s", r.Git.Remote)
	}
	if !r.Git.UpstreamExists && r.Git.Branch != nil {
		p.Line("No online copy of this working version is known.")
	}
	if r.Git.Ahead != nil {
		p.Linef("Compared with the last known %s: %d ahead, %d behind.", onlineSource(*r.Git.ComparisonRef), *r.Git.Ahead, *r.Git.Behind)
	}
	local := "unavailable"
	if s := r.LocalPreview; s != nil {
		local = "stopped"
		if s.Running {
			local = firstNonEmpty(s.URL, "running")
		}
	}
	p.Linef("Local Preview: %s", local)
	p.Linef("Shared Preview: %s", hostedStatus(r.SharedPreview, "shared"))
	p.Linef("Live Website: %s", hostedStatus(r.LiveWebsite, "published"))
	if o := r.Outcome; o != nil {
		summary := o.Result
		if o.State != o.Result {
			summary += " (" + o.State + ")"
		}
		p.Linef("Original upload %s: %s", o.UploadID, summary)
		if o.Branch != "" {
			p.Linef("Original hosting destination: %s", o.Branch)
		}
		if o.OperationID != nil {
			p.Linef("Operation: %s", *o.OperationID)
		}
	}
	for _, w := range r.Warnings {
		switch {
		case w.Code == "remote_warning":
			p.Notice(w.Message)
		case w.Code == "deployment_unknown" && w.Section == "shared_preview":
			p.Notice("Warning: Could not verify the status of the Shared Preview.")
		case w.Code == "deployment_unknown" && w.Section == "live_website":
			p.Notice("Warning: Could not verify whether the Live Website is published.")
		default:
			p.Notice("Warning: " + w.Message)
		}
	}
}

func hostedStatus(s *misex.RemoteEnvironmentStatus, action string) string {
	if s == nil {
		return "unavailable"
	}
	status := "status unknown"
	if !s.Degraded() {
		status = action
		if !*s.Deployed {
			status = "not " + action
		}
	}
	if s.Generation == nil {
		return strings.TrimSpace(fmt.Sprintf("%s (%s) %s", firstNonEmpty(s.Branch, "version unknown"), status, s.URL))
	}
	return strings.TrimSpace(fmt.Sprintf("%s (%s) %s — %s", s.Name, status, s.URL, releaseSummary(*s.Generation, s.ReleaseID, s.Source)))
}

func releaseSummary(generation int64, releaseID *int64, source *hosting.Source) string {
	if releaseID == nil {
		return fmt.Sprintf("Generation %d", generation)
	}
	summary := fmt.Sprintf("Release %d (generation %d)", *releaseID, generation)
	if source != nil {
		summary += " · " + source.Commit
		if source.SourceBranch != "" {
			summary += " from " + source.SourceBranch
		}
	}
	return summary
}
