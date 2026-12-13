package auth

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

const maxChallengeBodyDrainBytes = 10 << 20

// NeedsChallenge は 401 チャレンジハンドシェイク（Digest/NTLM）が必要かどうかを返す。
func NeedsChallenge(cfg *Config) bool {
	if cfg == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Type)) {
	case "ntlm":
		return true
	case "digest":
		return strings.TrimSpace(cfg.Params["nonce"]) == ""
	default:
		return false
	}
}

// NewChallengeRoundTripper は 401 Digest リトライおよび NTLM Type 1 -> Type 2 -> Type 3 を処理する RoundTripper を返す。
func NewChallengeRoundTripper(base http.RoundTripper, cfg *Config, r *vars.Resolver) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	if !NeedsChallenge(cfg) {
		return base
	}
	return &challengeRoundTripper{
		base:     base,
		cfg:      cfg,
		resolver: r,
	}
}

type challengeRoundTripper struct {
	base          http.RoundTripper
	cfg           *Config
	resolver      *vars.Resolver
	mu            sync.Mutex
	initialOrigin string
	crossedOrigin bool
}

func (c *challengeRoundTripper) isAllowedOrigin(req *http.Request) bool {
	if req == nil {
		return false
	}
	cur := OriginKey(req.URL)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.initialOrigin == "" {
		c.initialOrigin = cur
		return true
	}
	if c.crossedOrigin || cur != c.initialOrigin {
		c.crossedOrigin = true
		return false
	}
	return true
}

func (c *challengeRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if !c.isAllowedOrigin(req) {
		return c.base.RoundTrip(req)
	}
	if req.Header.Get("Authorization") != "" {
		return c.base.RoundTrip(req)
	}
	if err := ensureRewindableBody(req); err != nil {
		return nil, err
	}

	switch strings.ToLower(strings.TrimSpace(c.cfg.Type)) {
	case "digest":
		return c.roundTripDigest(req)
	case "ntlm":
		return c.roundTripNTLM(req)
	default:
		return c.base.RoundTrip(req)
	}
}

func (c *challengeRoundTripper) roundTripDigest(req *http.Request) (*http.Response, error) {
	resp, err := c.base.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}

	rawChallenges := parseDigestChallenges(resp.Header.Values("WWW-Authenticate"))
	var digestCandidates []map[string]string
	for _, ch := range rawChallenges {
		if ch["nonce"] != "" {
			digestCandidates = append(digestCandidates, ch)
		}
	}
	if len(digestCandidates) == 0 {
		return resp, nil
	}

	drainAndClose(resp.Body)

	username, uSec := expandParam(c.resolver, c.cfg.Params["username"])
	password, _ := expandParam(c.resolver, c.cfg.Params["password"])
	cfgRealm, _ := expandParam(c.resolver, c.cfg.Params["realm"])
	cfgAlg, _ := expandParam(c.resolver, c.cfg.Params["algorithm"])
	cfgQop, _ := expandParam(c.resolver, c.cfg.Params["qop"])
	cfgNC, _ := expandParam(c.resolver, c.cfg.Params["nc"])
	cfgCNonce, _ := expandParam(c.resolver, c.cfg.Params["cnonce"])
	cfgOpaque, _ := expandParam(c.resolver, c.cfg.Params["opaque"])

	addSecret(c.resolver, password)
	if uSec {
		addSecret(c.resolver, username)
	}

	chParams, alg, qop, err := selectDigestChallenge(digestCandidates, cfgAlg, cfgQop)
	if err != nil {
		return nil, err
	}

	realm := chParams["realm"]
	if realm == "" {
		realm = cfgRealm
	}
	opaque := chParams["opaque"]
	if opaque == "" {
		opaque = cfgOpaque
	}

	var bodyBytes []byte
	if qop == "auth-int" && req.GetBody != nil {
		rc, bErr := req.GetBody()
		if bErr != nil {
			return nil, fmt.Errorf("digest: リクエストボディの再読み込みに失敗しました: %w", bErr)
		}
		bodyBytes, bErr = io.ReadAll(rc)
		_ = rc.Close()
		if bErr != nil {
			return nil, fmt.Errorf("digest: リクエストボディの読み取りに失敗しました: %w", bErr)
		}
	}

	reqURI := "/"
	if req.URL != nil {
		if u := req.URL.RequestURI(); u != "" {
			reqURI = u
		}
	}

	headerVal, respHex, err := BuildDigestAuthorization(DigestParams{
		Username:  username,
		Password:  password,
		Realm:     realm,
		Nonce:     chParams["nonce"],
		Algorithm: alg,
		Qop:       qop,
		NC:        cfgNC,
		CNonce:    cfgCNonce,
		Opaque:    opaque,
		Method:    req.Method,
		URI:       reqURI,
		Body:      bodyBytes,
	})
	if err != nil {
		return nil, err
	}

	addSecret(c.resolver, respHex)

	retryReq, err := cloneRequestWithBody(req)
	if err != nil {
		return nil, err
	}
	retryReq.Header.Set("Authorization", headerVal)
	return c.base.RoundTrip(retryReq)
}

