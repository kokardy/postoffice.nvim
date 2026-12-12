//go:build windows

package httpexec

import "os"

func validateResponseDirOwnerAndPerm(path string, info os.FileInfo) error {
	return nil
}

func validateSymlinkAncestorOwner(path string, info os.FileInfo) error {
	return nil
}

func validateAncestorDirPerm(path string, info os.FileInfo) error {
	return nil
}
