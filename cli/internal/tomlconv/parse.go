package tomlconv

import (
	"errors"
	"fmt"
	"math"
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
	return fmt.Sprintf("failed to parse TOML: %v", e.Err)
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

type rawScripts struct {
	PreRequest string `toml:"prerequest"`
	Test       string `toml:"test"`
}

type rawCollection struct {
	Name                         string         `toml:"name"`
	Description                  string         `toml:"description"`
	Version                      string         `toml:"version"`
	Variables                    map[string]any `toml:"variables"`
	Auth                         map[string]any `toml:"auth"`
	Scripts                      *rawScripts    `toml:"scripts"`
	ProtocolProfileBehavior      map[string]any `toml:"protocol_profile_behavior"`
	ProtocolProfileBehaviorCamel map[string]any `toml:"protocolProfileBehavior"`
}

type rawFolder struct {
	Path                         string         `toml:"path"`
	ID                           string         `toml:"id"`
	Description                  string         `toml:"description"`
	Variables                    map[string]any `toml:"variables"`
	Auth                         map[string]any `toml:"auth"`
	Scripts                      *rawScripts    `toml:"scripts"`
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
	Scripts                      *rawScripts    `toml:"scripts"`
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
		return nil, fmt.Errorf("failed to parse TOML: %w", err)
	}

	disabledMap := scanDisabledComments(text)

	doc := &Document{}
	if raw.Collection != nil {
		colPPB, err := parseProtocolProfileBehaviorStrict(
			raw.Collection.ProtocolProfileBehaviorCamel,
			raw.Collection.ProtocolProfileBehavior,
			"[collection.protocol_profile_behavior]",
		)
		if err != nil {
			return nil, err
		}
		doc.Collection = CollectionMeta{
			Name:                    raw.Collection.Name,
			Description:             raw.Collection.Description,
			Version:                 raw.Collection.Version,
			Variables:               buildKVEntries(raw.Collection.Variables, orderedSubKeys(meta, "collection.variables"), disabledMap["collection.variables"]),
			Auth:                    parseAuthMap(raw.Collection.Auth),
			Scripts:                 parseScripts(raw.Collection.Scripts),
			ProtocolProfileBehavior: colPPB,
		}
	}

	for i, rf := range raw.Folder {
		if strings.TrimSpace(rf.Path) == "" {
			return nil, fmt.Errorf("[[folder]] #%d: path is required", i+1)
		}
		fPPB, err := parseProtocolProfileBehaviorStrict(
			rf.ProtocolProfileBehaviorCamel,
			rf.ProtocolProfileBehavior,
			fmt.Sprintf("[[folder]] #%d [folder.protocol_profile_behavior]", i+1),
		)
		if err != nil {
			return nil, err
		}
		secKey := fmt.Sprintf("folder#%d.variables", i)
		doc.Folders = append(doc.Folders, Folder{
			Path:                    rf.Path,
			ID:                      rf.ID,
			Description:             rf.Description,
			Variables:               buildKVEntries(rf.Variables, orderedArraySubKeys(meta, "folder", i, "variables"), disabledMap[secKey]),
			Auth:                    parseAuthMap(rf.Auth),
			Scripts:                 parseScripts(rf.Scripts),
			ProtocolProfileBehavior: fPPB,
		})
	}

	for i, rr := range raw.Request {
		if strings.TrimSpace(rr.URL) == "" {
			return nil, fmt.Errorf("[[request]] #%d: url is required", i+1)
		}
		method := strings.ToUpper(strings.TrimSpace(rr.Method))
		if method == "" {
			method = "GET"
		}

		rPPB, err := parseProtocolProfileBehaviorStrict(
			rr.ProtocolProfileBehaviorCamel,
			rr.ProtocolProfileBehavior,
			fmt.Sprintf("[[request]] #%d [request.protocol_profile_behavior]", i+1),
		)
		if err != nil {
			return nil, err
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
			Scripts:                 parseScripts(rr.Scripts),
			ProtocolProfileBehavior: rPPB,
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
			return nil, false, fmt.Errorf("[[request]] #%d: shorthand body_type and [request.body] subtable cannot be specified together", reqIdx+1)
		}
		mode := strings.ToLower(strings.TrimSpace(postman.ExtractString(bv["mode"])))
		if mode == "" {
			return nil, false, fmt.Errorf("[[request]] #%d: mode is required in [request.body]", reqIdx+1)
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
			return nil, false, fmt.Errorf("[[request]] #%d: unsupported body.mode: %q", reqIdx+1, mode)
		}
		return b, true, nil

	default:
		return nil, false, fmt.Errorf("[[request]] #%d: invalid body type", reqIdx+1)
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

func parseScripts(rs *rawScripts) *Scripts {
	if rs == nil || (rs.PreRequest == "" && rs.Test == "") {
		return nil
	}
	return &Scripts{
		PreRequest: rs.PreRequest,
		Test:       rs.Test,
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

func parseProtocolProfileBehaviorStrict(camel, snake map[string]any, section string) (*ProtocolProfileBehavior, error) {
	return parseProtocolProfileBehavior([]map[string]any{camel, snake}, section, true)
}

func mapToProtocolProfileBehavior(m map[string]any) *ProtocolProfileBehavior {
	ppb, _ := parseProtocolProfileBehavior([]map[string]any{m}, "", false)
	return ppb
}

func parseProtocolProfileBehavior(layers []map[string]any, section string, strict bool) (*ProtocolProfileBehavior, error) {
	ppb := &ProtocolProfileBehavior{}

	for _, m := range layers {
		if len(m) == 0 {
			continue
		}

		// 決定的順序で処理し、camelCase を先・snake_case を後にして snake_case を優先する
		keys := sortedMapKeys(m)
		ordered := make([]string, 0, len(keys))
		var snakeKeys []string
		for _, k := range keys {
			switch k {
			case "follow_redirects", "max_redirects", "follow_original_http_method",
				"follow_authorization_header", "disable_body_pruning", "strict_ssl", "disabled_system_headers":
				snakeKeys = append(snakeKeys, k)
			default:
				ordered = append(ordered, k)
			}
		}
		ordered = append(ordered, snakeKeys...)

		for _, k := range ordered {
			v := m[k]
			switch k {
			case "follow_redirects", "followRedirects":
				b, ok := toBoolValue(v)
				if !ok {
					if strict {
						return nil, fmt.Errorf("%s: %s must be a boolean (bool)", section, k)
					}
					continue
				}
				ppb.FollowRedirects = &b
			case "max_redirects", "maxRedirects":
				n, ok := toIntValue(v)
				if !ok || (strict && n < 0) {
					if strict {
						return nil, fmt.Errorf("%s: %s must be a non-negative integer", section, k)
					}
					continue
				}
				ppb.MaxRedirects = &n
			case "follow_original_http_method", "followOriginalHttpMethod":
				b, ok := toBoolValue(v)
				if !ok {
					if strict {
						return nil, fmt.Errorf("%s: %s must be a boolean (bool)", section, k)
					}
					continue
				}
				ppb.FollowOriginalHttpMethod = &b
			case "follow_authorization_header", "followAuthorizationHeader":
				b, ok := toBoolValue(v)
				if !ok {
					if strict {
						return nil, fmt.Errorf("%s: %s must be a boolean (bool)", section, k)
					}
					continue
				}
				ppb.FollowAuthorizationHeader = &b
			case "disable_body_pruning", "disableBodyPruning":
				b, ok := toBoolValue(v)
				if !ok {
					if strict {
						return nil, fmt.Errorf("%s: %s must be a boolean (bool)", section, k)
					}
					continue
				}
				ppb.DisableBodyPruning = &b
			case "strict_ssl", "strictSSL":
				b, ok := toBoolValue(v)
				if !ok {
					if strict {
						return nil, fmt.Errorf("%s: %s must be a boolean (bool)", section, k)
					}
					continue
				}
				ppb.StrictSSL = &b
			case "disabled_system_headers", "disabledSystemHeaders":
				dm, ok := v.(map[string]any)
				if !ok {
					if strict {
						return nil, fmt.Errorf("%s: %s must be a table (key = bool)", section, k)
					}
					continue
				}
				if len(dm) > 0 {
					if ppb.DisabledSystemHeaders == nil {
						ppb.DisabledSystemHeaders = make(map[string]bool, len(dm))
					}
					for _, hk := range sortedMapKeys(dm) {
						hv := dm[hk]
						b, ok := toBoolValue(hv)
						if !ok {
							if strict {
								return nil, fmt.Errorf("%s: %s.%s must be a boolean (bool)", section, k, hk)
							}
							continue
						}
						ppb.DisabledSystemHeaders[hk] = b
					}
				}
			default:
				if ppb.Extra == nil {
					ppb.Extra = make(map[string]any)
				}
				ppb.Extra[k] = postman.DeepCopyValue(v)
			}
		}
	}
	if isEmptyPPB(ppb) {
		return nil, nil
	}
	return ppb, nil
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
		if n < int64(math.MinInt) || n > int64(math.MaxInt) {
			return 0, false
		}
		return int(n), true
	case int32:
		return int(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return 0, false
		}
		if n < float64(math.MinInt) || n > float64(math.MaxInt) {
			return 0, false
		}
		return int(n), true
	case float32:
		f := float64(n)
		if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
			return 0, false
		}
		if f < float64(math.MinInt) || f > float64(math.MaxInt) {
			return 0, false
		}
		return int(f), true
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
