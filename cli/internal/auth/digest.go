package auth

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"

	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

// DigestParams は HTTP Digest 認証ヘッダ生成に必要なパラメータを表す。
type DigestParams struct {
	Username  string
	Password  string
	Realm     string
	Nonce     string
	Algorithm string
	Qop       string
	NC        string
	CNonce    string
	Opaque    string
	Method    string
	URI       string
	Body      []byte
	NonceGen  func() string
}

func applyDigest(cfg *Config, r *vars.Resolver, ctx RequestContext) (*Applied, error) {
	username, uSec := expandParam(r, cfg.Params["username"])
	password, _ := expandParam(r, cfg.Params["password"])
	realm, _ := expandParam(r, cfg.Params["realm"])
	nonce, _ := expandParam(r, cfg.Params["nonce"])
	algorithm, _ := expandParam(r, cfg.Params["algorithm"])
	qop, _ := expandParam(r, cfg.Params["qop"])
	nc, _ := expandParam(r, cfg.Params["nc"])
	cnonce, _ := expandParam(r, cfg.Params["cnonce"])
	opaque, _ := expandParam(r, cfg.Params["opaque"])

	addSecret(r, password)
	if uSec {
		addSecret(r, username)
	}

	if strings.TrimSpace(nonce) == "" {
		// nonce 未設定時は 401 チャレンジ経由で解決するためここでは適用しない
		return nil, nil
	}

	reqURI := "/"
	if ctx.URL != "" {
		if u, err := url.Parse(ctx.URL); err == nil {
			if uri := u.RequestURI(); uri != "" {
				reqURI = uri
			}
		}
	}

	method := strings.ToUpper(strings.TrimSpace(ctx.Method))
	if method == "" {
		method = "GET"
	}

	headerVal, respHex, err := BuildDigestAuthorization(DigestParams{
		Username:  username,
		Password:  password,
		Realm:     realm,
		Nonce:     nonce,
		Algorithm: algorithm,
		Qop:       qop,
		NC:        nc,
		CNonce:    cnonce,
		Opaque:    opaque,
		Method:    method,
		URI:       reqURI,
		Body:      ctx.Body,
		NonceGen:  ctx.Nonce,
	})
	if err != nil {
		return nil, err
	}

	addSecret(r, respHex)

	return &Applied{
		HeaderKey:   "Authorization",
		HeaderValue: headerVal,
	}, nil
}

// BuildDigestAuthorization は Digest 認証パラメータから Authorization ヘッダ値と response ダイジェストを生成する。
func BuildDigestAuthorization(p DigestParams) (string, string, error) {
	if p.Nonce == "" {
		return "", "", fmt.Errorf("digest: nonce is required")
	}

	method := strings.ToUpper(strings.TrimSpace(p.Method))
	if method == "" {
		method = "GET"
	}
	uri := p.URI
	if uri == "" {
		uri = "/"
	}

	alg := strings.TrimSpace(p.Algorithm)
	if alg == "" {
		alg = "MD5"
	}
	upperAlg := strings.ToUpper(alg)
	if !isSupportedDigestAlgorithm(upperAlg) {
		return "", "", fmt.Errorf("digest: unsupported algorithm: %q", alg)
	}

	qop, err := selectDigestQop(p.Qop)
	if err != nil {
		return "", "", err
	}
	cnonce := strings.TrimSpace(p.CNonce)
	if (qop != "" || strings.HasSuffix(upperAlg, "-SESS")) && cnonce == "" {
		if p.NonceGen != nil {
			cnonce = p.NonceGen()
		}
		if cnonce == "" {
			var cErr error
			cnonce, cErr = randomHex(8)
			if cErr != nil {
				return "", "", cErr
			}
		}
	}

	nc := strings.TrimSpace(p.NC)
	if qop != "" && nc == "" {
		nc = "00000001"
	}

	ha1 := digestHashString(upperAlg, p.Username+":"+p.Realm+":"+p.Password)
	if strings.HasSuffix(upperAlg, "-SESS") {
		ha1 = digestHashString(upperAlg, ha1+":"+p.Nonce+":"+cnonce)
	}

	var ha2 string
	if qop == "auth-int" {
		bodyHash := digestHashBytes(upperAlg, p.Body)
		ha2 = digestHashString(upperAlg, method+":"+uri+":"+bodyHash)
	} else {
		ha2 = digestHashString(upperAlg, method+":"+uri)
	}

	var responseHex string
	if qop != "" {
		responseHex = digestHashString(upperAlg, ha1+":"+p.Nonce+":"+nc+":"+cnonce+":"+qop+":"+ha2)
	} else {
		responseHex = digestHashString(upperAlg, ha1+":"+p.Nonce+":"+ha2)
	}

	parts := []string{
		fmt.Sprintf(`username="%s"`, escapeDigestQuoted(p.Username)),
		fmt.Sprintf(`realm="%s"`, escapeDigestQuoted(p.Realm)),
		fmt.Sprintf(`nonce="%s"`, escapeDigestQuoted(p.Nonce)),
		fmt.Sprintf(`uri="%s"`, escapeDigestQuoted(uri)),
	}
	if p.Algorithm != "" {
		parts = append(parts, fmt.Sprintf(`algorithm=%s`, alg))
	}
	if qop != "" {
		parts = append(parts, fmt.Sprintf(`qop=%s`, qop))
		parts = append(parts, fmt.Sprintf(`nc=%s`, nc))
		parts = append(parts, fmt.Sprintf(`cnonce="%s"`, escapeDigestQuoted(cnonce)))
	} else if strings.HasSuffix(upperAlg, "-SESS") && cnonce != "" {
		parts = append(parts, fmt.Sprintf(`cnonce="%s"`, escapeDigestQuoted(cnonce)))
	}
	parts = append(parts, fmt.Sprintf(`response="%s"`, responseHex))
	if p.Opaque != "" {
		parts = append(parts, fmt.Sprintf(`opaque="%s"`, escapeDigestQuoted(p.Opaque)))
	}

	return "Digest " + strings.Join(parts, ", "), responseHex, nil
}

func isSupportedDigestAlgorithm(upperAlg string) bool {
	switch upperAlg {
	case "MD5", "MD5-SESS", "SHA-256", "SHA-256-SESS":
		return true
	default:
		return false
	}
}

func isAllowedDigestQop(opt string) bool {
	return opt == "auth" || opt == "auth-int"
}

func parseAllowedDigestQops(raw string) []string {
	var options []string
	for _, part := range strings.Split(raw, ",") {
		opt := strings.ToLower(strings.TrimSpace(part))
		if isAllowedDigestQop(opt) {
			options = append(options, opt)
		}
	}
	return options
}

func selectDigestQop(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	options := parseAllowedDigestQops(trimmed)
	if len(options) == 0 {
		return "", fmt.Errorf("digest: unsupported qop: %q", trimmed)
	}
	for _, opt := range options {
		if opt == "auth" {
			return "auth", nil
		}
	}
	return options[0], nil
}

func digestHashString(upperAlg string, s string) string {
	return digestHashBytes(upperAlg, []byte(s))
}

func digestHashBytes(upperAlg string, b []byte) string {
	if strings.HasPrefix(upperAlg, "SHA-256") {
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:])
	}
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

func escapeDigestQuoted(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}
