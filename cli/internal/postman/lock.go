package postman

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

var (
	lockRetryTimeout = 5 * time.Second
	lockStaleAge     = 30 * time.Second
)

// WithFileLock はクロスプラットフォームな排他ロックファイルを用いて load -> merge -> atomic write を直列化する。
func WithFileLock(targetPath string, fn func() error) error {
	return WithFileLockWithDirPerm(targetPath, 0o755, fn)
}

// WithFileLockWithDirPerm はロックディレクトリの作成パーミッションを指定して排他ロックを実行する。
func WithFileLockWithDirPerm(targetPath string, dirPerm os.FileMode, fn func() error) error {
	if targetPath == "" {
		return fn()
	}
	lockPath := targetPath + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), dirPerm); err != nil {
		return fmt.Errorf("ロックディレクトリの作成に失敗しました (%s): %w", filepath.Dir(lockPath), err)
	}

	deadline := time.Now().Add(lockRetryTimeout)
	backoff := 5 * time.Millisecond
	const maxBackoff = 50 * time.Millisecond

	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			_ = f.Close()
			defer func() {
				_ = os.Remove(lockPath)
			}()
			return fn()
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("ロックファイルの作成に失敗しました (%s): %w", lockPath, err)
		}

		// 30 秒以上経過した古いロックファイルは異常終了の残骸とみなして除去する
		if info, statErr := os.Stat(lockPath); statErr == nil {
			if time.Since(info.ModTime()) > lockStaleAge {
				_ = os.Remove(lockPath)
				continue
			}
		} else if os.IsNotExist(statErr) {
			continue
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("ロックの取得がタイムアウトしました (%s): %w", lockPath, err)
		}
		sleepDur := backoff
		if sleepDur > remaining {
			sleepDur = remaining
		}
		time.Sleep(sleepDur)
		if backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}
