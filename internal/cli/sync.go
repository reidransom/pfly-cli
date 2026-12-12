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
			result, err := w.git.Sync(ctx, w.root)
			report := syncReport{SyncResult: result}
			if result.Changed && (result.Recovery == "" || result.MergeAborted) {
				if setupErr := w.prepareSync(ctx, result); setupErr != nil {
					detail := translateError(setupErr, misex.CodeMiseCommand, "Could not prepare the updated workspace.")
					report.SetupError = &output.ErrorDetail{Code: detail.Code, Message: detail.Message, Details: detail.Details}
					if err == nil {
						err = detail
					}
				}
			}
			return report.render(app.Printer, err)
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

func (r syncReport) render(p *output.Printer, err error) error {
	failure := translateError(err, gitx.CodeGitCommand, "Could not sync your working version.")
	if failure != nil {
		if errors.Is(err, gitx.ErrSyncConflict) {
			failure.Message, failure.Details = "Your changes conflict with online changes.", ""
		}
		r.Error = &output.ErrorDetail{Code: failure.Code, Message: failure.Message, Details: failure.Details}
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
		p.Linef("Updated %s with changes from %s.", r.Branch, strings.Join(r.Integrated, " and "))
	} else if failure == nil {
		p.Linef("Your working version %s is up to date.", r.Branch)
	}
	if failure == nil {
		return nil
	}
	if r.FailedSource != "" {
		p.Notice("Could not apply changes from " + r.FailedSource + ".")
	}
	for _, path := range r.ConflictingFiles {
		p.Notice(fmt.Sprintf("Conflicting file %q", path))
	}
	if r.Recovery != "" {
		p.Notice(r.Recovery)
	}
	if r.SetupError != nil && r.FailedSource != "" {
		p.Notice(r.SetupError.Message)
	}
	return failure
}
