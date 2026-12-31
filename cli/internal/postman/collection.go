package postman

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
)

const CollectionV21Schema = "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"

// Auth は v2.0.0 / v2.1.0 から正規化された認証設定を表す。
type Auth struct {
	Type   string
	Params map[string]string
}

// HeaderEntry は正規化された HTTP ヘッダを表す。
type HeaderEntry struct {
	Key         string
	Value       string
	Disabled    bool
	Description any
	Raw         map[string]any
}

// QueryEntry は正規化された URL クエリパラメータを表す。
type QueryEntry struct {
	Key         string
	Value       string
	Disabled    bool
	Description any
	Raw         map[string]any
	rawPair     string
}

// VariableEntry はコレクション/フォルダ/パス変数を表す。
type VariableEntry struct {
	Key         string
	Value       string
	Disabled    bool
	Description any
	Raw         map[string]any
}

// NormalizedURL は Postman の文字列または構造化 url を正規化したもの。
type NormalizedURL struct {
	BaseURL string // クエリ文字列 (?...) を除いた URL
	Query   []QueryEntry
	PathVar []VariableEntry
}

// FormPart は formdata の 1 要素を表す。
type FormPart struct {
	Key         string
	Value       string
	Src         string
	Type        string // "text" or "file"
	ContentType string
	Disabled    bool
}

// NormalizedBody は正規化されたリクエストボディを表す。
type NormalizedBody struct {
	Mode       string // raw, urlencoded, formdata, graphql, file
	Raw        string
	Language   string
	URLEncoded []QueryEntry
	FormData   []FormPart
	GraphQL    struct {
		Query     string
		Variables string
	}
	FileSrc  string
	Disabled bool
}

// LoadCollectionRaw は collection.json を生 JSON マップとして読み込む。
func LoadCollectionRaw(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read collection.json: %w", err)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("failed to parse collection.json: %w", err)
	}
	if root == nil {
		return nil, fmt.Errorf("collection.json is empty or not a valid JSON object")
	}
	return root, nil
}

// DeepCopyMap は map[string]any を再帰的にディープコピーする。
func DeepCopyMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = DeepCopyValue(v)
	}
	return dst
}

// DeepCopyValue は任意の JSON 値を再帰的にコピーする。
func DeepCopyValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return DeepCopyMap(val)
	case []any:
		cp := make([]any, len(val))
		for i, item := range val {
			cp[i] = DeepCopyValue(item)
		}
		return cp
	default:
		return val
	}
}

// AsMap は値を map[string]any として取得する。
func AsMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

// AsSlice は値を []any として取得する。
func AsSlice(v any) ([]any, bool) {
	s, ok := v.([]any)
	return s, ok
}

// ExtractString は値を文字列へ変換する。
func ExtractString(v any) string {
	if v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return s
	case float64:
		if s == float64(int64(s)) {
			return fmt.Sprintf("%d", int64(s))
		}
		return fmt.Sprintf("%v", s)
	case bool:
		if s {
			return "true"
		}
		return "false"
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprintf("%v", v)
		}
		return string(b)
	}
}

// ExtractBool は真偽値を取得する。
func ExtractBool(v any) bool {
	b, ok := v.(bool)
	return ok && b
}

// ExtractDescription は description (string | {content} | null) から本文文字列を抽出する。
func ExtractDescription(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	if m, ok := v.(map[string]any); ok {
		return ExtractString(m["content"])
	}
	return ""
}

// ExtractVersion は info.version (string | {major, minor, patch, identifier}) を文字列化する。
func ExtractVersion(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	if m, ok := v.(map[string]any); ok {
		major := ExtractString(m["major"])
		minor := ExtractString(m["minor"])
		patch := ExtractString(m["patch"])
		if major == "" && minor == "" && patch == "" {
			return ""
		}
		ver := fmt.Sprintf("%s.%s.%s", major, minor, patch)
		if id := ExtractString(m["identifier"]); id != "" {
			ver += "-" + id
		}
		return ver
	}
	return ""
}

