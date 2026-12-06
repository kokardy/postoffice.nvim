package tomlconv

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
)

// ParseError は行番号情報を保持する TOML パースエラー。
type ParseError struct {
	LineNum int
	Err     error
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("TOML の解析に失敗しました: %v", e.Err)
}

func (e *ParseError) Unwrap() error {
	return e.Err
}

// Line はエラーが発生した行番号（1-based、不明な場合は 0）を返す。
func (e *ParseError) Line() int {
	return e.LineNum
}

type rawDocument struct {
	Collection *rawCollection `toml:"collection"`
	Folder     []rawFolder    `toml:"folder"`
	Request    []rawRequest   `toml:"request"`
}

type rawCollection struct {
	Name                         string         `toml:"name"`
	Description                  string         `toml:"description"`
	Version                      string         `toml:"version"`
	Variables                    map[string]any `toml:"variables"`
	Auth                         map[string]any `toml:"auth"`
	ProtocolProfileBehavior      map[string]any `toml:"protocol_profile_behavior"`
	ProtocolProfileBehaviorCamel map[string]any `toml:"protocolProfileBehavior"`
}

type rawFolder struct {
	Path                         string         `toml:"path"`
	ID                           string         `toml:"id"`
	Description                  string         `toml:"description"`
	Variables                    map[string]any `toml:"variables"`
	Auth                         map[string]any `toml:"auth"`
	ProtocolProfileBehavior      map[string]any `toml:"protocol_profile_behavior"`
	ProtocolProfileBehaviorCamel map[string]any `toml:"protocolProfileBehavior"`
}

type rawRequest struct {
	ID                           string         `toml:"id"`
	Name                         string         `toml:"name"`
	Folder                       string         `toml:"folder"`
	Description                  string         `toml:"description"`
	Method                       string         `toml:"method"`
	URL                          string         `toml:"url"`
	Headers                      map[string]any `toml:"headers"`
	Query                        map[string]any `toml:"query"`
	PathVariables                map[string]any `toml:"path_variables"`
	Auth                         map[string]any `toml:"auth"`
	BodyType                     string         `toml:"body_type"`
	Body                         any            `toml:"body"`
	ProtocolProfileBehavior      map[string]any `toml:"protocol_profile_behavior"`
	ProtocolProfileBehaviorCamel map[string]any `toml:"protocolProfileBehavior"`
}

// ParseTOML は TOML テキストをパースし、バリデーションおよびコメント disabled 復元を行って Document を返す。
func ParseTOML(text string) (*Document, error) {
	var raw rawDocument
	meta, err := toml.Decode(text, &raw)
	if err != nil {
		var pe toml.ParseError
		if errors.As(err, &pe) {
			return nil, &ParseError{
				LineNum: pe.Position.Line,
				Err:     err,
			}
		}
		var pePtr *toml.ParseError
		if errors.As(err, &pePtr) && pePtr != nil {
			return nil, &ParseError{
				LineNum: pePtr.Position.Line,
				Err:     err,
			}
		}
		return nil, fmt.Errorf("TOML の解析に失敗しました: %w", err)
	}

	disabledMap := scanDisabledComments(text)

	doc := &Document{}
	if raw.Collection != nil {
		doc.Collection = CollectionMeta{
			Name:                    raw.Collection.Name,
			Description:             raw.Collection.Description,
			Version:                 raw.Collection.Version,
			Variables:               buildKVEntries(raw.Collection.Variables, orderedSubKeys(meta, "collection.variables"), disabledMap["collection.variables"]),
			Auth:                    parseAuthMap(raw.Collection.Auth),
			ProtocolProfileBehavior: mapToProtocolProfileBehavior(mergePPBMaps(raw.Collection.ProtocolProfileBehavior, raw.Collection.ProtocolProfileBehaviorCamel)),
		}
	}

	for i, rf := range raw.Folder {
		if strings.TrimSpace(rf.Path) == "" {
			return nil, fmt.Errorf("[[folder]] #%d: path は必須です", i+1)
		}
		secKey := fmt.Sprintf("folder#%d.variables", i)
		doc.Folders = append(doc.Folders, Folder{
			Path:                    rf.Path,
			ID:                      rf.ID,
			Description:             rf.Description,
			Variables:               buildKVEntries(rf.Variables, orderedArraySubKeys(meta, "folder", i, "variables"), disabledMap[secKey]),
			Auth:                    parseAuthMap(rf.Auth),
			ProtocolProfileBehavior: mapToProtocolProfileBehavior(mergePPBMaps(rf.ProtocolProfileBehavior, rf.ProtocolProfileBehaviorCamel)),
		})
	}

	for i, rr := range raw.Request {
		if strings.TrimSpace(rr.URL) == "" {
			return nil, fmt.Errorf("[[request]] #%d: url は必須です", i+1)
		}
		method := strings.ToUpper(strings.TrimSpace(rr.Method))
		if method == "" {
			method = "GET"
		}

		headersKey := fmt.Sprintf("request#%d.headers", i)
		queryKey := fmt.Sprintf("request#%d.query", i)
		bodyFieldsKey := fmt.Sprintf("request#%d.body.fields", i)

		req := Request{
			ID:                      rr.ID,
			Name:                    rr.Name,
			Folder:                  rr.Folder,
			Description:             rr.Description,
			Method:                  method,
			URL:                     rr.URL,
			Headers:                 buildKVEntries(rr.Headers, orderedArraySubKeys(meta, "request", i, "headers"), disabledMap[headersKey]),
			Query:                   buildKVEntries(rr.Query, orderedArraySubKeys(meta, "request", i, "query"), disabledMap[queryKey]),
			PathVariables:           buildKVEntries(rr.PathVariables, orderedArraySubKeys(meta, "request", i, "path_variables"), nil),
			Auth:                    parseAuthMap(rr.Auth),
			ProtocolProfileBehavior: mapToProtocolProfileBehavior(mergePPBMaps(rr.ProtocolProfileBehavior, rr.ProtocolProfileBehaviorCamel)),
		}

		body, hasBody, err := parseRequestBody(i, rr.BodyType, rr.Body, disabledMap[bodyFieldsKey])
		if err != nil {
			return nil, err
		}
		req.Body = body
		req.HasBody = hasBody
		doc.Requests = append(doc.Requests, req)
	}

	return doc, nil
}

