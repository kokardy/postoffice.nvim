package vars

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"regexp"
	"sort"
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
	vars     map[string]Entry
	secrets  map[string]struct{}
	warnings map[string]struct{}
	dynCache map[string]string
}

// NewResolver は Global < Collection < Folder(外->内) < Environment の順で変数を登録する。
func NewResolver(globals *postman.Environment, collectionVars map[string]string, folderVars []map[string]string, env *postman.Environment) *Resolver {
	r := &Resolver{
		vars:     make(map[string]Entry),
		secrets:  make(map[string]struct{}),
		warnings: make(map[string]struct{}),
		dynCache: make(map[string]string),
	}

	if globals != nil {
		for k, v := range globals.EffectiveVars() {
			r.vars[k] = Entry{
				Key:    k,
				Value:  v.Value,
				Secret: v.Type == "secret",
			}
		}
	}

	for k, v := range collectionVars {
		r.vars[k] = Entry{
			Key:   k,
			Value: v,
		}
	}

	for _, fv := range folderVars {
		for k, v := range fv {
			r.vars[k] = Entry{
				Key:   k,
				Value: v,
			}
		}
	}

	if env != nil {
		for k, v := range env.EffectiveVars() {
			r.vars[k] = Entry{
				Key:    k,
				Value:  v.Value,
				Secret: v.Type == "secret",
			}
		}
	}

	return r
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
				r.addWarning(fmt.Sprintf("循環参照の変数があります: {{%s}}", name))
				return match
			}
			if entry.Secret {
				usedSecret = true
				if entry.Value != "" {
					r.secrets[entry.Value] = struct{}{}
				}
			}
			stack[name] = true
			expanded, innerSecret := r.expandRecursive(entry.Value, depth+1, stack)
			delete(stack, name)
			if innerSecret || entry.Secret {
				usedSecret = true
				if expanded != "" {
					r.secrets[expanded] = struct{}{}
				}
			}
			return expanded
		}

		if strings.HasPrefix(name, "$") {
			if dynVal, ok := r.evalDynamic(name); ok {
				return dynVal
			}
		}

		r.addWarning(fmt.Sprintf("未定義の変数があります: {{%s}}", name))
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
		expandedVal, _ := r.Expand(val)
		return lead + expandedVal
	})

	return prefix + replacedPath + suffix
}

// AddSecret は実行中に派生した機密文字列（認証ヘッダ値など）をマスク対象に追加登録する。
func (r *Resolver) AddSecret(val string) {
	if val == "" {
		return
	}
	r.secrets[val] = struct{}{}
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

func newUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		now := uint64(time.Now().UnixNano())
		binary.BigEndian.PutUint64(b[:8], now)
		binary.BigEndian.PutUint64(b[8:], now^0x5a5a5a5a5a5a5a5a)
	}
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
	if _, err := rand.Read(b[:]); err != nil {
		return minVal
	}
	n := binary.BigEndian.Uint32(b[:])
	return minVal + int(n%uint32(maxVal-minVal+1))
}
