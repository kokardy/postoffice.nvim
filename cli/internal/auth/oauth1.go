package auth

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

func applyOAuth1(cfg *Config, r *vars.Resolver, ctx RequestContext) (*Applied, error) {
	consumerKey, ckSec := expandParam(r, cfg.Params["consumerKey"])
	consumerSecret, _ := expandParam(r, cfg.Params["consumerSecret"])
	token, tSec := expandParam(r, cfg.Params["token"])
	tokenSecret, _ := expandParam(r, cfg.Params["tokenSecret"])
	sigMethod, _ := expandParam(r, cfg.Params["signatureMethod"])
	timestamp, _ := expandParam(r, cfg.Params["timestamp"])
	nonce, nSec := expandParam(r, cfg.Params["nonce"])
	version, _ := expandParam(r, cfg.Params["version"])
	realm, _ := expandParam(r, cfg.Params["realm"])
	callback, _ := expandParam(r, cfg.Params["callback"])
	verifier, _ := expandParam(r, cfg.Params["verifier"])
	addToHeaderRaw, _ := expandParam(r, cfg.Params["addParamsToHeader"])
	encodeSignRaw, _ := expandParam(r, cfg.Params["encodeOAuthSign"])
	addEmptyRaw, _ := expandParam(r, cfg.Params["addEmptyParamsToSign"])

	if consumerKey == "" && consumerSecret == "" {
		return nil, nil
	}
	if consumerKey == "" {
		return nil, fmt.Errorf("oauth1: consumerKey is required")
	}

	sigMethod = strings.ToUpper(strings.TrimSpace(sigMethod))
	if sigMethod == "" {
		sigMethod = "HMAC-SHA1"
	}
	switch sigMethod {
	case "HMAC-SHA1", "HMAC-SHA256", "PLAINTEXT":
	default:
		return nil, fmt.Errorf("oauth1: unsupported signatureMethod: %s", sigMethod)
	}

	if strings.TrimSpace(timestamp) == "" {
		timestamp = strconv.FormatInt(ctx.now().Unix(), 10)
	}
	if strings.TrimSpace(nonce) == "" {
		var nErr error
		nonce, nErr = ctx.nonce(8)
		if nErr != nil {
			return nil, nErr
		}
	}
	if strings.TrimSpace(version) == "" {
		version = "1.0"
	}

	addToHeader := parseBoolParam(addToHeaderRaw, true)
	encodeSign := parseBoolParam(encodeSignRaw, true)
	addEmpty := parseBoolParam(addEmptyRaw, false)

	addSecret(r, consumerSecret)
	addSecret(r, rfc5849Encode(consumerSecret))
	addSecret(r, tokenSecret)
	addSecret(r, rfc5849Encode(tokenSecret))
	if ckSec {
		addSecret(r, consumerKey)
		addSecret(r, rfc5849Encode(consumerKey))
	}
	if tSec {
		addSecret(r, token)
		addSecret(r, rfc5849Encode(token))
	}
	if nSec {
		addSecret(r, nonce)
		addSecret(r, rfc5849Encode(nonce))
	}

	oauthParams := []struct {
		k string
		v string
	}{
		{"oauth_consumer_key", consumerKey},
		{"oauth_nonce", nonce},
		{"oauth_signature_method", sigMethod},
		{"oauth_timestamp", timestamp},
	}
	if token != "" || addEmpty {
		oauthParams = append(oauthParams, struct{ k, v string }{"oauth_token", token})
	}
	if version != "" {
		oauthParams = append(oauthParams, struct{ k, v string }{"oauth_version", version})
	}
	if callback != "" {
		oauthParams = append(oauthParams, struct{ k, v string }{"oauth_callback", callback})
	}
	if verifier != "" {
		oauthParams = append(oauthParams, struct{ k, v string }{"oauth_verifier", verifier})
	}

	signingKey := rfc5849Encode(consumerSecret) + "&" + rfc5849Encode(tokenSecret)

	var signature string
	if sigMethod == "PLAINTEXT" {
		signature = signingKey
	} else {
		u, err := url.Parse(ctx.URL)
		if err != nil {
			return nil, fmt.Errorf("oauth1: failed to parse URL: %w", err)
		}
		method := strings.ToUpper(strings.TrimSpace(ctx.Method))
		if method == "" {
			method = "GET"
		}
		baseURI := oauth1BaseStringURI(u, ctx.Headers)

		type paramPair struct {
			ek string
			ev string
		}
		var allPairs []paramPair
		for _, op := range oauthParams {
			allPairs = append(allPairs, paramPair{
				ek: rfc5849Encode(op.k),
				ev: rfc5849Encode(op.v),
			})
		}
		if u.RawQuery != "" {
			if qVals, qErr := url.ParseQuery(u.RawQuery); qErr == nil {
				for k, vals := range qVals {
					ek := rfc5849Encode(k)
					for _, v := range vals {
						allPairs = append(allPairs, paramPair{ek: ek, ev: rfc5849Encode(v)})
					}
				}
			}
		}
		if ct, ok := findHeader(ctx.Headers, "Content-Type"); ok && len(ctx.Body) > 0 {
			mediaType := strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0]))
			if mediaType == "application/x-www-form-urlencoded" {
				if bVals, bErr := url.ParseQuery(string(ctx.Body)); bErr == nil {
					for k, vals := range bVals {
						ek := rfc5849Encode(k)
						for _, v := range vals {
							allPairs = append(allPairs, paramPair{ek: ek, ev: rfc5849Encode(v)})
						}
					}
				}
			}
		}

		sort.Slice(allPairs, func(i, j int) bool {
			if allPairs[i].ek != allPairs[j].ek {
				return allPairs[i].ek < allPairs[j].ek
			}
			return allPairs[i].ev < allPairs[j].ev
		})
		normParts := make([]string, 0, len(allPairs))
		for _, p := range allPairs {
			normParts = append(normParts, p.ek+"="+p.ev)
		}
		normParams := strings.Join(normParts, "&")

		baseString := rfc5849Encode(method) + "&" + rfc5849Encode(baseURI) + "&" + rfc5849Encode(normParams)
		switch sigMethod {
		case "HMAC-SHA1":
			mac := hmac.New(sha1.New, []byte(signingKey))
			_, _ = mac.Write([]byte(baseString))
			signature = base64.StdEncoding.EncodeToString(mac.Sum(nil))
		case "HMAC-SHA256":
			mac := hmac.New(sha256.New, []byte(signingKey))
			_, _ = mac.Write([]byte(baseString))
			signature = base64.StdEncoding.EncodeToString(mac.Sum(nil))
		}
	}

	addSecret(r, signature)
	encodedSig := rfc5849Encode(signature)
	addSecret(r, encodedSig)

	if !addToHeader {
		qParams := make([]QueryKV, 0, len(oauthParams)+1)
		for _, op := range oauthParams {
			qParams = append(qParams, QueryKV{Key: op.k, Value: op.v})
		}
		qParams = append(qParams, QueryKV{Key: "oauth_signature", Value: signature})
		return &Applied{
			QueryParams: qParams,
		}, nil
	}

	// Authorization: OAuth ...
	sort.Slice(oauthParams, func(i, j int) bool {
		return oauthParams[i].k < oauthParams[j].k
	})
	var parts []string
	if realm != "" {
		parts = append(parts, fmt.Sprintf(`realm="%s"`, rfc5849Encode(realm)))
	}
	for _, op := range oauthParams {
		parts = append(parts, fmt.Sprintf(`%s="%s"`, rfc5849Encode(op.k), rfc5849Encode(op.v)))
	}
	sigVal := signature
	if encodeSign {
		sigVal = encodedSig
	}
	parts = append(parts, fmt.Sprintf(`oauth_signature="%s"`, sigVal))

	return &Applied{
		HeaderKey:   "Authorization",
		HeaderValue: "OAuth " + strings.Join(parts, ", "),
	}, nil
}

func oauth1BaseStringURI(u *url.URL, headers []HeaderKV) string {
	if u == nil {
		return "/"
	}
	scheme := strings.ToLower(u.Scheme)
	authority := u.Host
	if hv, ok := findHeader(headers, "Host"); ok && strings.TrimSpace(hv) != "" {
		authority = strings.TrimSpace(hv)
	}

	var host, port string
	if authority != "" {
		if h, p, err := net.SplitHostPort(authority); err == nil {
			host = h
			port = p
		} else {
			host = strings.TrimPrefix(strings.TrimSuffix(authority, "]"), "[")
		}
	}
	host = strings.ToLower(host)
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" && !((scheme == "http" && port == "80") || (scheme == "https" && port == "443")) {
		host = host + ":" + port
	}

	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if scheme == "" && host == "" {
		return path
	}
	return scheme + "://" + host + path
}

func rfc5849Encode(s string) string {
	return awsPercentEncode(s)
}
