package cli

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"github.com/reidransom/pfly-cli/internal/output"
)

func (a *App) confirmPublish(ctx context.Context, p *publishPlan) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a.Printer.Verbosef("Publish review: revision=%s target=%s", p.Revision, p.TargetURL)
	if !a.Printer.IsJSON() {
		branch := firstNonEmpty(p.SourceBranch, "detached HEAD")
		remote := p.Remote
		if p.Repository != "" {
			remote += " (" + p.Repository + ")"
		}
		target := p.TargetURL
		if p.Generation != nil {
			target += fmt.Sprintf(" (site %s, generation %d)", p.Site, *p.Generation)
		}
		a.Printer.Notice(fmt.Sprintf(`Ready to publish your website.

Working version: %s
Revision: %s
Subject: %s
Changed files:
%s
Website remote: %s
Live Website: %s

These changes will become publicly visible.`, branch, p.Revision, strconv.Quote(output.Redact(p.Subject)), firstNonEmpty(p.Summary, "None"), remote, target))
	}
	in, ok := a.Stdin.(*os.File)
	if a.Printer.IsJSON() || !ok || !term.IsTerminal(int(in.Fd())) {
		return NewError("authorization_required", "Review the proposed update and live address, then run pfly publish --confirm.")
	}
	a.Printer.Notice("Publish this revision to the Live Website? [y/N]")
	if !readPublishYes(ctx, in) {
		return WrapError("publish_cancelled", "Publication cancelled.", ctx.Err())
	}
	return nil
}

// Poll before reading from the terminal so cancellation releases the workspace
// lock without leaving a goroutine waiting to consume the user's next input.
func readPublishYes(ctx context.Context, in *os.File) bool {
	fds := []unix.PollFd{{Fd: int32(in.Fd()), Events: unix.POLLIN}}
	for ctx.Err() == nil {
		n, err := unix.Poll(fds, 100)
		if err == unix.EINTR || (err == nil && n == 0) {
			continue
		}
		if err != nil || fds[0].Revents&unix.POLLIN == 0 {
			return false
		}
		var line [128]byte
		n, err = in.Read(line[:])
		if err != nil || n == 0 || line[n-1] != '\n' || ctx.Err() != nil {
			return false
		}
		answer := strings.TrimSpace(string(line[:n]))
		return strings.EqualFold(answer, "yes") || strings.EqualFold(answer, "y")
	}
	return false
}
