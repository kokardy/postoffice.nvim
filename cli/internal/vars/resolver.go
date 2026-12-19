package vars

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
)

const maxExpandDepth = 10

var (
	templatePattern = regexp.MustCompile(`\{\{([^{}]+)\}\}`)
	pathVarPattern  = regexp.MustCompile(`(^|/):([A-Za-z0-9_-]+)`)
)

// Entry はスコープ解決に利用する 1 変数エントリ。
type Entry struct {
	Key    string
	Value  string
	Secret bool
}

// Resolver はスコープ優先順位・動的変数・シークレットマスクを管理する。
type Resolver struct {
	globals         map[string]Entry
	collection      map[string]Entry
	folders         []map[string]Entry
	env             map[string]Entry
	local           map[string]Entry
	dirtyGlobals    map[string]*string
	dirtyCollection map[string]*string
	dirtyEnv        map[string]*string

	vars       map[string]Entry
	secretKeys map[string]map[string]bool
	secrets    map[string]struct{}
	warnings   map[string]struct{}
	dynCache   map[string]string
}

// NewResolver は Global < Collection < Folder(外->内) < Environment < Local の順で変数を登録する。
func NewResolver(globals *postman.Environment, collectionVars map[string]string, folderVars []map[string]string, env *postman.Environment) *Resolver {
	r := &Resolver{
		globals:         make(map[string]Entry),
		collection:      make(map[string]Entry),
		env:             make(map[string]Entry),
		local:           make(map[string]Entry),
		dirtyGlobals:    make(map[string]*string),
		dirtyCollection: make(map[string]*string),
		dirtyEnv:        make(map[string]*string),
		vars:            make(map[string]Entry),
		secretKeys:      make(map[string]map[string]bool),
		secrets:         make(map[string]struct{}),
		warnings:        make(map[string]struct{}),
		dynCache:        make(map[string]string),
	}

	if globals != nil {
		for _, v := range globals.Values {
			if v.Type == "secret" && v.Key != "" {
				r.markSecretKey("global", v.Key)
			}
		}
		for k, v := range globals.EffectiveVars() {
			isSecret := v.Type == "secret" || r.isSecretKey("global", k)
			if isSecret {
				r.markSecretKey("global", k)
			}
			r.globals[k] = Entry{
				Key:    k,
				Value:  v.Value,
				Secret: isSecret,
			}
		}
	}

	for k, v := range collectionVars {
		r.collection[k] = Entry{
			Key:   k,
			Value: v,
		}
	}

	for _, fv := range folderVars {
		m := make(map[string]Entry, len(fv))
		for k, v := range fv {
			m[k] = Entry{
				Key:   k,
				Value: v,
			}
		}
		r.folders = append(r.folders, m)
	}

	if env != nil {
		for _, v := range env.Values {
			if v.Type == "secret" && v.Key != "" {
				r.markSecretKey("environment", v.Key)
			}
		}
		for k, v := range env.EffectiveVars() {
			isSecret := v.Type == "secret" || r.isSecretKey("environment", k)
			if isSecret {
				r.markSecretKey("environment", k)
			}
			r.env[k] = Entry{
				Key:    k,
				Value:  v.Value,
				Secret: isSecret,
			}
		}
	}

	r.rebuildVars()
	return r
}

func (r *Resolver) rebuildVars() {
	merged := make(map[string]Entry)
	apply := func(src map[string]Entry) {
		for k, e := range src {
			merged[k] = e
			if e.Secret && e.Value != "" {
				r.registerSecretValue(e.Value)
			}
		}
	}
	apply(r.globals)
	apply(r.collection)
	for _, fv := range r.folders {
		apply(fv)
	}
	apply(r.env)
	apply(r.local)
	r.vars = merged
}