// NormalizeAuth は v2.0.0 / v2.1.0 の auth オブジェクトを正規化する。
func NormalizeAuth(v any) *Auth {
	m, ok := AsMap(v)
	if !ok || len(m) == 0 {
		return nil
	}
	authType := ExtractString(m["type"])
	if authType == "" {
		return nil
	}
	out := &Auth{
		Type:   authType,
		Params: make(map[string]string),
	}
	rawAttrs, exists := m[authType]
	if !exists || rawAttrs == nil {
		return out
	}
	// v2.1.0: array of {key, value, type}
	if arr, ok := AsSlice(rawAttrs); ok {
		for _, elem := range arr {
			em, ok := AsMap(elem)
			if !ok {
				continue
			}
			k := ExtractString(em["key"])
			if k == "" {
				continue
			}
			out.Params[k] = ExtractString(em["value"])
		}
		return out
	}
	// v2.0.0: flat object
	if obj, ok := AsMap(rawAttrs); ok {
		for k, val := range obj {
			out.Params[k] = ExtractString(val)
		}
	}
	return out
}

// EncodeAuthV21 は Auth を Postman Collection v2.1.0 の JSON マップへ変換する。
func EncodeAuthV21(a *Auth) map[string]any {
	if a == nil || a.Type == "" {
		return nil
	}
	res := map[string]any{
		"type": a.Type,
	}
	if a.Type == "noauth" || len(a.Params) == 0 {
		return res
	}
	keys := make([]string, 0, len(a.Params))
	for k := range a.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	attrs := make([]any, 0, len(keys))
	for _, k := range keys {
		attrs = append(attrs, map[string]any{
			"key":   k,
			"value": a.Params[k],
			"type":  "string",
		})
	}
	res[a.Type] = attrs
	return res
}

// NormalizeVariables は collection/folder の variable 配列を正規化する。
func NormalizeVariables(v any) []VariableEntry {
	arr, ok := AsSlice(v)
	if !ok {
		return nil
	}
	out := make([]VariableEntry, 0, len(arr))
	for _, item := range arr {
		m, ok := AsMap(item)
		if !ok {
			continue
		}
		key := ExtractString(m["key"])
		if key == "" {
			key = ExtractString(m["name"])
		}
		if key == "" {
			continue
		}
		out = append(out, VariableEntry{
			Key:         key,
			Value:       ExtractString(m["value"]),
			Disabled:    ExtractBool(m["disabled"]),
			Description: m["description"],
			Raw:         m,
		})
	}
	return out
}

// NormalizeHeaders は header (string | array) を正規化する。
func NormalizeHeaders(v any) []HeaderEntry {
	if v == nil {
		return nil
	}
	if s, ok := v.(string); ok {
		var out []HeaderEntry
		for _, line := range strings.Split(s, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			idx := strings.Index(line, ":")
			if idx <= 0 {
				continue
			}
			out = append(out, HeaderEntry{
				Key:   strings.TrimSpace(line[:idx]),
				Value: strings.TrimSpace(line[idx+1:]),
			})
		}
		return out
	}
	arr, ok := AsSlice(v)
	if !ok {
		return nil
	}
	out := make([]HeaderEntry, 0, len(arr))
	for _, item := range arr {
		m, ok := AsMap(item)
		if !ok {
			continue
		}
		key := ExtractString(m["key"])
		if key == "" {
			continue
		}
		out = append(out, HeaderEntry{
			Key:         key,
			Value:       ExtractString(m["value"]),
			Disabled:    ExtractBool(m["disabled"]),
			Description: m["description"],
			Raw:         m,
		})
	}
	return out
}

// NormalizeURL は string または構造化 url オブジェクトを正規化する。
func NormalizeURL(v any) NormalizedURL {
	var res NormalizedURL
	if v == nil {
		return res
	}
	if s, ok := v.(string); ok {
		base, qs := splitQueryFromRaw(s)
		res.BaseURL = base
		res.Query = qs
		return res
	}
	m, ok := AsMap(v)
	if !ok {
		return res
	}

	raw := ExtractString(m["raw"])
	if raw == "" {
		raw = assembleRawURLFromObject(m)
	}
	base, rawQueries := splitQueryFromRaw(raw)
	res.BaseURL = base

	if qArr, ok := AsSlice(m["query"]); ok {
		for _, item := range qArr {
			qm, ok := AsMap(item)
			if !ok {
				continue
			}
			k := ExtractString(qm["key"])
			if k == "" {
				continue
			}
			res.Query = append(res.Query, QueryEntry{
				Key:         k,
				Value:       ExtractString(qm["value"]),
				Disabled:    ExtractBool(qm["disabled"]),
				Description: qm["description"],
				Raw:         qm,
			})
		}
	} else {
		res.Query = rawQueries
	}

	res.PathVar = NormalizeVariables(m["variable"])
	return res
}

