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
			err := a.confirmPublish(ctx, &publishPlan{Revision: strings.Repeat("a", 40)}, nil)
			if (err == nil) != (tc.code == "") || err != nil && translateError(err, "", "").Code != tc.code ||
				errors.Is(err, context.DeadlineExceeded) || (tc.name == "interrupt") != errors.Is(err, context.Canceled) ||
				strings.Contains(diag.String(), "[y/N]") == a.Flags.JSON {
				t.Fatalf("unexpected terminal response %v, output %s", err, diag)
			}
		})
	}
}
