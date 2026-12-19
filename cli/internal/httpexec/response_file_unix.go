//go:build !windows

package httpexec

import (
	"fmt"
	"os"
	"syscall"
)

func validateResponseDirOwnerAndPerm(path string, info os.FileInfo) error {
	if info.Mode().Perm()&0o002 != 0 {
		return fmt.Errorf("response output directory is writable by other users: %s", path)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("failed to get owner info for response output directory: %s", path)
	}
	if st.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("response output directory owner does not match current user: %s", path)
	}
	return nil
}

func validateSymlinkAncestorOwner(path string, info os.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("failed to get owner info for response output parent symlink: %s", path)
	}
	if st.Uid != uint32(os.Geteuid()) && st.Uid != 0 {
		return fmt.Errorf("invalid owner for response output parent symlink: %s", path)
	}
	return nil
}

func validateAncestorDirPerm(path string, info os.FileInfo) error {
	if info.Mode().Perm()&0o002 != 0 && info.Mode()&os.ModeSticky == 0 {
		return fmt.Errorf("response output parent directory is world-writable without sticky bit: %s", path)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("failed to get owner info for response output parent directory: %s", path)
	}
	if st.Uid != uint32(os.Geteuid()) && st.Uid != 0 {
		return fmt.Errorf("invalid owner for response output parent directory: %s", path)
	}
	return nil
}