func assembleRawURLFromObject(m map[string]any) string {
	var b strings.Builder
	proto := ExtractString(m["protocol"])
	if proto != "" {
		b.WriteString(proto)
		b.WriteString("://")
	}
	if h, exists := m["host"]; exists && h != nil {
		switch hv := h.(type) {
		case string:
			b.WriteString(hv)
		case []any:
			parts := make([]string, 0, len(hv))
			for _, p := range hv {
				parts = append(parts, ExtractString(p))
			}
			b.WriteString(strings.Join(parts, "."))
		}
	}
	if port := ExtractString(m["port"]); port != "" {
		b.WriteString(":")
		b.WriteString(port)
	}
	if p, exists := m["path"]; exists && p != nil {
		switch pv := p.(type) {
		case string:
			if pv != "" && !strings.HasPrefix(pv, "/") && b.Len() > 0 {
				b.WriteString("/")
			}
			b.WriteString(pv)
		case []any:
			parts := make([]string, 0, len(pv))
			for _, seg := range pv {
				if sm, ok := AsMap(seg); ok {
					parts = append(parts, ExtractString(sm["value"]))
				} else {
					parts = append(parts, ExtractString(seg))
				}
			}
			if len(parts) > 0 {
				if b.Len() > 0 {
					b.WriteString("/")
				}
				b.WriteString(strings.Join(parts, "/"))
			}
		}
	}
	return b.String()
}

func indexOutsideTemplate(s string, target byte) int {
	inTemplate := false
	for i := 0; i < len(s); i++ {
		if !inTemplate && i+1 < len(s) && s[i] == '{' && s[i+1] == '{' {
			inTemplate = true
			i++
			continue
		}
		if inTemplate && i+1 < len(s) && s[i] == '}' && s[i+1] == '}' {
			inTemplate = false
			i++
			continue
		}
		if !inTemplate && s[i] == target {
			return i
		}
	}
	return -1
}