// ApplyCollectionState はローカル永続化されたコレクション変数状態を dirty フラグを立てずに適用する。
func (r *Resolver) ApplyCollectionState(state map[string]postman.StateEntry) {
	if len(state) == 0 {
		return
	}
	for k, st := range state {
		if st.Unset {
			delete(r.collection, k)
			continue
		}
		prevSecret := r.collection[k].Secret || r.isSecretKey("collection", k)
		if prevSecret {
			r.markSecretKey("collection", k)
		}
		r.collection[k] = Entry{
			Key:    k,
			Value:  st.Value,
			Secret: prevSecret,
		}
	}
	r.rebuildVars()
}

// Get は全スコープ解決後の変数値と存在有無を返す。
func (r *Resolver) Get(key string) (string, bool) {
	e, ok := r.vars[key]
	if !ok {
		return "", false
	}
	return e.Value, true
}

// Has は全スコープ解決後に変数が存在するか返す。
func (r *Resolver) Has(key string) bool {
	_, ok := r.vars[key]
	return ok
}

func (r *Resolver) scopeMap(scope string) (map[string]Entry, map[string]*string, bool) {
	switch scope {
	case "global":
		return r.globals, r.dirtyGlobals, true
	case "collection":
		return r.collection, r.dirtyCollection, true
	case "environment":
		return r.env, r.dirtyEnv, true
	case "local":
		return r.local, nil, true
	default:
		return nil, nil, false
	}
}

// GetScope は指定スコープ内の変数値と存在有無を返す。
func (r *Resolver) GetScope(scope, key string) (string, bool) {
	m, _, ok := r.scopeMap(scope)
	if !ok {
		return "", false
	}
	e, exists := m[key]
	if !exists {
		return "", false
	}
	return e.Value, true
}

func (r *Resolver) markSecretKey(scope, key string) {
	if scope == "" || key == "" {
		return
	}
	if r.secretKeys[scope] == nil {
		r.secretKeys[scope] = make(map[string]bool)
	}
	r.secretKeys[scope][key] = true
}

func (r *Resolver) isSecretKey(scope, key string) bool {
	if r.secretKeys == nil {
		return false
	}
	return r.secretKeys[scope][key]
}

// SetScope は指定スコープの変数を設定し、永続化対象スコープであれば変更を記録する。
func (r *Resolver) SetScope(scope, key, val string) {
	if key == "" {
		return
	}
	m, dirty, ok := r.scopeMap(scope)
	if !ok {
		return
	}
	isSecret := m[key].Secret || r.isSecretKey(scope, key)
	if isSecret {
		r.markSecretKey(scope, key)
		r.registerSecretValue(val)
	}
	m[key] = Entry{
		Key:    key,
		Value:  val,
		Secret: isSecret,
	}
	if dirty != nil {
		cp := val
		dirty[key] = &cp
	}
	r.rebuildVars()
}

// UnsetScope は指定スコープの変数を削除し、永続化対象スコープであれば nil 更新を記録する。
func (r *Resolver) UnsetScope(scope, key string) {
	if key == "" {
		return
	}
	m, dirty, ok := r.scopeMap(scope)
	if !ok {
		return
	}
	if m[key].Secret {
		r.markSecretKey(scope, key)
	}
	delete(m, key)
	if dirty != nil {
		dirty[key] = nil
	}
	r.rebuildVars()
}

// ClearScope は指定スコープの変数をすべて削除し、永続化対象スコープであれば全既存キーに nil 更新を記録する。
func (r *Resolver) ClearScope(scope string) {
	m, dirty, ok := r.scopeMap(scope)
	if !ok {
		return
	}
	if dirty != nil {
		for k := range m {
			dirty[k] = nil
		}
	}
	for k, e := range m {
		if e.Secret {
			r.markSecretKey(scope, k)
		}
		delete(m, k)
	}
	r.rebuildVars()
}

// ToMap は指定スコープ（"global", "collection", "environment", "local", "all" / ""）の変数マップのコピーを返す。
func (r *Resolver) ToMap(scope string) map[string]string {
	var src map[string]Entry
	if scope == "" || scope == "all" {
		src = r.vars
	} else {
		m, _, ok := r.scopeMap(scope)
		if !ok {
			return map[string]string{}
		}
		src = m
	}
	out := make(map[string]string, len(src))
	for k, e := range src {
		out[k] = e.Value
	}
	return out
}

