//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestPhase2TerminalConsent(t *testing.T) {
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

	w := newWebsite(t)
	dir := w.open()
	w.write(dir, "index.md", "# Ready\n")
	w.git(dir, "commit", "-am", "Review this")
	rev := w.git(dir, "rev-parse", "HEAD")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, answer := range []string{"\n", "yes\n"} {
		if _, err := master.WriteString(answer); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, pflyBinaryPath, "publish")
		cmd.Dir, cmd.Env, cmd.Stdin = dir, w.env, tty
		out, err := cmd.CombinedOutput()
		assertNoSecrets(t, "publish", string(out), "fixture-secret")
		for _, term := range []string{liveURL, rev, w.base, "Review this", "[y/N]"} {
			if !strings.Contains(string(out), term) {
				t.Fatalf("missing %q in %s", term, out)
			}
		}
		if answer == "\n" {
			if err == nil || !strings.Contains(string(out), "Publication cancelled.") {
				t.Fatal(string(out))
			}
			w.state(dir, w.base, "")
			w.log("attempts", "")
		} else {
			if err != nil || !strings.Contains(string(out), "Your Live Website has been published.") {
				t.Fatal(string(out))
			}
			w.state(dir, rev, "")
			w.log("releases", liveURL+" "+rev+"\n")
		}
	}
}