func parseRequestBody(reqIdx int, bodyType string, rawBody any, disabledFields []KVEntry) (*Body, bool, error) {
	if rawBody == nil {
		if bodyType != "" {
			return &Body{
				Mode:     "raw",
				Language: bodyType,
			}, true, nil
		}
		return nil, false, nil
	}

	switch bv := rawBody.(type) {
	case string:
		return &Body{
			Mode:     "raw",
			Raw:      bv,
			Language: bodyType,
		}, true, nil

	case map[string]any:
		if bodyType != "" {
			return nil, false, fmt.Errorf("[[request]] #%d: 簡潔記法 (body_type) と [request.body] サブテーブルは同時に指定できません", reqIdx+1)
		}
		mode := strings.ToLower(strings.TrimSpace(postman.ExtractString(bv["mode"])))
		if mode == "" {
			return nil, false, fmt.Errorf("[[request]] #%d: [request.body] には mode が必須です", reqIdx+1)
		}
		b := &Body{Mode: mode}
		switch mode {
		case "raw":
			b.Raw = postman.ExtractString(bv["raw"])
			b.Language = postman.ExtractString(bv["language"])
		case "urlencoded":
			if fm, ok := bv["fields"].(map[string]any); ok {
				b.URLEncoded = buildKVEntries(fm, sortedMapKeys(fm), disabledFields)
			} else if len(disabledFields) > 0 {
				b.URLEncoded = append(b.URLEncoded, disabledFields...)
			}
		case "formdata":
			if arr, ok := bv["fields"].([]map[string]any); ok {
				for _, item := range arr {
					b.FormData = append(b.FormData, parseFormField(item))
				}
			} else if arrAny, ok := bv["fields"].([]any); ok {
				for _, elem := range arrAny {
					if item, ok := elem.(map[string]any); ok {
						b.FormData = append(b.FormData, parseFormField(item))
					}
				}
			}
		case "graphql":
			b.Query = postman.ExtractString(bv["query"])
			b.Variables = postman.ExtractString(bv["variables"])
		case "file":
			b.Src = postman.ExtractString(bv["src"])
		default:
			return nil, false, fmt.Errorf("[[request]] #%d: 未対応の body.mode です: %q", reqIdx+1, mode)
		}
		return b, true, nil

	default:
		return nil, false, fmt.Errorf("[[request]] #%d: body の型が不正です", reqIdx+1)
	}
}

func parseFormField(m map[string]any) FormField {
	return FormField{
		Key:         postman.ExtractString(m["key"]),
		Value:       postman.ExtractString(m["value"]),
		File:        postman.ExtractString(m["file"]),
		ContentType: postman.ExtractString(m["content_type"]),
		Disabled:    postman.ExtractBool(m["disabled"]),
	}
}

func parseAuthMap(m map[string]any) *Auth {
	if len(m) == 0 {
		return nil
	}
	t := strings.TrimSpace(postman.ExtractString(m["type"]))
	if t == "" {
		return nil
	}
	params := make(map[string]string)
	for k, v := range m {
		if k == "type" {
			continue
		}
		params[k] = postman.ExtractString(v)
	}
	return &Auth{
		Type:   t,
		Params: params,
	}
}

