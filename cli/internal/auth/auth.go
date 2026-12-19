package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

// Config は解決対象の認証設定を表す。
type Config struct {
	Type   string
	Params map[string]string
}

// HeaderKV は認証処理によって生成される HTTP ヘッダのキー・値ペアを表す。
type HeaderKV struct {
	Key   string
	Value string
}

// QueryKV は認証処理によって生成される URL クエリパラメータのキー・値ペアを表す。
type QueryKV struct {
	Key   string
	Value string
}

// RequestContext は署名・トークン生成時に参照するリクエストコンテキストを表す。
type RequestContext struct {
	Method         string
	URL            string
	Headers        []HeaderKV
	Body           []byte
	Context        context.Context
	Timeout        time.Duration
	Insecure       bool
	DisableNetwork bool
	Now            func() time.Time
	Nonce          func() string
}

func (c RequestContext) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now().UTC()
}

func (c RequestContext) nonce(byteLen int) (string, error) {
	if c.Nonce != nil {
		if n := c.Nonce(); n != "" {
			return n, nil
		}
	}
	return randomHex(byteLen)
}

var randRead = rand.Read

func fillRandomBytes(b []byte, label string) error {
	n, err := randRead(b)
	if err != nil {
		return fmt.Errorf("%s: failed to generate cryptographic random bytes: %w", label, err)
	}
	if n != len(b) {
		return fmt.Errorf("%s: insufficient cryptographic random bytes read (%d/%d bytes)", label, n, len(b))
	}
	return nil
}

