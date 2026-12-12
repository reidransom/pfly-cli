package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func (a *App) confirmPublish(ctx context.Context, p *publishPlan, confirm *string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !a.Printer.IsJSON() {
		a.Printer.Notice(fmt.Sprintf("Working version: %s\nRevision: %s %q\nLive base: %s\nLive Website: %s",
			p.SourceBranch, p.Revision, p.Subject, p.BaseRevision, p.TargetURL))
	}
	if confirm != nil {
		if *confirm != p.Revision {
			return NewError("approval_stale", "Provide the full commit SHA of the reviewed working revision. Review the current revision before publishing.")
		}
		return nil
	}
	in, ok := a.Stdin.(*os.File)
	if a.Printer.IsJSON() || !ok || !term.IsTerminal(int(in.Fd())) {
		return NewError("authorization_required", "Review the revision and live address, then run pfly publish --confirm <commit-sha> with the full reviewed SHA.")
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
