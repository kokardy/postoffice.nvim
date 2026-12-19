package savedresp

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
)

// SavedResponse は Postman item.response の 1 要素を Neovim の response.show() 互換形式で表現する。
type SavedResponse struct {
	ID              string                  `json:"id"`
	Name            string                  `json:"name"`
	StatusCode      int                     `json:"status_code"`
	StatusText      string                  `json:"status_text"`
	Proto           string                  `json:"proto"`
	DurationMS      int64                   `json:"duration_ms"`
	SizeBytes       int                     `json:"size_bytes"`
	ContentType     string                  `json:"content_type"`
	Headers         []httpexec.KV           `json:"headers"`
	Body            string                  `json:"body"`
	IsBinary        bool                    `json:"is_binary"`
	Request         httpexec.RequestSummary `json:"request"`
	Timings         *httpexec.Timings       `json:"timings,omitempty"`
	PreviewLanguage string                  `json:"preview_language,omitempty"`
	Warnings        []string                `json:"warnings,omitempty"`
}

// SaveInput は実行結果を保存済みレスポンスとして書き込む際の入力構造。
type SaveInput struct {
	Name        string                  `json:"name"`
	StatusCode  int                     `json:"status_code"`
	StatusText  string                  `json:"status_text"`
	Proto       string                  `json:"proto"`
	DurationMS  int64                   `json:"duration_ms"`
	Timings     *httpexec.Timings       `json:"timings,omitempty"`
	SizeBytes   int                     `json:"size_bytes"`
	ContentType string                  `json:"content_type"`
	Headers     []httpexec.KV           `json:"headers"`
	Body        string                  `json:"body"`
	IsBinary    bool                    `json:"is_binary"`
	Request     httpexec.RequestSummary `json:"request"`
}

// List は collection.json 内の対象リクエストに紐づく保存済みレスポンス一覧を返す。
func List(sourcePath string, index int, itemID string) ([]SavedResponse, error) {
	root, err := postman.LoadCollectionRaw(sourcePath)
	if err != nil {
		return nil, err
	}
	item, err := findTargetItem(root, index, itemID)
	if err != nil {
		return nil, err
	}

	out := make([]SavedResponse, 0)
	rawResponses, ok := postman.AsSlice(item["response"])
	if !ok {
		return out, nil
	}
	for _, elem := range rawResponses {
		rm, ok := postman.AsMap(elem)
		if !ok {
			continue
		}
		out = append(out, normalizeSavedResponse(rm))
	}
	return out, nil
}