func mergePPBMaps(snake, camel map[string]any) map[string]any {
	if len(snake) == 0 && len(camel) == 0 {
		return nil
	}
	out := make(map[string]any, len(snake)+len(camel))
	for k, v := range camel {
		out[k] = v
	}
	for k, v := range snake {
		out[k] = v
	}
	return out
}

func mapToProtocolProfileBehavior(m map[string]any) *ProtocolProfileBehavior {
	if len(m) == 0 {
		return nil
	}
	ppb := &ProtocolProfileBehavior{}
	for k, v := range m {
		switch k {
		case "follow_redirects", "followRedirects":
			if b, ok := toBoolValue(v); ok {
				ppb.FollowRedirects = &b
			}
		case "max_redirects", "maxRedirects":
			if n, ok := toIntValue(v); ok {
				ppb.MaxRedirects = &n
			}
		case "follow_original_http_method", "followOriginalHttpMethod":
			if b, ok := toBoolValue(v); ok {
				ppb.FollowOriginalHttpMethod = &b
			}
		case "follow_authorization_header", "followAuthorizationHeader":
			if b, ok := toBoolValue(v); ok {
				ppb.FollowAuthorizationHeader = &b
			}
		case "disable_body_pruning", "disableBodyPruning":
			if b, ok := toBoolValue(v); ok {
				ppb.DisableBodyPruning = &b
			}
		case "strict_ssl", "strictSSL":
			if b, ok := toBoolValue(v); ok {
				ppb.StrictSSL = &b
			}
		case "disabled_system_headers", "disabledSystemHeaders":
			if dm, ok := v.(map[string]any); ok && len(dm) > 0 {
				if ppb.DisabledSystemHeaders == nil {
					ppb.DisabledSystemHeaders = make(map[string]bool, len(dm))
				}
				for hk, hv := range dm {
					if b, ok := toBoolValue(hv); ok {
						ppb.DisabledSystemHeaders[hk] = b
					}
				}
			}
		default:
			if ppb.Extra == nil {
				ppb.Extra = make(map[string]any)
			}
			ppb.Extra[k] = postman.DeepCopyValue(v)
		}
	}
	if isEmptyPPB(ppb) {
		return nil
	}
	return ppb
}

func isEmptyPPB(ppb *ProtocolProfileBehavior) bool {
	if ppb == nil {
		return true
	}
	return ppb.FollowRedirects == nil &&
		ppb.MaxRedirects == nil &&
		ppb.FollowOriginalHttpMethod == nil &&
		ppb.FollowAuthorizationHeader == nil &&
		ppb.DisableBodyPruning == nil &&
		ppb.StrictSSL == nil &&
		len(ppb.DisabledSystemHeaders) == 0 &&
		len(ppb.Extra) == 0
}

func toBoolValue(v any) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

func toIntValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case int32:
		return int(n), true
	case float64:
		return int(n), true
	case float32:
		return int(n), true
	default:
		return 0, false
	}
}

