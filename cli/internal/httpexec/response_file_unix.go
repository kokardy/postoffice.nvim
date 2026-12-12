//go:build !windows

package httpexec

import (
	"fmt"
	"os"
	"syscall"
)

func validateResponseDirOwnerAndPerm(path string, info os.FileInfo) error {
	if info.Mode().Perm()&0o002 != 0 {
		return fmt.Errorf("レスポンス出力先ディレクトリは他ユーザー書き込み可能です: %s", path)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("レスポンス出力先ディレクトリの所有者情報を取得できませんでした: %s", path)
	}
	if st.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("レスポンス出力先ディレクトリの所有者が現在のユーザーと一致しません: %s", path)
	}
	return nil
}

func validateSymlinkAncestorOwner(path string, info os.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("レスポンス出力先親シンボリックリンクの所有者情報を取得できませんでした: %s", path)
	}
	if st.Uid != uint32(os.Geteuid()) && st.Uid != 0 {
		return fmt.Errorf("レスポンス出力先の親シンボリックリンクの所有者が不正です: %s", path)
	}
	return nil
}

func validateAncestorDirPerm(path string, info os.FileInfo) error {
	if info.Mode().Perm()&0o002 != 0 && info.Mode()&os.ModeSticky == 0 {
		return fmt.Errorf("レスポンス出力先の親ディレクトリは sticky bit なしで他ユーザー書き込み可能です: %s", path)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("レスポンス出力先の親ディレクトリの所有者情報を取得できませんでした: %s", path)
	}
	if st.Uid != uint32(os.Geteuid()) && st.Uid != 0 {
		return fmt.Errorf("レスポンス出力先の親ディレクトリの所有者が不正です: %s", path)
	}
	return nil
}
