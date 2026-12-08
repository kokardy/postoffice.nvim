package httpexec

import (
	"errors"
	"fmt"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const defaultMaxInlineBodyBytes = 262144

func defaultResponseBodyDir() string {
	return filepath.Join(os.TempDir(), "postoffice")
}

func writeResponseBodyFile(
	dir string,
	method string,
	reqName string,
	rawURL string,
	contentType string,
	contentDisposition string,
	isBinary bool,
	data []byte,
	now time.Time,
) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = defaultResponseBodyDir()
	} else {
		dir = filepath.Clean(dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}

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

	ext := inferResponseExtension(contentType, contentDisposition, isBinary)
	stem := fmt.Sprintf("%s_%s_%s", ts, m, label)

	const maxAttempts = 1000
	for i := 0; i < maxAttempts; i++ {
		name := stem + ext
		if i > 0 {
			name = fmt.Sprintf("%s-%d%s", stem, i, ext)
		}
		candidate := filepath.Join(dir, name)
		f, err := os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", err
		}

		_, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil {
			_ = os.Remove(candidate)
			return "", writeErr
		}
		if closeErr != nil {
			_ = os.Remove(candidate)
			return "", closeErr
		}

		if abs, absErr := filepath.Abs(candidate); absErr == nil {
			return abs, nil
		}
		return candidate, nil
	}

	return "", fmt.Errorf("一意なレスポンスファイル名を生成できませんでした (%s)", stem)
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

func inferResponseExtension(contentType, contentDisposition string, isBinary bool) string {
	if cd := strings.TrimSpace(contentDisposition); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if fn := strings.TrimSpace(params["filename"]); fn != "" {
				if ext := sanitizeExtension(filepath.Ext(fn)); ext != "" {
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
		switch {
		case mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"):
			return ".json"
		case mediaType == "text/html":
			return ".html"
		case mediaType == "application/xml" || mediaType == "text/xml" || strings.HasSuffix(mediaType, "+xml"):
			if mediaType == "image/svg+xml" {
				return ".svg"
			}
			return ".xml"
		case mediaType == "text/plain":
			return ".txt"
		case mediaType == "text/csv":
			return ".csv"
		case mediaType == "text/css":
			return ".css"
		case mediaType == "application/javascript" || mediaType == "text/javascript":
			return ".js"
		case mediaType == "application/yaml" || mediaType == "text/yaml" || mediaType == "application/x-yaml":
			return ".yaml"
		case mediaType == "image/png":
			return ".png"
		case mediaType == "image/jpeg":
			return ".jpg"
		case mediaType == "image/gif":
			return ".gif"
		case mediaType == "image/webp":
			return ".webp"
		case mediaType == "application/pdf":
			return ".pdf"
		case mediaType == "application/zip":
			return ".zip"
		case mediaType == "application/gzip":
			return ".gz"
		case mediaType == "application/octet-stream":
			return ".bin"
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
