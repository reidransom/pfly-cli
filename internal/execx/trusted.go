package execx

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// TrustedBinary resolves a native program in user or system installation
// directories, never via PATH, mise shims, aliases or shell wrappers. A custom
// runner provides its own virtual filesystem via LookPath.
type TrustedBinary struct {
	mu   sync.Mutex
	info os.FileInfo
}

func (b *TrustedBinary) Resolve(runner Runner, env []string, root, name string) (string, error) {
	untrusted := errors.New("install the trusted " + name + " executable in ~/.local/bin, /usr/local/bin or /usr/bin")
	dirs := []string{"/usr/local/bin", "/usr/bin"}
	if home, ok := EnvValue(env, "HOME"); ok && filepath.IsAbs(home) {
		dirs = append([]string{filepath.Join(home, ".local/bin")}, dirs...)
	}
	if _, native := runner.(*OSRunner); !native {
		path, err := runner.LookPath(name)
		for _, dir := range dirs {
			if err == nil && path == filepath.Join(dir, name) && outside(root, path) {
				return path, nil
			}
		}
		return "", untrusted
	}
	for _, dir := range dirs {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 || !trustedOwner(info) || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return "", untrusted
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != path || !outside(root, path) {
			return "", untrusted
		}
		for d := dir; d != "/"; d = filepath.Dir(d) {
			parent, err := os.Stat(d)
			if err != nil || !trustedOwner(parent) && parent.Mode()&os.ModeSticky == 0 {
				return "", untrusted
			}
		}
		f, err := os.Open(path)
		if err != nil {
			return "", untrusted
		}
		var header [4]byte
		_, err = io.ReadFull(f, header[:])
		f.Close()
		if err != nil {
			return "", untrusted
		}
		switch string(header[:]) {
		case "\x7fELF", "\xcf\xfa\xed\xfe", "\xca\xfe\xba\xbe": // ELF, Mach-O, universal Mach-O
		default:
			return "", untrusted
		}
		// An intervening website build must not substitute a different client.
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.info == nil {
			b.info = info
		} else if !os.SameFile(b.info, info) || b.info.Size() != info.Size() || !b.info.ModTime().Equal(info.ModTime()) {
			return "", untrusted
		}
		return path, nil
	}
	return "", untrusted
}

func trustedOwner(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && (stat.Uid == 0 || int(stat.Uid) == os.Geteuid()) && info.Mode().Perm()&0022 == 0
}

func outside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && strings.HasPrefix(rel, "../")
}