func randomHex(byteLen int) (string, error) {
	if byteLen <= 0 {
		byteLen = 16
	}
	b := make([]byte, byteLen)
	if err := fillRandomBytes(b, "auth random"); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ResolveEffective は request -> 最も近い親 folder -> 上位 folder -> collection の順で有効な認証を解決する。
// type == "noauth" が見つかった場合は継承を打ち切り nil を返す。
func ResolveEffective(reqAuth *Config, folderAuths []*Config, collectionAuth *Config) *Config {
	if reqAuth != nil && reqAuth.Type != "" {
		if reqAuth.Type == "noauth" {
			return nil
		}
		return reqAuth
	}
	// folderAuths は外側 -> 内側の順で渡される想定のため逆順に探索する
	for i := len(folderAuths) - 1; i >= 0; i-- {
		fa := folderAuths[i]
		if fa != nil && fa.Type != "" {
			if fa.Type == "noauth" {
				return nil
			}
			return fa
		}
	}
	if collectionAuth != nil && collectionAuth.Type != "" {
		if collectionAuth.Type == "noauth" {
			return nil
		}
		return collectionAuth
	}
	return nil
}

// Applied は展開・適用された認証ヘッダとクエリパラメータを表す。
type Applied struct {
	HeaderKey   string
	HeaderValue string
	QueryKey    string
	QueryValue  string
	Headers     []HeaderKV
	QueryParams []QueryKV
	ResolvedURL string
	Warnings    []string
}

// AllHeaders は単一ヘッダ (HeaderKey/HeaderValue) と複数ヘッダ (Headers) を統合して返す。
func (a *Applied) AllHeaders() []HeaderKV {
	if a == nil {
		return nil
	}
	var out []HeaderKV
	if a.HeaderKey != "" {
		out = append(out, HeaderKV{Key: a.HeaderKey, Value: a.HeaderValue})
	}
	for _, h := range a.Headers {
		if h.Key == "" {
			continue
		}
		if a.HeaderKey != "" && strings.EqualFold(h.Key, a.HeaderKey) && h.Value == a.HeaderValue {
			continue
		}
		out = append(out, h)
	}
	return out
}

// AllQueryParams は単一クエリ (QueryKey/QueryValue) と複数クエリ (QueryParams) を統合して返す。
func (a *Applied) AllQueryParams() []QueryKV {
	if a == nil {
		return nil
	}
	var out []QueryKV
	if a.QueryKey != "" {
		out = append(out, QueryKV{Key: a.QueryKey, Value: a.QueryValue})
	}
	for _, q := range a.QueryParams {
		if q.Key == "" {
			continue
		}
		if a.QueryKey != "" && q.Key == a.QueryKey && q.Value == a.QueryValue {
			continue
		}
		out = append(out, q)
	}
	return out
}

// Apply は認証設定の変数を展開し、ヘッダまたはクエリパラメータとして返す。
// 機密変数が含まれていた場合は派生値も resolver のマスク対象へ登録する。
func Apply(cfg *Config, r *vars.Resolver) (*Applied, error) {
	return ApplyWithContext(cfg, r, RequestContext{})
}

// ApplyWithContext はリクエストコンテキストを考慮して認証設定を適用する。
func ApplyWithContext(cfg *Config, r *vars.Resolver, ctx RequestContext) (*Applied, error) {
	if cfg == nil || cfg.Type == "" || cfg.Type == "noauth" {
		return nil, nil
	}

	switch strings.ToLower(strings.TrimSpace(cfg.Type)) {
	case "bearer":
		token, _ := expandParam(r, cfg.Params["token"])
		if token == "" {
			return nil, nil
		}
		headerVal := "Bearer " + token
		addSecret(r, token)
		return &Applied{
			HeaderKey:   "Authorization",
			HeaderValue: headerVal,
		}, nil

	case "basic":
		user, uSec := expandParam(r, cfg.Params["username"])
		pass, _ := expandParam(r, cfg.Params["password"])
		if user == "" && pass == "" {
			return nil, nil
		}
		encoded := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
		headerVal := "Basic " + encoded
		addSecret(r, pass)
		addSecret(r, encoded)
		if uSec {
			addSecret(r, user)
		}
		return &Applied{
			HeaderKey:   "Authorization",
			HeaderValue: headerVal,
		}, nil

	case "apikey":
		k, kSec := expandParam(r, cfg.Params["key"])
		v, _ := expandParam(r, cfg.Params["value"])
		if k == "" {
			return nil, nil
		}
		in := strings.ToLower(strings.TrimSpace(cfg.Params["in"]))
		if in == "" {
			in = "header"
		}
		addSecret(r, v)
		if kSec {
			addSecret(r, k)
		}
		if in == "query" {
			return &Applied{
				QueryKey:   k,
				QueryValue: v,
			}, nil
		}
		return &Applied{
			HeaderKey:   k,
			HeaderValue: v,
		}, nil

	case "oauth2":
		return applyOAuth2(cfg, r, ctx)

	case "awsv4":
		return applyAWSv4(cfg, r, ctx)

	case "oauth1":
		return applyOAuth1(cfg, r, ctx)

	case "digest":
		return applyDigest(cfg, r, ctx)

	case "ntlm":
		return applyNTLM(cfg, r, ctx)

	case "hawk":
		return applyHawk(cfg, r, ctx)

	case "edgegrid":
		return applyEdgeGrid(cfg, r, ctx)

	default:
		// 未対応の認証方式はエラーにせずスキップ
		return nil, nil
	}
}

func expandParam(r *vars.Resolver, raw string) (string, bool) {
	if r == nil {
		return raw, false
	}
	return r.Expand(raw)
}

func addSecret(r *vars.Resolver, val string) {
	if r != nil && val != "" {
		r.AddSecret(val)
	}
}

func parseBoolParam(val string, defaultVal bool) bool {
	s := strings.ToLower(strings.TrimSpace(val))
	if s == "" {
		return defaultVal
	}
	switch s {
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	default:
		return defaultVal
	}
}

func findHeader(headers []HeaderKV, name string) (string, bool) {
	for _, h := range headers {
		if strings.EqualFold(h.Key, name) {
			return h.Value, true
		}
	}
	return "", false
}

// RequiresBody は認証ヘッダ/署名生成時にリクエストボディのバイト列が必要かどうかを返す。
func RequiresBody(cfg *Config, bodyMode string) bool {
	if cfg == nil || cfg.Type == "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Type)) {
	case "awsv4", "hawk", "edgegrid":
		return true
	case "oauth1":
		return strings.EqualFold(strings.TrimSpace(bodyMode), "urlencoded")
	case "digest":
		return strings.Contains(strings.ToLower(cfg.Params["qop"]), "auth-int")
	default:
		return false
	}
}

// IsRequestBound はリダイレクト時に再署名が必要なリクエスト単位の認証方式かどうかを返す。
func IsRequestBound(cfg *Config) bool {
	if cfg == nil || cfg.Type == "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Type)) {
	case "awsv4", "oauth1", "hawk", "edgegrid":
		return true
	case "digest":
		return strings.TrimSpace(cfg.Params["nonce"]) != ""
	default:
		return false
	}
}

// OriginKey は URL から正規化されたオリジン文字列 (scheme://host:port) を返す。
func OriginKey(u *url.URL) string {
	if u == nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		return scheme + "://" + host + ":" + port
	}
	return scheme + "://" + host
}