func buildKVEntries(m map[string]any, orderedKeys []string, disabled []KVEntry) []KVEntry {
	var out []KVEntry
	seen := make(map[string]bool)
	for _, k := range orderedKeys {
		if v, ok := m[k]; ok {
			out = append(out, KVEntry{
				Key:   k,
				Value: postman.ExtractString(v),
			})
			seen[k] = true
		}
	}
	// orderedKeys に漏れたキーがあればソート順に追加
	var extra []string
	for k := range m {
		if !seen[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	for _, k := range extra {
		out = append(out, KVEntry{
			Key:   k,
			Value: postman.ExtractString(m[k]),
		})
	}
	if len(disabled) > 0 {
		out = append(out, disabled...)
	}
	return out
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func orderedSubKeys(meta toml.MetaData, prefix string) []string {
	prefixDot := prefix + "."
	var keys []string
	seen := make(map[string]bool)
	for _, k := range meta.Keys() {
		s := k.String()
		if strings.HasPrefix(s, prefixDot) {
			rest := strings.TrimPrefix(s, prefixDot)
			// 単一キー（ネストなし）
			if !strings.Contains(rest, ".") && !seen[rest] {
				// k の末尾要素そのものをキー名として使う（クォートキー対策）
				if len(k) > 0 {
					rawKey := k[len(k)-1]
					if !seen[rawKey] {
						keys = append(keys, rawKey)
						seen[rawKey] = true
					}
				}
			}
		}
	}
	return keys
}

func orderedArraySubKeys(meta toml.MetaData, arrayName string, _ int, subTable string) []string {
	// BurntSushi/toml の meta.Keys() は出現順だが配列インデックスは持たない。
	// そのため対象サブテーブル配下のすべてのキー候補を出現順に記録し、呼び出し側で現在のマップ m に存在するかで絞る。
	// （同名の複数リクエストで同一キーが存在する場合も、マップのキー集合でフィルタされる）
	targetPrefix := arrayName + "." + subTable + "."
	var keys []string
	seen := make(map[string]bool)
	for _, k := range meta.Keys() {
		if len(k) == 3 && k[0] == arrayName && k[1] == subTable {
			_ = targetPrefix
			keyName := k[2]
			if !seen[keyName] {
				keys = append(keys, keyName)
				seen[keyName] = true
			}
		}
	}
	return keys
}

// scanDisabledComments は TOML テキストを行走査し、対象マップセクション内の `# key = "value"` コメントを抽出する。
func scanDisabledComments(text string) map[string][]KVEntry {
	res := make(map[string][]KVEntry)
	lines := strings.Split(text, "\n")

	folderIdx := -1
	reqIdx := -1
	currentSection := ""

	inMultiline := false
	multilineDelim := ""

	for _, rawLine := range lines {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)

		if inMultiline {
			if strings.Contains(line, multilineDelim) {
				inMultiline = false
				multilineDelim = ""
			}
			continue
		}

		// 複数行文字列の開始を簡易検出（コメント行以外）
		if !strings.HasPrefix(trimmed, "#") {
			if delim := detectUnclosedMultiline(line); delim != "" {
				inMultiline = true
				multilineDelim = delim
				continue
			}
		}

		if trimmed == "" {
			continue
		}

		// コメント行判定
		if strings.HasPrefix(trimmed, "#") {
			if isDisabledTargetSection(currentSection) {
				if kv, ok := tryParseDisabledCommentLine(trimmed); ok {
					res[currentSection] = append(res[currentSection], kv)
				}
			}
			continue
		}

		// テーブルヘッダ判定
		if strings.HasPrefix(trimmed, "[[") && strings.HasSuffix(trimmed, "]]") {
			header := strings.TrimSpace(trimmed[2 : len(trimmed)-2])
			switch header {
			case "folder":
				folderIdx++
				currentSection = fmt.Sprintf("folder#%d", folderIdx)
			case "request":
				reqIdx++
				currentSection = fmt.Sprintf("request#%d", reqIdx)
			default:
				currentSection = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			header := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			switch header {
			case "collection.variables":
				currentSection = "collection.variables"
			case "folder.variables":
				if folderIdx >= 0 {
					currentSection = fmt.Sprintf("folder#%d.variables", folderIdx)
				} else {
					currentSection = ""
				}
			case "request.headers":
				if reqIdx >= 0 {
					currentSection = fmt.Sprintf("request#%d.headers", reqIdx)
				} else {
					currentSection = ""
				}
			case "request.query":
				if reqIdx >= 0 {
					currentSection = fmt.Sprintf("request#%d.query", reqIdx)
				} else {
					currentSection = ""
				}
			case "request.body.fields":
				if reqIdx >= 0 {
					currentSection = fmt.Sprintf("request#%d.body.fields", reqIdx)
				} else {
					currentSection = ""
				}
			default:
				currentSection = ""
			}
			continue
		}
	}

	return res
}

func isDisabledTargetSection(sec string) bool {
	if sec == "" {
		return false
	}
	return sec == "collection.variables" ||
		strings.HasSuffix(sec, ".variables") ||
		strings.HasSuffix(sec, ".headers") ||
		strings.HasSuffix(sec, ".query") ||
		strings.HasSuffix(sec, ".body.fields")
}

func tryParseDisabledCommentLine(trimmedComment string) (KVEntry, bool) {
	afterHash := strings.TrimSpace(strings.TrimPrefix(trimmedComment, "#"))
	if afterHash == "" || !strings.Contains(afterHash, "=") {
		return KVEntry{}, false
	}
	var m map[string]any
	meta, err := toml.Decode(afterHash, &m)
	if err != nil || len(m) != 1 || len(meta.Keys()) != 1 {
		return KVEntry{}, false
	}
	for k, v := range m {
		strVal, ok := v.(string)
		if !ok {
			return KVEntry{}, false
		}
		return KVEntry{
			Key:      k,
			Value:    strVal,
			Disabled: true,
		}, true
	}
	return KVEntry{}, false
}

func detectUnclosedMultiline(line string) string {
	for _, delim := range []string{"'''", `"""`} {
		count := strings.Count(line, delim)
		if count%2 == 1 {
			return delim
		}
	}
	return ""
}