// Save は実行結果を Postman v2.1.0 形式の item.response に追記し、sourcePath へ原子的・非破壊で書き戻す。
func Save(sourcePath string, index int, itemID string, input SaveInput) (*SavedResponse, error) {
	targetPath := sourcePath
	if resolved, err := filepath.EvalSymlinks(sourcePath); err == nil {
		targetPath = resolved
	}

	var saved SavedResponse
	err := postman.WithFileLock(targetPath, func() error {
		root, err := postman.LoadCollectionRaw(targetPath)
		if err != nil {
			return err
		}
		item, err := findTargetItem(root, index, itemID)
		if err != nil {
			return err
		}

		name := strings.TrimSpace(input.Name)
		if name == "" {
			if input.StatusText != "" {
				name = input.StatusText
			} else {
				name = "Saved Response"
			}
		}

		maskedHeadersMap := make(map[string]struct{})
		statusPhrase := extractStatusPhrase(input.StatusCode, input.StatusText)
		respHeaders := make([]any, 0, len(input.Headers))
		for _, h := range input.Headers {
			val, masked := sanitizeSensitiveHeaderValue(h.Key, h.Value)
			if masked {
				maskedHeadersMap[http.CanonicalHeaderKey(strings.TrimSpace(h.Key))] = struct{}{}
			}
			respHeaders = append(respHeaders, map[string]any{
				"key":   h.Key,
				"value": val,
			})
		}

		reqMethod := strings.ToUpper(strings.TrimSpace(input.Request.Method))
		if reqMethod == "" {
			reqMethod = "GET"
		}
		origReq := map[string]any{
			"method": reqMethod,
		}
		if input.Request.URL != "" {
			normURL := postman.NormalizeURL(input.Request.URL)
			urlObj := postman.BuildPostmanURLObject(normURL.BaseURL, normURL.Query, normURL.PathVar)
			urlObj["raw"] = input.Request.URL
			origReq["url"] = urlObj
		}
		reqHeaders := make([]any, 0, len(input.Request.Headers))
		for _, h := range input.Request.Headers {
			val, masked := sanitizeSensitiveHeaderValue(h.Key, h.Value)
			if masked {
				maskedHeadersMap[http.CanonicalHeaderKey(strings.TrimSpace(h.Key))] = struct{}{}
			}
			reqHeaders = append(reqHeaders, map[string]any{
				"key":   h.Key,
				"value": val,
			})
		}
		origReq["header"] = reqHeaders
		if input.Request.Body != "" {
			origReq["body"] = map[string]any{
				"mode": "raw",
				"raw":  input.Request.Body,
			}
		}

		respID, idErr := newUUIDv4()
		if idErr != nil {
			return idErr
		}

		respMap := map[string]any{
			"id":              respID,
			"name":            name,
			"originalRequest": origReq,
			"status":          statusPhrase,
			"code":            input.StatusCode,
			"header":          respHeaders,
			"body":            input.Body,
			"responseTime":    input.DurationMS,
		}
		if input.Proto != "" {
			respMap["proto"] = input.Proto
		}
		if input.Timings != nil {
			respMap["timings"] = map[string]any{
				"dns_ms":   input.Timings.DNSMS,
				"tcp_ms":   input.Timings.TCPMS,
				"tls_ms":   input.Timings.TLSMS,
				"ttfb_ms":  input.Timings.TTFBMS,
				"total_ms": input.Timings.TotalMS,
			}
		}
		if lang := previewLanguageFromContentType(input.ContentType); lang != "" {
			respMap["_postman_previewlanguage"] = lang
		}

		var existing []any
		if cur, ok := postman.AsSlice(item["response"]); ok {
			existing = cur
		}
		item["response"] = append(existing, respMap)

		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(root); err != nil {
			return fmt.Errorf("failed to serialize collection.json: %w", err)
		}

		if err := writeFileAtomic(targetPath, buf.Bytes()); err != nil {
			return fmt.Errorf("failed to save collection.json: %w", err)
		}

		saved = normalizeSavedResponse(respMap)
		if len(maskedHeadersMap) > 0 {
			maskedNames := make([]string, 0, len(maskedHeadersMap))
			for k := range maskedHeadersMap {
				maskedNames = append(maskedNames, k)
			}
			sort.Strings(maskedNames)
			saved.Warnings = append(saved.Warnings, fmt.Sprintf("Automatically masked sensitive headers (%s) before saving. Please also check the response body for sensitive data", strings.Join(maskedNames, ", ")))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

func isSensitiveHeaderKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "api-key", "x-auth-token", "x-access-token":
		return true
	default:
		return false
	}
}

func isAlreadyMaskedAuthValue(trimmed string) bool {
	if sp := strings.IndexByte(trimmed, ' '); sp > 0 && sp < len(trimmed)-1 {
		scheme := trimmed[:sp]
		rest := strings.TrimSpace(trimmed[sp+1:])
		if rest == "********" && !strings.ContainsAny(scheme, "=\t") {
			return true
		}
	}
	lower := strings.ToLower(trimmed)
	switch {
	case strings.HasPrefix(lower, "digest "):
		return strings.Contains(lower, `response="********"`)
	case strings.HasPrefix(lower, "aws4-hmac-sha256 "):
		return strings.Contains(lower, "signature=********")
	case strings.HasPrefix(lower, "oauth "):
		return strings.Contains(lower, `oauth_signature="********"`)
	case strings.HasPrefix(lower, "hawk "):
		return strings.Contains(lower, `mac="********"`)
	case strings.HasPrefix(lower, "eg1-hmac-sha256 "):
		return strings.Contains(lower, "signature=********")
	default:
		return false
	}
}

func sanitizeSensitiveHeaderValue(key, val string) (string, bool) {
	if !isSensitiveHeaderKey(key) {
		return val, false
	}
	trimmed := strings.TrimSpace(val)
	if trimmed == "" || trimmed == "********" {
		return val, false
	}
	lowerKey := strings.ToLower(strings.TrimSpace(key))
	if (lowerKey == "authorization" || lowerKey == "proxy-authorization") && isAlreadyMaskedAuthValue(trimmed) {
		return val, false
	}
	return "********", true
}

type matchedLeaf struct {
	item map[string]any
	idx  int
}

func formatPlaceholderID(indices []int) string {
	parts := make([]string, len(indices))
	for i, idx := range indices {
		parts[i] = strconv.Itoa(idx)
	}
	return "po-item-" + strings.Join(parts, "-")
}

func findTargetItem(root map[string]any, index int, itemID string) (map[string]any, error) {
	items, ok := postman.AsSlice(root["item"])
	if !ok {
		return nil, fmt.Errorf("collection.json does not contain an item array")
	}

	var leaves []map[string]any
	var idMatches []matchedLeaf

	var walk func([]any, []int)
	walk = func(list []any, indexPath []int) {
		for i, elem := range list {
			m, ok := postman.AsMap(elem)
			if !ok {
				continue
			}
			curIdx := append(append([]int(nil), indexPath...), i)
			if sub, isGroup := postman.AsSlice(m["item"]); isGroup {
				walk(sub, curIdx)
				continue
			}
			leafIdx := len(leaves)
			leaves = append(leaves, m)
			if itemID != "" {
				explicitID := postman.ExtractString(m["id"])
				effectiveID := explicitID
				if effectiveID == "" {
					effectiveID = formatPlaceholderID(curIdx)
				}
				if effectiveID == itemID || explicitID == itemID {
					idMatches = append(idMatches, matchedLeaf{item: m, idx: leafIdx})
				}
			}
		}
	}
	walk(items, nil)

	if itemID != "" {
		if len(idMatches) == 0 {
			return nil, fmt.Errorf("target request not found (id=%q)", itemID)
		}
		if index >= 0 {
			for _, match := range idMatches {
				if match.idx == index {
					return match.item, nil
				}
			}
		}
		return idMatches[0].item, nil
	}
	if index >= 0 && index < len(leaves) {
		return leaves[index], nil
	}
	return nil, fmt.Errorf("request index %d is out of range (total requests: %d)", index, len(leaves))
}

func normalizeSavedResponse(m map[string]any) SavedResponse {
	code := extractInt(m["code"])
	rawStatus := postman.ExtractString(m["status"])
	statusText := formatStatusText(code, rawStatus)

	proto := postman.ExtractString(m["proto"])
	if proto == "" {
		proto = "HTTP/1.1"
	}

	durationMS := extractInt64(m["responseTime"])
	timings := extractTimings(m["timings"])
	if durationMS == 0 && timings != nil && timings.TotalMS > 0 {
		durationMS = timings.TotalMS
	}

	headers := make([]httpexec.KV, 0)
	contentType := ""
	for _, h := range postman.NormalizeHeaders(m["header"]) {
		if h.Disabled {
			continue
		}
		headers = append(headers, httpexec.KV{Key: h.Key, Value: h.Value})
		if contentType == "" && strings.EqualFold(h.Key, "Content-Type") {
			contentType = h.Value
		}
	}

	previewLang := postman.ExtractString(m["_postman_previewlanguage"])
	if contentType == "" && previewLang != "" {
		contentType = contentTypeFromPreviewLang(previewLang)
	}

	body := postman.ExtractString(m["body"])
	sizeBytes := len(body)
	isBinary := isBinaryBody(contentType, []byte(body))

	return SavedResponse{
		ID:              postman.ExtractString(m["id"]),
		Name:            postman.ExtractString(m["name"]),
		StatusCode:      code,
		StatusText:      statusText,
		Proto:           proto,
		DurationMS:      durationMS,
		SizeBytes:       sizeBytes,
		ContentType:     contentType,
		Headers:         headers,
		Body:            body,
		IsBinary:        isBinary,
		Request:         extractRequestSummary(m["originalRequest"]),
		Timings:         timings,
		PreviewLanguage: previewLang,
	}
}

func extractRequestSummary(v any) httpexec.RequestSummary {
	if v == nil {
		return httpexec.RequestSummary{Headers: []httpexec.KV{}}
	}
	if s, ok := v.(string); ok {
		return httpexec.RequestSummary{
			Method:  "GET",
			URL:     s,
			Headers: []httpexec.KV{},
		}
	}
	rm, ok := postman.AsMap(v)
	if !ok {
		return httpexec.RequestSummary{Headers: []httpexec.KV{}}
	}

	method := strings.ToUpper(postman.ExtractString(rm["method"]))
	if method == "" {
		method = "GET"
	}

	urlStr := ""
	if uMap, ok := postman.AsMap(rm["url"]); ok {
		urlStr = postman.ExtractString(uMap["raw"])
	}
	if urlStr == "" {
		norm := postman.NormalizeURL(rm["url"])
		urlStr = norm.BaseURL
		var qs []string
		for _, q := range norm.Query {
			if q.Disabled {
				continue
			}
			qs = append(qs, url.QueryEscape(q.Key)+"="+url.QueryEscape(q.Value))
		}
		if len(qs) > 0 {
			sep := "?"
			if strings.Contains(urlStr, "?") {
				sep = "&"
			}
			urlStr += sep + strings.Join(qs, "&")
		}
	}

	headers := make([]httpexec.KV, 0)
	for _, h := range postman.NormalizeHeaders(rm["header"]) {
		if h.Disabled {
			continue
		}
		headers = append(headers, httpexec.KV{Key: h.Key, Value: h.Value})
	}

	bodyStr := ""
	if nb := postman.NormalizeBody(rm["body"]); nb != nil && !nb.Disabled {
		switch nb.Mode {
		case "raw":
			bodyStr = nb.Raw
		case "graphql":
			if nb.GraphQL.Variables != "" {
				bodyStr = nb.GraphQL.Query + "\n\n" + nb.GraphQL.Variables
			} else {
				bodyStr = nb.GraphQL.Query
			}
		case "urlencoded":
			vals := url.Values{}
			for _, q := range nb.URLEncoded {
				if !q.Disabled {
					vals.Add(q.Key, q.Value)
				}
			}
			bodyStr = vals.Encode()
		case "formdata":
			var lines []string
			for _, fp := range nb.FormData {
				if fp.Disabled {
					continue
				}
				if fp.Type == "file" {
					lines = append(lines, fmt.Sprintf("%s=@%s", fp.Key, fp.Src))
				} else {
					lines = append(lines, fmt.Sprintf("%s=%s", fp.Key, fp.Value))
				}
			}
			bodyStr = strings.Join(lines, "\n")
		case "file":
			bodyStr = nb.FileSrc
		}
	}

	return httpexec.RequestSummary{
		Method:  method,
		URL:     urlStr,
		Headers: headers,
		Body:    bodyStr,
	}
}

func extractTimings(v any) *httpexec.Timings {
	m, ok := postman.AsMap(v)
	if !ok || len(m) == 0 {
		return nil
	}
	t := &httpexec.Timings{
		DNSMS:   extractInt64(m["dns_ms"]),
		TCPMS:   extractInt64(m["tcp_ms"]),
		TLSMS:   extractInt64(m["tls_ms"]),
		TTFBMS:  extractInt64(m["ttfb_ms"]),
		TotalMS: extractInt64(m["total_ms"]),
	}
	if t.TotalMS == 0 {
		if respMap, ok := postman.AsMap(m["response"]); ok {
			t.TotalMS = extractInt64(respMap["total"])
		}
	}
	return t
}

func formatStatusText(code int, rawStatus string) string {
	if code > 0 && rawStatus != "" {
		codePrefix := strconv.Itoa(code)
		if strings.HasPrefix(rawStatus, codePrefix) {
			return rawStatus
		}
		return fmt.Sprintf("%d %s", code, rawStatus)
	}
	if code > 0 {
		if st := http.StatusText(code); st != "" {
			return fmt.Sprintf("%d %s", code, st)
		}
		return strconv.Itoa(code)
	}
	return rawStatus
}

func extractStatusPhrase(code int, statusText string) string {
	s := strings.TrimSpace(statusText)
	if code > 0 {
		prefix := strconv.Itoa(code)
		if s == prefix {
			s = ""
		} else if strings.HasPrefix(s, prefix+" ") {
			s = strings.TrimSpace(strings.TrimPrefix(s, prefix))
		}
	}
	if s == "" && code > 0 {
		s = http.StatusText(code)
	}
	return s
}

func extractInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case string:
		i, _ := strconv.Atoi(strings.TrimSpace(n))
		return i
	default:
		return 0
	}
}