func (c *challengeRoundTripper) roundTripNTLM(req *http.Request) (*http.Response, error) {
	req1, err := cloneRequestWithBody(req)
	if err != nil {
		return nil, err
	}
	type1B64 := BuildNTLMType1Message()
	req1.Header.Set("Authorization", "NTLM "+type1B64)

	resp, err := c.base.RoundTrip(req1)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}

	type2B64, ok := parseNTLMChallenge(resp.Header.Values("WWW-Authenticate"))
	if !ok {
		return resp, nil
	}
	drainAndClose(resp.Body)

	ch, err := ParseNTLMType2Message(type2B64)
	if err != nil {
		return nil, err
	}

	username, uSec := expandParam(c.resolver, c.cfg.Params["username"])
	password, _ := expandParam(c.resolver, c.cfg.Params["password"])
	domain, _ := expandParam(c.resolver, c.cfg.Params["domain"])
	workstation, _ := expandParam(c.resolver, c.cfg.Params["workstation"])

	addSecret(c.resolver, password)
	if uSec {
		addSecret(c.resolver, username)
	}

	type3B64, err := BuildNTLMType3Message(ch, username, password, domain, workstation, time.Now().UTC(), nil)
	if err != nil {
		return nil, err
	}
	addSecret(c.resolver, type3B64)

	req2, err := cloneRequestWithBody(req)
	if err != nil {
		return nil, err
	}
	req2.Header.Set("Authorization", "NTLM "+type3B64)
	return c.base.RoundTrip(req2)
}

func ensureRewindableBody(req *http.Request) error {
	if req.Body == nil || req.GetBody != nil {
		return nil
	}
	bodyBytes, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return fmt.Errorf("リクエストボディの読み取りに失敗しました: %w", err)
	}
	req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	req.ContentLength = int64(len(bodyBytes))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(bodyBytes)), nil
	}
	return nil
}

func cloneRequestWithBody(req *http.Request) (*http.Request, error) {
	cloned := req.Clone(req.Context())
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, fmt.Errorf("リクエストボディの再取得に失敗しました: %w", err)
		}
		cloned.Body = body
	}
	return cloned, nil
}

func drainAndClose(body io.ReadCloser) {
	if body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(body, maxChallengeBodyDrainBytes))
	_ = body.Close()
}

func resolveDigestAlgorithm(serverAlg, configuredAlg string) (string, error) {
	cfgTrim := strings.TrimSpace(configuredAlg)
	cfgUpper := strings.ToUpper(cfgTrim)
	if cfgUpper != "" && !isSupportedDigestAlgorithm(cfgUpper) {
		return "", fmt.Errorf("digest: 未対応の algorithm です: %q", cfgTrim)
	}

	srvTrim := strings.TrimSpace(serverAlg)
	srvUpper := strings.ToUpper(srvTrim)
	if srvUpper == "" {
		return cfgTrim, nil
	}
	if !isSupportedDigestAlgorithm(srvUpper) {
		return "", fmt.Errorf("digest: サーバーが未対応の algorithm を提示しました: %q", srvTrim)
	}
	if strings.HasPrefix(cfgUpper, "SHA-256") && strings.HasPrefix(srvUpper, "MD5") {
		return "", fmt.Errorf("digest: 設定されたアルゴリズム (%s) から弱いアルゴリズム (%s) へのダウングレードを拒否しました", cfgUpper, srvUpper)
	}
	return srvTrim, nil
}

