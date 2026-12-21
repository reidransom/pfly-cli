package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
	"github.com/reidransom/pfly-cli/internal/output"
)

type syncReport struct {
	gitx.SyncResult
	SetupError *output.ErrorDetail `json:"setup_error,omitempty"`
	Error      *output.ErrorDetail `json:"error,omitempty"`
}

func newSyncCommand(app *App) *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Bring online changes into your working version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			w, err := app.lockWorkspace(ctx, dir)
			if err != nil {
				return err
			}
			defer w.Close()
			repository, err := misex.ReadRepository(w.root)
			result := gitx.SyncResult{Integrated: []string{}}
			if err == nil {
				result, err = w.git.SyncRepository(ctx, w.root, repository)
			}
			report := syncReport{SyncResult: result}
			var setupErr error
			if result.Changed && (result.Recovery == "" || result.MergeAborted) {
				setupErr = w.prepareSync(ctx, result)
			}
			return report.render(app.Printer, err, setupErr)
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "Path inside your website workspace")
	return cmd
}

func (w *lockedWorkspace) prepareSync(ctx context.Context, result gitx.SyncResult) error {
	changed, err := w.git.SyncConfigChanged(ctx, w.root, result)
	if err != nil || !changed {
		return err
	}
	if w.mise == nil {
		return NewError("mise_missing", "Run pfly open to prepare the updated workspace.")
	}
	return w.mise.PrepareWorkspace(ctx, w.root)
}

func (r syncReport) render(p *output.Printer, err, setupErr error) error {
	failure := translateError(err, gitx.CodeGitCommand, "Could not sync your working version.")
	setup := translateError(setupErr, misex.CodeMiseCommand, "Could not prepare the updated workspace.")
	if setup != nil {
		r.SetupError = &output.ErrorDetail{Code: setup.Code, Message: setup.Message, Details: setup.Details}
		if failure == nil {
			failure = setup
		}
	}
	if failure != nil {
		normalized := *failure
		failure = &normalized
		failure.recovery = r.Recovery
		if errors.Is(err, gitx.ErrSyncConflict) {
			failure.Message, failure.Details = "Your changes conflict with online changes.", ""
		}
		r.Error = &output.ErrorDetail{Code: failure.Code, Message: failure.Message, Details: failure.Details}
	}
	if r.Before != "" {
		p.Verbosef("Sync revision: %s -> %s", r.Before, r.After)
	}
	if p.IsJSON() {
		if err := p.EnvelopeJSON(failure == nil, "sync", r); err != nil {
			return err
		}
		if failure != nil {
			return failure.WithSilent()
		}
		return nil
	}
	if r.Changed {
		sources := make([]string, len(r.Integrated))
		for i, ref := range r.Integrated {
			sources[i] = "the " + onlineSource(ref)
		}
		p.Linef("Updated %s with changes from %s.", r.Branch, strings.Join(sources, " and "))
	} else if failure == nil {
		p.Linef("Your working version %s is up to date.", r.Branch)
	}
	if failure == nil {
		return nil
	}
	if r.FailedSource != "" {
		p.Notice("Could not apply changes from the " + onlineSource(r.FailedSource) + ".")
	}
	for _, path := range r.ConflictingFiles {
		p.Notice(fmt.Sprintf("Conflicting file %q", path))
	}
	if setup != nil && err != nil {
		display := presentError("sync", setupErr, setup, "", p.IsVerbose())
		p.Notice(display.message)
		if display.details != "" {
			p.Verbosef("%s", display.details)
		}
	}
	return failure
}
