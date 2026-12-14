package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestPublishTerminalConsent(t *testing.T) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("pseudo-terminals unavailable: %v", err)
	}
	defer master.Close()
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	id, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", id), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()
	for _, tc := range []struct{ name, line, code string }{
		{"yes", "Yes\n", ""}, {"default", "\n", "publish_cancelled"},
		{"decline", "no\n", "publish_cancelled"}, {"EOF", "\x04", "publish_cancelled"},
		{"interrupt", "", "publish_cancelled"}, {"JSON", "", "authorization_required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, diag := newIsolatedApp(nil, "", nil, nil)
			a.Stdin, a.Flags.JSON = tty, tc.name == "JSON"
			a.InitPrinter()
			if _, err := master.WriteString(tc.line); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if tc.name == "interrupt" {
				time.AfterFunc(20*time.Millisecond, cancel)
			}
			err := a.confirmPublish(ctx, &publishPlan{Revision: strings.Repeat("a", 40)})
			if (err == nil) != (tc.code == "") || err != nil && translateError(err, "", "").Code != tc.code ||
				errors.Is(err, context.DeadlineExceeded) || (tc.name == "interrupt") != errors.Is(err, context.Canceled) ||
				strings.Contains(diag.String(), "[y/N]") == a.Flags.JSON {
				t.Fatalf("unexpected terminal response %v, output %s", err, diag)
			}
		})
	}
}

func TestPublishTerminalDirtyCancelAndRetry(t *testing.T) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("pseudo-terminals unavailable: %v", err)
	}
	defer master.Close()
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	id, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", id), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()

	f := publishFixture(t)
	before := f.git("rev-parse", "HEAD")
	f.write("tty-edit.txt", "hello from tty\n")

	// Decline at the interactive prompt: local revision is saved, publish is canceled.
	if _, err := master.WriteString("n\n"); err != nil {
		t.Fatal(err)
	}
	a, out, diag := newIsolatedApp(f.env, f.dir, &spyBrowser{}, &spyAuthService{})
	a.Stdin = tty
	code := ExecuteCommand(NewRootCommand(a), a, []string{"publish", "-m", "TTY headline edit"})
	saved := f.git("rev-parse", "HEAD")
	if code == 0 || saved == before || !strings.Contains(out.String(), "Saved your website revision.") ||
		!strings.Contains(diag.String(), "TTY headline edit") || !strings.Contains(diag.String(), "[y/N]") {
		t.Fatalf("unexpected cancel outcome: code=%d out=%s diag=%s", code, out, diag)
	}
	f.checkPublished(f.base, f.base, "draft", 0)

	// Re-running and accepting reuses the saved commit without creating a second commit.
	if _, err := master.WriteString("y\n"); err != nil {
		t.Fatal(err)
	}
	a, out, diag = newIsolatedApp(f.env, f.dir, &spyBrowser{}, &spyAuthService{})
	a.Stdin = tty
	code = ExecuteCommand(NewRootCommand(a), a, []string{"publish"})
	if code != 0 || f.git("rev-parse", "HEAD") != saved || strings.Contains(out.String(), "Saved your website revision.") ||
		!strings.Contains(out.String(), "Your Live Website has been published.") {
		t.Fatalf("unexpected retry outcome: code=%d out=%s diag=%s", code, out, diag)
	}
	f.checkPublished(saved, saved, "draft", 1)
}