func encodeQueryPartOutsideTemplates(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inTemplate := false
	for i := 0; i < len(s); i++ {
		if !inTemplate && i+1 < len(s) && s[i] == '{' && s[i+1] == '{' {
			inTemplate = true
			b.WriteString("{{")
			i++
			continue
		}
		if inTemplate && i+1 < len(s) && s[i] == '}' && s[i+1] == '}' {
			inTemplate = false
			b.WriteString("}}")
			i++
			continue
		}
		ch := s[i]
		if !inTemplate {
			switch ch {
			case '%', '&', '=', '#', '+', ' ':
				fmt.Fprintf(&b, "%%%02X", ch)
				continue
			}
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func splitQueryFromRaw(raw string) (string, []QueryEntry) {
	if raw == "" {
		return "", nil
	}
	// フラグメントがあれば除去対象として位置確認（{{...}} 内は無視）
	if hashIdx := indexOutsideTemplate(raw, '#'); hashIdx >= 0 {
		raw = raw[:hashIdx]
	}
	qIdx := indexOutsideTemplate(raw, '?')
	if qIdx < 0 {
		return raw, nil
	}
	base := raw[:qIdx]
	queryStr := raw[qIdx+1:]
	if queryStr == "" {
		return base, nil
	}
	var entries []QueryEntry
	for _, pair := range strings.Split(queryStr, "&") {
		if pair == "" {
			continue
		}
		k, v, hasEq := strings.Cut(pair, "=")
		dk, err := url.QueryUnescape(k)
		if err == nil {
			k = dk
		}
		if hasEq {
			dv, err := url.QueryUnescape(v)
			if err == nil {
				v = dv
			}
		}
		entries = append(entries, QueryEntry{
			Key:     k,
			Value:   v,
			rawPair: pair,
		})
	}
	return base, entries
}

// BuildPostmanURLObject はベース URL・クエリ・パス変数から構造化 url マップを構築する。
func BuildPostmanURLObject(baseURL string, queries []QueryEntry, pathVars []VariableEntry) map[string]any {
	hash := ""
	urlWithoutHash := baseURL
	if hashIdx := indexOutsideTemplate(urlWithoutHash, '#'); hashIdx >= 0 {
		hash = urlWithoutHash[hashIdx+1:]
		urlWithoutHash = urlWithoutHash[:hashIdx]
	}

	cleanBase, inlineQueries := splitQueryFromRaw(urlWithoutHash)
	allQueries := make([]QueryEntry, 0, len(inlineQueries)+len(queries))
	allQueries = append(allQueries, inlineQueries...)
	allQueries = append(allQueries, queries...)

	rawURL := cleanBase
	var activeParams []string
	for _, q := range allQueries {
		if q.Disabled {
			continue
		}
		if q.rawPair != "" {
			activeParams = append(activeParams, q.rawPair)
		} else {
			activeParams = append(activeParams, encodeQueryPartOutsideTemplates(q.Key)+"="+encodeQueryPartOutsideTemplates(q.Value))
		}
	}
	if len(activeParams) > 0 {
		rawURL = rawURL + "?" + strings.Join(activeParams, "&")
	}
	if hash != "" {
		rawURL = rawURL + "#" + hash
	}

	obj := map[string]any{
		"raw": rawURL,
	}
	if hash != "" {
		obj["hash"] = hash
	}

	// スキーム/ホスト/パスを壊さない範囲で構造化フィールドを構築
	work := cleanBase
	if idx := strings.Index(work, "://"); idx > 0 {
		proto := work[:idx]
		if !strings.Contains(proto, "{{") {
			obj["protocol"] = proto
			work = work[idx+3:]
		}
	}
	if work != "" {
		slashIdx := strings.Index(work, "/")
		hostPort := work
		pathPart := ""
		if slashIdx >= 0 {
			hostPort = work[:slashIdx]
			pathPart = work[slashIdx+1:]
		}
		if hostPort != "" {
			hostOnly := hostPort
			// 変数 {{...}} 内のコロンで誤分割しないよう末尾側の :port のみ判定
			if colonIdx := strings.LastIndex(hostPort, ":"); colonIdx > 0 && !strings.Contains(hostPort[colonIdx:], "}}") {
				hostOnly = hostPort[:colonIdx]
				portStr := hostPort[colonIdx+1:]
				if portStr != "" {
					obj["port"] = portStr
				}
			}
			if strings.Contains(hostOnly, "{{") {
				obj["host"] = []any{hostOnly}
			} else {
				segs := strings.Split(hostOnly, ".")
				hostArr := make([]any, 0, len(segs))
				for _, s := range segs {
					hostArr = append(hostArr, s)
				}
				obj["host"] = hostArr
			}
		}
		if pathPart != "" {
			segs := strings.Split(pathPart, "/")
			pathArr := make([]any, 0, len(segs))
			for _, s := range segs {
				if s != "" {
					pathArr = append(pathArr, s)
				}
			}
			if len(pathArr) > 0 {
				obj["path"] = pathArr
			}
		}
	}

	if len(allQueries) > 0 {
		qArr := make([]any, 0, len(allQueries))
		for _, q := range allQueries {
			qm := DeepCopyMap(q.Raw)
			if qm == nil {
				qm = map[string]any{}
			}
			qm["key"] = q.Key
			qm["value"] = q.Value
			if q.Disabled {
				qm["disabled"] = true
			} else {
				delete(qm, "disabled")
			}
			qArr = append(qArr, qm)
		}
		obj["query"] = qArr
	}

	if len(pathVars) > 0 {
		vArr := make([]any, 0, len(pathVars))
		for _, pv := range pathVars {
			vm := DeepCopyMap(pv.Raw)
			if vm == nil {
				vm = map[string]any{}
			}
			vm["key"] = pv.Key
			vm["value"] = pv.Value
			vArr = append(vArr, vm)
		}
		obj["variable"] = vArr
	}

	return obj
}

// NormalizeBody は request.body オブジェクトを正規化する。
func NormalizeBody(v any) *NormalizedBody {
	m, ok := AsMap(v)
	if !ok || len(m) == 0 {
		return nil
	}
	if ExtractBool(m["disabled"]) {
		return &NormalizedBody{Disabled: true}
	}
	mode := ExtractString(m["mode"])
	if mode == "" {
		return nil
	}
	b := &NormalizedBody{Mode: mode}
	switch mode {
	case "raw":
		b.Raw = ExtractString(m["raw"])
		if opts, ok := AsMap(m["options"]); ok {
			if rawOpts, ok := AsMap(opts["raw"]); ok {
				b.Language = ExtractString(rawOpts["language"])
			}
		}
	case "urlencoded":
		if arr, ok := AsSlice(m["urlencoded"]); ok {
			for _, elem := range arr {
				em, ok := AsMap(elem)
				if !ok {
					continue
				}
				k := ExtractString(em["key"])
				if k == "" {
					continue
				}
				b.URLEncoded = append(b.URLEncoded, QueryEntry{
					Key:      k,
					Value:    ExtractString(em["value"]),
					Disabled: ExtractBool(em["disabled"]),
					Raw:      em,
				})
			}
		}
	case "formdata":
		if arr, ok := AsSlice(m["formdata"]); ok {
			for _, elem := range arr {
				em, ok := AsMap(elem)
				if !ok {
					continue
				}
				k := ExtractString(em["key"])
				if k == "" {
					continue
				}
				partType := ExtractString(em["type"])
				if partType == "" {
					partType = "text"
				}
				var srcStr string
				if partType == "file" {
					switch sv := em["src"].(type) {
					case string:
						srcStr = sv
					case []any:
						if len(sv) > 0 {
							srcStr = ExtractString(sv[0])
						}
					}
				}
				b.FormData = append(b.FormData, FormPart{
					Key:         k,
					Value:       ExtractString(em["value"]),
					Src:         srcStr,
					Type:        partType,
					ContentType: ExtractString(em["contentType"]),
					Disabled:    ExtractBool(em["disabled"]),
				})
			}
		}
	case "graphql":
		if gql, ok := AsMap(m["graphql"]); ok {
			b.GraphQL.Query = ExtractString(gql["query"])
			b.GraphQL.Variables = ExtractString(gql["variables"])
		}
	case "file":
		if fm, ok := AsMap(m["file"]); ok {
			b.FileSrc = ExtractString(fm["src"])
		}
	}
	return b
}

// NormalizeProtocolProfileBehavior は protocolProfileBehavior オブジェクトを正規化して返す。
func NormalizeProtocolProfileBehavior(v any) map[string]any {
	m, ok := AsMap(v)
	if !ok || len(m) == 0 {
		return nil
	}
	return DeepCopyMap(m)
}

func isTOMLUnrepresentable(v any) bool {
	if v == nil {
		return true
	}
	if arr, ok := AsSlice(v); ok {
		for _, elem := range arr {
			if isTOMLUnrepresentable(elem) {
				return true
			}
		}
	}
	return false
}

// MergeProtocolProfileBehavior は TOML で表現できない元プロパティ（null 値等）のみを非破壊保持しつつ、
// ppb の内容で protocolProfileBehavior マップを構築して返す。結果が空の場合は nil を返す。
func MergeProtocolProfileBehavior(orig any, ppb map[string]any) map[string]any {
	out := make(map[string]any)
	if origMap, ok := AsMap(orig); ok {
		for k, v := range origMap {
			if isTOMLUnrepresentable(v) {
				out[k] = DeepCopyValue(v)
			}
		}
	}
	for k, v := range ppb {
		out[k] = DeepCopyValue(v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// NormalizeEvents は Postman の event 配列から有効な prerequest / test スクリプト文字列を抽出する。
func NormalizeEvents(v any) (prerequest string, test string) {
	arr, ok := AsSlice(v)
	if !ok {
		return "", ""
	}
	var preParts []string
	var testParts []string
	for _, elem := range arr {
		m, ok := AsMap(elem)
		if !ok || ExtractBool(m["disabled"]) {
			continue
		}
		listen := ExtractString(m["listen"])
		if listen != "prerequest" && listen != "test" {
			continue
		}
		script, ok := AsMap(m["script"])
		if !ok {
			continue
		}
		code := extractScriptExec(script["exec"])
		if code == "" {
			continue
		}
		if listen == "prerequest" {
			preParts = append(preParts, code)
		} else {
			testParts = append(testParts, code)
		}
	}
	return strings.Join(preParts, "\n"), strings.Join(testParts, "\n")
}

func extractScriptExec(v any) string {
	switch ev := v.(type) {
	case string:
		return ev
	case []any:
		if len(ev) == 0 {
			return ""
		}
		lines := make([]string, 0, len(ev))
		for _, item := range ev {
			lines = append(lines, ExtractString(item))
		}
		return strings.Join(lines, "\n")
	default:
		return ""
	}
}

func isSrcOnlyScriptEvent(m map[string]any) bool {
	script, ok := AsMap(m["script"])
	if !ok {
		return false
	}
	return ExtractString(script["src"]) != "" && extractScriptExec(script["exec"]) == ""
}

// MergeEvents は元の event 配列の disabled / 未知イベント・src のみイベントやメタデータを保持しつつ prerequest / test を非破壊マージする。
func MergeEvents(origRaw any, prerequest, test string) []any {
	origPre, origTest := NormalizeEvents(origRaw)
	prerequest = normalizeScriptForMerge(prerequest)
	test = normalizeScriptForMerge(test)
	preUnchanged := normalizeScriptForMerge(origPre) == prerequest
	testUnchanged := normalizeScriptForMerge(origTest) == test

	var out []any
	handledPre := false
	handledTest := false

	if origArr, ok := AsSlice(origRaw); ok {
		for _, elem := range origArr {
			m, ok := AsMap(elem)
			if !ok {
				out = append(out, DeepCopyValue(elem))
				continue
			}
			disabled := ExtractBool(m["disabled"])
			listen := ExtractString(m["listen"])
			if disabled || (listen != "prerequest" && listen != "test") || isSrcOnlyScriptEvent(m) {
				out = append(out, DeepCopyMap(m))
				continue
			}
			if listen == "prerequest" {
				if preUnchanged {
					out = append(out, DeepCopyMap(m))
					handledPre = true
					continue
				}
				if handledPre {
					continue
				}
				handledPre = true
				if prerequest != "" {
					out = append(out, updateEventMap(m, "prerequest", prerequest))
				}
				continue
			}
			// listen == "test"
			if testUnchanged {
				out = append(out, DeepCopyMap(m))
				handledTest = true
				continue
			}
			if handledTest {
				continue
			}
			handledTest = true
			if test != "" {
				out = append(out, updateEventMap(m, "test", test))
			}
		}
	}

	if !handledPre && prerequest != "" {
		out = append(out, newEventMap("prerequest", prerequest))
	}
	if !handledTest && test != "" {
		out = append(out, newEventMap("test", test))
	}
	return out
}

func normalizeScriptForMerge(code string) string {
	code = strings.ReplaceAll(code, "\r\n", "\n")
	return strings.TrimSuffix(code, "\n")
}

func splitLinesToAny(code string) []any {
	lines := strings.Split(code, "\n")
	arr := make([]any, 0, len(lines))
	for _, l := range lines {
		arr = append(arr, l)
	}
	return arr
}

func updateEventMap(orig map[string]any, listen, code string) map[string]any {
	cp := DeepCopyMap(orig)
	cp["listen"] = listen
	script, ok := AsMap(cp["script"])
	if !ok {
		script = map[string]any{}
	}
	if ExtractString(script["type"]) == "" {
		script["type"] = "text/javascript"
	}
	script["exec"] = splitLinesToAny(code)
	cp["script"] = script
	return cp
}

func newEventMap(listen, code string) map[string]any {
	return map[string]any{
		"listen": listen,
		"script": map[string]any{
			"type": "text/javascript",
			"exec": splitLinesToAny(code),
		},
	}
}
