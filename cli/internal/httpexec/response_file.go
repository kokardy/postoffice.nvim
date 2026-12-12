package httpexec

import (
	"errors"
	"fmt"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	defaultMaxInlineBodyBytes     = 262144
	defaultResponseBodyMaxAgeDays = 7
	defaultResponseBodyMaxFiles   = 100
	maxResponseBodyRetentionDays  = 36500
)

var defaultAllowedResponseExtensions = map[string]bool{
	".json": true,
	".txt":  true,
	".xml":  true,
	".csv":  true,
	".yaml": true,
	".yml":  true,
	".png":  true,
	".jpg":  true,
	".jpeg": true,
	".gif":  true,
	".webp": true,
	".pdf":  true,
	".zip":  true,
	".gz":   true,
	".bin":  true,
}

var responseFileNamePattern = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}_[A-Za-z0-9_-]+_.+\.[a-z0-9]{1,10}$`)

type responseBodyWriteOptions struct {
	Dir             string
	Cleanup         bool // Dir が空（デフォルト）の場合は自動的に true 扱い
	MaxAgeDays      int  // 0=default(7), <0=disabled
	MaxFiles        int  // 0=default(100), <0=disabled
	ExtraExtensions []string
}

func defaultResponseBodyDir() (string, error) {
	cacheDir, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(cacheDir) == "" {
		if err == nil {
			err = errors.New("empty cache directory")
		}
		return "", fmt.Errorf("ユーザーキャッシュディレクトリの取得に失敗しました: %w", err)
	}
	return filepath.Join(cacheDir, "postoffice", "responses"), nil
}

func ensureSafeResponseDir(dir string) (string, error) {
	absDir, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return "", fmt.Errorf("レスポンス出力先パスの解決に失敗しました: %w", err)
	}

	info, err := os.Lstat(absDir)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("レスポンス出力先ディレクトリにシンボリックリンクは使用できません: %s", absDir)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("レスポンス出力先パスはディレクトリではありません: %s", absDir)
		}
		if err := validateResponseDirOwnerAndPerm(absDir, info); err != nil {
			return "", err
		}
		return absDir, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	// 存在する最寄りの祖先まで遡り、新規作成対象パスを収集する
	var toCreate []string
	cur := absDir
	var ancestorInfo os.FileInfo
	for {
		toCreate = append(toCreate, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("レスポンス出力先の親ディレクトリが見つかりません: %s", absDir)
		}
		pInfo, pErr := os.Lstat(parent)
		if pErr == nil {
			cur = parent
			ancestorInfo = pInfo
			break
		}
		if !errors.Is(pErr, os.ErrNotExist) {
			return "", pErr
		}
		cur = parent
	}

	if ancestorInfo.Mode()&os.ModeSymlink != 0 {
		if err := validateSymlinkAncestorOwner(cur, ancestorInfo); err != nil {
			return "", err
		}
		statInfo, statErr := os.Stat(cur)
		if statErr != nil {
			return "", statErr
		}
		if !statInfo.IsDir() {
			return "", fmt.Errorf("レスポンス出力先の親パスはディレクトリではありません: %s", cur)
		}
		if err := validateAncestorDirPerm(cur, statInfo); err != nil {
			return "", err
		}
	} else if !ancestorInfo.IsDir() {
		return "", fmt.Errorf("レスポンス出力先の親パスはディレクトリではありません: %s", cur)
	}

	for i := len(toCreate) - 1; i >= 0; i-- {
		p := toCreate[i]
		if mkErr := os.Mkdir(p, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
			return "", mkErr
		}
		subInfo, lerr := os.Lstat(p)
		if lerr != nil {
			return "", lerr
		}
		if subInfo.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("レスポンス出力先ディレクトリにシンボリックリンクは使用できません: %s", p)
		}
		if !subInfo.IsDir() {
			return "", fmt.Errorf("レスポンス出力先パスはディレクトリではありません: %s", p)
		}
		if err := validateResponseDirOwnerAndPerm(p, subInfo); err != nil {
			return "", err
		}
	}

	return absDir, nil
}

func writeResponseBodyFile(
	wopts responseBodyWriteOptions,
	method string,
	reqName string,
	rawURL string,
	contentType string,
	contentDisposition string,
	isBinary bool,
	data []byte,
	now time.Time,
) (string, error) {
	dir := strings.TrimSpace(wopts.Dir)
	shouldCleanup := wopts.Cleanup
	if dir == "" {
		defDir, err := defaultResponseBodyDir()
		if err != nil {
			return "", err
		}
		dir = defDir
		shouldCleanup = true
	}

	safeDir, err := ensureSafeResponseDir(dir)
	if err != nil {
		return "", err
	}

	root, err := os.OpenRoot(safeDir)
	if err != nil {
		return "", fmt.Errorf("レスポンス出力先ディレクトリを開けませんでした: %w", err)
	}
	defer root.Close()

	ts := now.Format("20060102-150405")
	m := sanitizeFileToken(strings.ToUpper(strings.TrimSpace(method)), 16)
	if m == "" {
		m = "REQ"
	}

	labelSource := strings.TrimSpace(reqName)
	if labelSource == "" {
		labelSource = extractURLLabel(rawURL)
	}
	label := sanitizeFileToken(labelSource, 60)
	if label == "" {
		label = "response"
	}

	ext := inferResponseExtension(contentType, contentDisposition, isBinary, wopts.ExtraExtensions)
	stem := fmt.Sprintf("%s_%s_%s", ts, m, label)

	const maxAttempts = 1000
	for i := 0; i < maxAttempts; i++ {
		name := stem + ext
		if i > 0 {
			name = fmt.Sprintf("%s-%d%s", stem, i, ext)
		}
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", err
		}

		_, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil {
			_ = root.Remove(name)
			return "", writeErr
		}
		if closeErr != nil {
			_ = root.Remove(name)
			return "", closeErr
		}

		if shouldCleanup {
			cleanupOldResponseFiles(root, safeDir, now, wopts.MaxAgeDays, wopts.MaxFiles, name)
		}

		candidate := filepath.Join(safeDir, name)
		if abs, absErr := filepath.Abs(candidate); absErr == nil {
			return abs, nil
		}
		return candidate, nil
	}

	return "", fmt.Errorf("一意なレスポンスファイル名を生成できませんでした (%s)", stem)
}

func cleanupOldResponseFiles(root *os.Root, dir string, now time.Time, maxAgeDays int, maxFiles int, excludeBase string) {
	if maxAgeDays == 0 {
		maxAgeDays = defaultResponseBodyMaxAgeDays
	} else if maxAgeDays > maxResponseBodyRetentionDays {
		maxAgeDays = maxResponseBodyRetentionDays
	}
	if maxFiles == 0 {
		maxFiles = defaultResponseBodyMaxFiles
	}
	if maxAgeDays < 0 && maxFiles < 0 {
		return
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	type fileRecord struct {
		name    string
		modTime time.Time
	}
	var records []fileRecord
	hasExcluded := false
	var cutoff time.Time
	if maxAgeDays > 0 {
		cutoff = now.AddDate(0, 0, -maxAgeDays)
	}

	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		name := entry.Name()
		if !responseFileNamePattern.MatchString(name) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if name == excludeBase {
			hasExcluded = true
			continue
		}
		if maxAgeDays > 0 && info.ModTime().Before(cutoff) {
			_ = root.Remove(name)
			continue
		}
		records = append(records, fileRecord{
			name:    name,
			modTime: info.ModTime(),
		})
	}

	if maxFiles > 0 {
		keepOthers := maxFiles
		if hasExcluded {
			keepOthers = maxFiles - 1
			if keepOthers < 0 {
				keepOthers = 0
			}
		}
		if len(records) > keepOthers {
			sort.Slice(records, func(i, j int) bool {
				if !records[i].modTime.Equal(records[j].modTime) {
					return records[i].modTime.After(records[j].modTime)
				}
				return records[i].name > records[j].name
			})
			for _, rec := range records[keepOthers:] {
				_ = root.Remove(rec.name)
			}
		}
	}
}

func extractURLLabel(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil {
		return ""
	}
	p := strings.Trim(u.Path, "/")
	if p != "" {
		return p
	}
	return u.Hostname()
}

func sanitizeFileToken(s string, maxRunes int) string {
	if s == "" || maxRunes <= 0 {
		return ""
	}
	var b strings.Builder
	prevDash := false
	count := 0
	for _, r := range s {
		var out rune
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			out = r
			prevDash = (r == '-')
		} else {
			if prevDash || count == 0 {
				continue
			}
			out = '-'
			prevDash = true
		}
		b.WriteRune(out)
		count++
		if count >= maxRunes {
			break
		}
	}
	return strings.Trim(b.String(), "-.")
}

func normalizeAllowedExtension(raw string) string {
	ext := strings.TrimSpace(raw)
	if ext == "" {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return sanitizeExtension(ext)
}

func buildAllowedExtensions(extra []string) map[string]bool {
	allowed := make(map[string]bool, len(defaultAllowedResponseExtensions)+len(extra))
	for k, v := range defaultAllowedResponseExtensions {
		allowed[k] = v
	}
	for _, item := range extra {
		if norm := normalizeAllowedExtension(item); norm != "" {
			allowed[norm] = true
		}
	}
	return allowed
}

func inferResponseExtension(contentType, contentDisposition string, isBinary bool, extraExtensions []string) string {
	allowed := buildAllowedExtensions(extraExtensions)

	if cd := strings.TrimSpace(contentDisposition); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if fn := strings.TrimSpace(params["filename"]); fn != "" {
				if ext := sanitizeExtension(filepath.Ext(fn)); ext != "" && allowed[ext] {
					return ext
				}
			}
		}
	}

	if ct := strings.TrimSpace(contentType); ct != "" {
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil {
			mediaType = strings.TrimSpace(strings.SplitN(ct, ";", 2)[0])
		}
		mediaType = strings.ToLower(strings.TrimSpace(mediaType))
		var candidate string
		switch {
		case mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"):
			candidate = ".json"
		case mediaType == "text/html":
			candidate = ".html"
		case mediaType == "application/xml" || mediaType == "text/xml" || strings.HasSuffix(mediaType, "+xml"):
			if mediaType == "image/svg+xml" {
				candidate = ".svg"
			} else {
				candidate = ".xml"
			}
		case mediaType == "text/plain":
			candidate = ".txt"
		case mediaType == "text/csv":
			candidate = ".csv"
		case mediaType == "text/css":
			candidate = ".css"
		case mediaType == "application/javascript" || mediaType == "text/javascript":
			candidate = ".js"
		case mediaType == "application/yaml" || mediaType == "text/yaml" || mediaType == "application/x-yaml":
			candidate = ".yaml"
		case mediaType == "image/png":
			candidate = ".png"
		case mediaType == "image/jpeg":
			candidate = ".jpg"
		case mediaType == "image/gif":
			candidate = ".gif"
		case mediaType == "image/webp":
			candidate = ".webp"
		case mediaType == "application/pdf":
			candidate = ".pdf"
		case mediaType == "application/zip":
			candidate = ".zip"
		case mediaType == "application/gzip":
			candidate = ".gz"
		case mediaType == "application/octet-stream":
			candidate = ".bin"
		}
		if candidate != "" && allowed[candidate] {
			return candidate
		}
	}

	if isBinary {
		return ".bin"
	}
	return ".txt"
}

func sanitizeExtension(ext string) string {
	ext = strings.TrimSpace(ext)
	if !strings.HasPrefix(ext, ".") || len(ext) < 2 || len(ext) > 11 {
		return ""
	}
	body := ext[1:]
	for i := 0; i < len(body); i++ {
		c := body[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isUpper && !isDigit {
			return ""
		}
	}
	return "." + strings.ToLower(body)
}