func selectDigestChallenge(challenges []map[string]string, cfgAlg, cfgQop string) (map[string]string, string, string, error) {
	cfgUpper := strings.ToUpper(strings.TrimSpace(cfgAlg))
	var bestCh map[string]string
	var bestAlg, bestQop string
	bestScore := -1
	var firstErr error

	for _, ch := range challenges {
		alg, err := resolveDigestAlgorithm(ch["algorithm"], cfgAlg)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		qop, err := chooseDigestQop(ch["qop"], cfgQop)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}

		effUpper := strings.ToUpper(strings.TrimSpace(alg))
		if effUpper == "" {
			effUpper = "MD5"
		}
		score := 0
		if cfgUpper != "" && effUpper == cfgUpper {
			score += 2
		}
		if strings.HasPrefix(effUpper, "SHA-256") {
			score++
		}
		if score > bestScore {
			bestScore = score
			bestCh = ch
			bestAlg = alg
			bestQop = qop
		}
	}

	if bestCh == nil {
		if firstErr == nil {
			firstErr = fmt.Errorf("digest: 有効な認証チャレンジが見つかりませんでした")
		}
		return nil, "", "", firstErr
	}
	return bestCh, bestAlg, bestQop, nil
}

func chooseDigestQop(serverQop, preferredQop string) (string, error) {
	trimmed := strings.TrimSpace(serverQop)
	if trimmed == "" {
		return "", nil
	}
	offered := parseAllowedDigestQops(trimmed)
	if len(offered) == 0 {
		return "", fmt.Errorf("digest: サーバーが未対応の qop を提示しました: %q", trimmed)
	}
	pref := strings.ToLower(strings.TrimSpace(preferredQop))
	if pref != "" {
		for _, opt := range offered {
			if opt == pref {
				return opt, nil
			}
		}
	}
	for _, opt := range offered {
		if opt == "auth" {
			return "auth", nil
		}
	}
	return offered[0], nil
}

func parseNTLMChallenge(headers []string) (string, bool) {
	for _, h := range headers {
		for _, seg := range strings.Split(h, ",") {
			trimmed := strings.TrimSpace(seg)
			if len(trimmed) > 5 && strings.EqualFold(trimmed[:5], "NTLM ") {
				tok := strings.TrimSpace(trimmed[5:])
				if tok != "" {
					return tok, true
				}
			}
		}
	}
	return "", false
}

func parseDigestChallenges(headers []string) []map[string]string {
	var challenges []map[string]string
	for _, h := range headers {
		rest := findDigestPrefix(h)
		if rest == "" {
			continue
		}
		params := make(map[string]string)
		i := 0
		for i < len(rest) {
			for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == ',') {
				i++
			}
			if i >= len(rest) {
				break
			}
			eqIdx := strings.IndexByte(rest[i:], '=')
			if eqIdx < 0 {
				break
			}
			key := strings.ToLower(strings.TrimSpace(rest[i : i+eqIdx]))
			i += eqIdx + 1
			for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t') {
				i++
			}
			if i >= len(rest) {
				break
			}
			var val string
			if rest[i] == '"' {
				i++
				var b strings.Builder
				escaped := false
				for i < len(rest) {
					ch := rest[i]
					i++
					if escaped {
						b.WriteByte(ch)
						escaped = false
						continue
					}
					if ch == '\\' {
						escaped = true
						continue
					}
					if ch == '"' {
						break
					}
					b.WriteByte(ch)
				}
				val = b.String()
			} else {
				start := i
				for i < len(rest) && rest[i] != ',' {
					i++
				}
				val = strings.TrimSpace(rest[start:i])
			}
			if key != "" {
				params[key] = val
			}
		}
		if len(params) > 0 {
			challenges = append(challenges, params)
		}
	}
	return challenges
}

func findDigestPrefix(h string) string {
	trimmed := strings.TrimSpace(h)
	if len(trimmed) >= 7 && strings.EqualFold(trimmed[:7], "Digest ") {
		return strings.TrimSpace(trimmed[7:])
	}
	lower := strings.ToLower(h)
	idx := strings.Index(lower, "digest ")
	if idx < 0 {
		return ""
	}
	if idx > 0 && h[idx-1] != ' ' && h[idx-1] != ',' {
		return ""
	}
	return strings.TrimSpace(h[idx+7:])
}