func extractInt64(v any) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	case string:
		i, _ := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i
	default:
		return 0
	}
}

func previewLanguageFromContentType(ct string) string {
	lower := strings.ToLower(ct)
	switch {
	case strings.Contains(lower, "json"):
		return "json"
	case strings.Contains(lower, "xml"):
		return "xml"
	case strings.Contains(lower, "html"):
		return "html"
	case strings.Contains(lower, "javascript"):
		return "javascript"
	case strings.Contains(lower, "text/plain"):
		return "text"
	default:
		return ""
	}
}

func contentTypeFromPreviewLang(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "json":
		return "application/json"
	case "xml":
		return "application/xml"
	case "html":
		return "text/html"
	case "javascript", "js":
		return "application/javascript"
	case "text", "plain":
		return "text/plain"
	default:
		return ""
	}
}

func isBinaryBody(ct string, data []byte) bool {
	lowerCT := strings.ToLower(ct)
	if strings.HasPrefix(lowerCT, "image/") ||
		strings.HasPrefix(lowerCT, "audio/") ||
		strings.HasPrefix(lowerCT, "video/") ||
		strings.Contains(lowerCT, "application/octet-stream") ||
		strings.Contains(lowerCT, "application/pdf") ||
		strings.Contains(lowerCT, "application/zip") {
		return true
	}
	if len(data) == 0 {
		return false
	}
	sample := data
	if len(sample) > 512 {
		cut := 512
		if (data[cut] & 0xc0) == 0x80 {
			for i := 0; i < 4 && cut > 0; i++ {
				cut--
				if utf8.RuneStart(data[cut]) {
					break
				}
			}
		}
		sample = data[:cut]
	}
	if !utf8.Valid(sample) {
		return true
	}
	for _, b := range sample {
		if b == 0 {
			return true
		}
	}
	return false
}

func writeFileAtomic(path string, data []byte) error {
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}

	dir := filepath.Dir(path)
	tmpFile, err := os.CreateTemp(dir, ".postoffice-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Chmod(mode); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

var randRead = rand.Read

func newUUIDv4() (string, error) {
	var b [16]byte
	n, err := randRead(b[:])
	if err != nil {
		return "", fmt.Errorf("savedresp: failed to generate cryptographic random bytes: %w", err)
	}
	if n != len(b) {
		return "", fmt.Errorf("savedresp: insufficient cryptographic random bytes read (%d/%d bytes)", n, len(b))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
