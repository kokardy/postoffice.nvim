package auth

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

type oauth2CacheKey struct {
	tokenURL   string
	clientID   string
	secret     string
	scope      string
	audience   string
	clientAuth string
}

type oauth2CacheEntry struct {
	accessToken string
	tokenType   string
	expiresAt   time.Time
}

var (
	oauth2CacheMu sync.Mutex
	oauth2Cache   = make(map[oauth2CacheKey]oauth2CacheEntry)
)

type oauth2TokenResponse struct {
	AccessToken      string `json:"access_token"`
	TokenType        string `json:"token_type"`
	ExpiresIn        int64  `json:"expires_in"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func applyOAuth2(cfg *Config, r *vars.Resolver, ctx RequestContext) (*Applied, error) {
	rawToken := cfg.Params["accessToken"]
	if rawToken == "" {
		rawToken = cfg.Params["token"]
	}
	accessToken, tokSec := expandParam(r, rawToken)

	headerPrefixRaw := cfg.Params["headerPrefix"]
	if headerPrefixRaw == "" {
		headerPrefixRaw = cfg.Params["tokenType"]
	}
	headerPrefix, prefSec := expandParam(r, headerPrefixRaw)

	addTokenTo, _ := expandParam(r, cfg.Params["addTokenTo"])
	addTokenTo = strings.ToLower(strings.TrimSpace(addTokenTo))
	if addTokenTo == "" {
		addTokenTo = "header"
	}

	queryParamKey, _ := expandParam(r, cfg.Params["queryParamKey"])
	queryParamKey = strings.TrimSpace(queryParamKey)
	if queryParamKey == "" {
		queryParamKey = "access_token"
	}

	fetchedFromCC := false
	var respTokenType string
	var ccWarnings []string

	if accessToken == "" {
		grantTypeRaw := cfg.Params["grant_type"]
		if grantTypeRaw == "" {
			grantTypeRaw = cfg.Params["grantType"]
		}
		grantType, _ := expandParam(r, grantTypeRaw)
		if strings.EqualFold(strings.TrimSpace(grantType), "client_credentials") {
			if ctx.DisableNetwork {
				return nil, nil
			}
			tok, tt, warnings, err := fetchOAuth2ClientCredentials(cfg, r, ctx)
			if err != nil {
				return nil, err
			}
			accessToken = tok
			respTokenType = tt
			ccWarnings = warnings
			fetchedFromCC = true
		}
	}

	if accessToken == "" {
		return nil, nil
	}

	if tokSec || fetchedFromCC {
		addSecret(r, accessToken)
	}

	if addTokenTo == "query" || addTokenTo == "queryparams" {
		return &Applied{
			QueryKey:   queryParamKey,
			QueryValue: accessToken,
			Warnings:   ccWarnings,
		}, nil
	}

	prefix := strings.TrimSpace(headerPrefix)
	if prefix == "" {
		if strings.EqualFold(strings.TrimSpace(respTokenType), "bearer") || respTokenType == "" {
			prefix = "Bearer"
		} else {
			prefix = strings.TrimSpace(respTokenType)
		}
	}

	headerVal := accessToken
	if prefix != "" {
		headerVal = prefix + " " + accessToken
	}
	if prefSec {
		addSecret(r, headerVal)
	}

	return &Applied{
		HeaderKey:   "Authorization",
		HeaderValue: headerVal,
		Warnings:    ccWarnings,
	}, nil
}

func fetchOAuth2ClientCredentials(cfg *Config, r *vars.Resolver, ctx RequestContext) (string, string, []string, error) {
	tokenURL, _ := expandParam(r, cfg.Params["accessTokenUrl"])
	if tokenURL == "" {
		tokenURL, _ = expandParam(r, cfg.Params["tokenUrl"])
	}
	tokenURL = strings.TrimSpace(tokenURL)
	if tokenURL == "" {
		return "", "", nil, fmt.Errorf("oauth2 client_credentials: accessTokenUrl が指定されていません")
	}

	parsedTokenURL, parseErr := url.Parse(tokenURL)
	if parseErr != nil {
		return "", "", nil, maskWrappedError(r, "oauth2 client_credentials: accessTokenUrl が不正です", parseErr)
	}
	tokenScheme := strings.ToLower(parsedTokenURL.Scheme)
	if (tokenScheme != "http" && tokenScheme != "https") || parsedTokenURL.Hostname() == "" {
		return "", "", nil, fmt.Errorf("oauth2 client_credentials: accessTokenUrl は有効な http または https URL である必要があります (%s)", maskText(r, tokenURL))
	}

	var warnings []string
	if tokenScheme == "http" {
		warnings = append(warnings, fmt.Sprintf("OAuth2 accessTokenUrl が暗号化されていない HTTP (%s) を使用しています。client_secret が平文で送信されるため HTTPS の利用を推奨します", maskText(r, parsedTokenURL.Host)))
	}

	clientID, cidSec := expandParam(r, cfg.Params["clientId"])
	clientSecret, _ := expandParam(r, cfg.Params["clientSecret"])
	scope, _ := expandParam(r, cfg.Params["scope"])
	audience, _ := expandParam(r, cfg.Params["audience"])

	clientAuthRaw := cfg.Params["client_authentication"]
	if clientAuthRaw == "" {
		clientAuthRaw = cfg.Params["clientAuthentication"]
	}
	clientAuth, _ := expandParam(r, clientAuthRaw)
	clientAuth = strings.ToLower(strings.TrimSpace(clientAuth))
	if clientAuth == "" {
		clientAuth = "header"
	}

	addSecret(r, clientSecret)
	if cidSec {
		addSecret(r, clientID)
	}

	now := ctx.now()
	cacheKey := oauth2CacheKey{
		tokenURL:   tokenURL,
		clientID:   clientID,
		secret:     clientSecret,
		scope:      scope,
		audience:   audience,
		clientAuth: clientAuth,
	}

	oauth2CacheMu.Lock()
	if ent, ok := oauth2Cache[cacheKey]; ok && now.Before(ent.expiresAt) {
		oauth2CacheMu.Unlock()
		return ent.accessToken, ent.tokenType, warnings, nil
	}
	oauth2CacheMu.Unlock()

	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	if scope != "" {
		form.Set("scope", scope)
	}
	if audience != "" {
		form.Set("audience", audience)
	}
	if clientAuth == "body" {
		form.Set("client_id", clientID)
		form.Set("client_secret", clientSecret)
	}

	reqCtx := ctx.Context
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", warnings, maskWrappedError(r, "oauth2 トークンリクエストの生成に失敗しました", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if clientAuth != "body" && (clientID != "" || clientSecret != "") {
		// RFC 6749 §2.3.1 に従い client_id / client_secret を form-encode してから Basic 認証文字列を組み立てる
		basicRaw := url.QueryEscape(clientID) + ":" + url.QueryEscape(clientSecret)
		basicEncoded := base64.StdEncoding.EncodeToString([]byte(basicRaw))
		addSecret(r, basicEncoded)
		req.Header.Set("Authorization", "Basic "+basicEncoded)
	}

	timeout := ctx.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: ctx.Insecure,
			},
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", warnings, maskWrappedError(r, "oauth2 トークン取得リクエストに失敗しました", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", "", warnings, fmt.Errorf("oauth2 トークンエンドポイントがリダイレクト (status=%d) を返しました。シークレット漏洩防止のためリダイレクトは追従しません", resp.StatusCode)
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", "", warnings, fmt.Errorf("oauth2 トークンレスポンスの読み取りに失敗しました: %w", err)
	}

	var parsed oauth2TokenResponse
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		if resp.StatusCode >= 400 {
			return "", "", warnings, fmt.Errorf("oauth2 トークン取得に失敗しました (status=%d): %s", resp.StatusCode, maskText(r, strings.TrimSpace(string(bodyBytes))))
		}
		return "", "", warnings, fmt.Errorf("oauth2 トークンレスポンスの JSON パースに失敗しました (status=%d): %w", resp.StatusCode, err)
	}

	if resp.StatusCode >= 400 || parsed.Error != "" {
		errMsg := parsed.Error
		if parsed.ErrorDescription != "" {
			errMsg += ": " + parsed.ErrorDescription
		}
		if errMsg == "" {
			errMsg = string(bodyBytes)
		}
		return "", "", warnings, fmt.Errorf("oauth2 トークン取得に失敗しました (status=%d): %s", resp.StatusCode, maskText(r, errMsg))
	}

	if parsed.AccessToken == "" {
		return "", "", warnings, fmt.Errorf("oauth2 トークンレスポンスに access_token が含まれていません")
	}

	addSecret(r, parsed.AccessToken)

	ttl := 5 * time.Minute
	if parsed.ExpiresIn > 0 {
		ttl = time.Duration(parsed.ExpiresIn) * time.Second
	}
	oauth2CacheMu.Lock()
	oauth2Cache[cacheKey] = oauth2CacheEntry{
		accessToken: parsed.AccessToken,
		tokenType:   parsed.TokenType,
		expiresAt:   now.Add(ttl),
	}
	oauth2CacheMu.Unlock()

	return parsed.AccessToken, parsed.TokenType, warnings, nil
}

func maskText(r *vars.Resolver, s string) string {
	if r == nil {
		return s
	}
	return r.Mask(s)
}

func maskWrappedError(r *vars.Resolver, msg string, err error) error {
	origMsg := err.Error()
	maskedMsg := maskText(r, origMsg)
	if maskedMsg == origMsg {
		return fmt.Errorf("%s: %w", msg, err)
	}
	return fmt.Errorf("%s: %s", msg, maskedMsg)
}