func cloneDirtyMap(src map[string]*string) map[string]*string {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]*string, len(src))
	for k, v := range src {
		if v == nil {
			out[k] = nil
		} else {
			cp := *v
			out[k] = &cp
		}
	}
	return out
}

// DirtyEnv はスクリプト等で変更された environment スコープの差分を返す。
func (r *Resolver) DirtyEnv() map[string]*string {
	return cloneDirtyMap(r.dirtyEnv)
}

// DirtyGlobals はスクリプト等で変更された global スコープの差分を返す。
func (r *Resolver) DirtyGlobals() map[string]*string {
	return cloneDirtyMap(r.dirtyGlobals)
}

// DirtyCollection はスクリプト等で変更された collection スコープの差分を返す。
func (r *Resolver) DirtyCollection() map[string]*string {
	return cloneDirtyMap(r.dirtyCollection)
}

// Expand はテンプレート文字列内の {{var}} を再帰的に展開し、文字列中に機密変数が使われたかも返す。
func (r *Resolver) Expand(input string) (string, bool) {
	if input == "" || !strings.Contains(input, "{{") {
		return input, false
	}
	res, usedSecret := r.expandRecursive(input, 0, make(map[string]bool))
	return res, usedSecret
}

func (r *Resolver) expandRecursive(input string, depth int, stack map[string]bool) (string, bool) {
	if depth >= maxExpandDepth || !strings.Contains(input, "{{") {
		return input, false
	}
	usedSecret := false
	out := templatePattern.ReplaceAllStringFunc(input, func(match string) string {
		name := strings.TrimSpace(match[2 : len(match)-2])
		if name == "" {
			return match
		}
		if entry, ok := r.vars[name]; ok {
			if stack[name] {
				r.addWarning(fmt.Sprintf("Circular variable reference detected: {{%s}}", name))
				return match
			}
			if entry.Secret {
				usedSecret = true
				if entry.Value != "" {
					r.registerSecretValue(entry.Value)
				}
			}
			stack[name] = true
			expanded, innerSecret := r.expandRecursive(entry.Value, depth+1, stack)
			delete(stack, name)
			if innerSecret || entry.Secret {
				usedSecret = true
				if expanded != "" {
					r.registerSecretValue(expanded)
				}
			}
			return expanded
		}

		if strings.HasPrefix(name, "$") {
			if dynVal, ok := r.evalDynamic(name); ok {
				return dynVal
			}
		}

		r.addWarning(fmt.Sprintf("Undefined variable: {{%s}}", name))
		return match
	})
	return out, usedSecret
}

// ExpandURLPathVars は URL パス中の :param を path_variables で置換し、{{var}} も展開する。
func (r *Resolver) ExpandURLPathVars(rawURL string, pathVars map[string]string) string {
	expandedURL, _ := r.Expand(rawURL)
	if len(pathVars) == 0 {
		return expandedURL
	}

	// クエリ文字列より前のパス部のみを対象とする
	base := expandedURL
	suffix := ""
	if qIdx := strings.Index(expandedURL, "?"); qIdx >= 0 {
		base = expandedURL[:qIdx]
		suffix = expandedURL[qIdx:]
	}

	// scheme://host のスキーム区切りを避け、authority 以降を対象にする
	prefix := ""
	pathTarget := base
	if schemeIdx := strings.Index(base, "://"); schemeIdx >= 0 {
		rest := base[schemeIdx+3:]
		if slashIdx := strings.Index(rest, "/"); slashIdx >= 0 {
			prefix = base[:schemeIdx+3+slashIdx]
			pathTarget = rest[slashIdx:]
		} else {
			// パス部が存在しないため置換しない
			return expandedURL
		}
	}

	replacedPath := pathVarPattern.ReplaceAllStringFunc(pathTarget, func(m string) string {
		lead := ""
		key := m
		if strings.HasPrefix(m, "/") {
			lead = "/"
			key = m[1:]
		}
		key = strings.TrimPrefix(key, ":")
		val, ok := pathVars[key]
		if !ok {
			return m
		}
		expandedVal, usedSec := r.Expand(val)
		if usedSec && r.Mask(expandedVal) != expandedVal {
			r.registerSecretValue(expandedVal)
		}
		return lead + expandedVal
	})

	return prefix + replacedPath + suffix
}

func (r *Resolver) addQuotedVariant(val string) {
	if quoted := strconv.Quote(val); len(quoted) >= 2 {
		inner := quoted[1 : len(quoted)-1]
		if inner != "" && inner != val {
			r.secrets[inner] = struct{}{}
		}
	}
}

func (r *Resolver) registerSecretValue(val string) {
	if val == "" {
		return
	}
	r.secrets[val] = struct{}{}
	if q := url.QueryEscape(val); q != "" && q != val {
		r.secrets[q] = struct{}{}
		if rfc3986 := strings.ReplaceAll(q, "+", "%20"); rfc3986 != "" && rfc3986 != val && rfc3986 != q {
			r.secrets[rfc3986] = struct{}{}
		}
	}
	if p := url.PathEscape(val); p != "" && p != val {
		r.secrets[p] = struct{}{}
	}
	r.addQuotedVariant(val)
}

// AddSecret は実行中に派生した機密文字列（認証ヘッダ値など）をマスク対象に追加登録する。
func (r *Resolver) AddSecret(val string) {
	if val == "" {
		return
	}
	r.secrets[val] = struct{}{}
	r.addQuotedVariant(val)
}

// Mask は登録された機密値をすべて ******** に置換する。
func (r *Resolver) Mask(s string) string {
	if s == "" || len(r.secrets) == 0 {
		return s
	}
	// 長い文字列から置換して部分一致による取りこぼしを防ぐ
	list := make([]string, 0, len(r.secrets))
	for sec := range r.secrets {
		if sec != "" {
			list = append(list, sec)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if len(list[i]) != len(list[j]) {
			return len(list[i]) > len(list[j])
		}
		return list[i] < list[j]
	})
	out := s
	for _, sec := range list {
		out = strings.ReplaceAll(out, sec, "********")
	}
	return out
}

// Warnings は重複排除された警告メッセージ一覧をソート済みで返す。
func (r *Resolver) Warnings() []string {
	if len(r.warnings) == 0 {
		return nil
	}
	out := make([]string, 0, len(r.warnings))
	for w := range r.warnings {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

func (r *Resolver) addWarning(msg string) {
	r.warnings[msg] = struct{}{}
}

func (r *Resolver) evalDynamic(name string) (string, bool) {
	switch name {
	case "$guid", "$randomUUID":
		return newUUIDv4(), true
	case "$timestamp":
		return fmt.Sprintf("%d", time.Now().Unix()), true
	case "$isoTimestamp":
		return time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), true
	case "$randomInt":
		return fmt.Sprintf("%d", randInt(0, 1000)), true
	case "$randomEmail":
		return fmt.Sprintf("user%d@example.com", randInt(1000, 99999)), true
	default:
		return "", false
	}
}

var randRead = rand.Read

func fillRandomBytesVars(b []byte) {
	n, err := randRead(b)
	if err != nil {
		panic(fmt.Errorf("vars: failed to generate cryptographic random bytes: %w", err))
	}
	if n != len(b) {
		panic(fmt.Errorf("vars: insufficient cryptographic random bytes read (%d/%d bytes)", n, len(b)))
	}
}

func newUUIDv4() string {
	var b [16]byte
	fillRandomBytesVars(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func randInt(minVal, maxVal int) int {
	if maxVal <= minVal {
		return minVal
	}
	var b [4]byte
	fillRandomBytesVars(b[:])
	n := binary.BigEndian.Uint32(b[:])
	return minVal + int(n%uint32(maxVal-minVal+1))
}
