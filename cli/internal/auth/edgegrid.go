package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

const defaultEdgeGridMaxBody = 131072

func applyEdgeGrid(cfg *Config, r *vars.Resolver, ctx RequestContext) (*Applied, error) {
	accessToken, atSec := expandParam(r, cfg.Params["accessToken"])
	clientToken, ctSec := expandParam(r, cfg.Params["clientToken"])
	clientSecret, _ := expandParam(r, cfg.Params["clientSecret"])
	baseURI, _ := expandParam(r, cfg.Params["baseUri"])
	nonce, _ := expandParam(r, cfg.Params["nonce"])
	timestamp, _ := expandParam(r, cfg.Params["timestamp"])
	headersToSignRaw, _ := expandParam(r, cfg.Params["headersToSign"])
	maxBodyRaw, _ := expandParam(r, cfg.Params["maxBody"])

	if accessToken == "" && clientToken == "" && clientSecret == "" {
		return nil, nil
	}
	if accessToken == "" || clientToken == "" || clientSecret == "" {
		return nil, fmt.Errorf("edgegrid: accessToken, clientToken, clientSecret はすべて必須です")
	}

	addSecret(r, clientSecret)
	if atSec {
		addSecret(r, accessToken)
	}
	if ctSec {
		addSecret(r, clientToken)
	}

	ts := strings.TrimSpace(timestamp)
	if ts == "" {
		ts = ctx.now().UTC().Format("20060102T15:04:05+0000")
	}

	n := strings.TrimSpace(nonce)
	if n == "" {
		if ctx.Nonce != nil {
			n = ctx.Nonce()
		}
		if n == "" {
			n = newEdgeGridUUIDv4()
		}
	}

	maxBody := defaultEdgeGridMaxBody
	if strings.TrimSpace(maxBodyRaw) != "" {
		if v, err := strconv.Atoi(strings.TrimSpace(maxBodyRaw)); err == nil && v > 0 {
			maxBody = v
		}
	}

	u, resolvedFromBase, err := resolveEdgeGridURL(ctx.URL, baseURI)
	if err != nil {
		return nil, fmt.Errorf("edgegrid: URL のパースに失敗しました: %w", err)
	}

	method := strings.ToUpper(strings.TrimSpace(ctx.Method))
	if method == "" {
		method = "GET"
	}

	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Host)
	if hv, ok := findHeader(ctx.Headers, "Host"); ok && strings.TrimSpace(hv) != "" {
		host = strings.ToLower(strings.TrimSpace(hv))
	}
	pathQuery := u.RequestURI()
	if pathQuery == "" {
		pathQuery = "/"
	}

	canonicalHeaders := buildEdgeGridHeaders(headersToSignRaw, ctx.Headers)

	contentHash := ""
	if method == "POST" && len(ctx.Body) > 0 {
		bodySlice := ctx.Body
		if len(bodySlice) > maxBody {
			bodySlice = bodySlice[:maxBody]
		}
		sum := sha256.Sum256(bodySlice)
		contentHash = base64.StdEncoding.EncodeToString(sum[:])
	}

	authData := fmt.Sprintf("EG1-HMAC-SHA256 client_token=%s;access_token=%s;timestamp=%s;nonce=%s;",
		clientToken, accessToken, ts, n)

	dataToSign := strings.Join([]string{
		method,
		scheme,
		host,
		pathQuery,
		canonicalHeaders,
		contentHash,
		authData,
	}, "\t")

	signingKey := base64.StdEncoding.EncodeToString(hmacSHA256Bytes([]byte(clientSecret), ts))
	signature := base64.StdEncoding.EncodeToString(hmacSHA256Bytes([]byte(signingKey), dataToSign))

	addSecret(r, signingKey)
	addSecret(r, signature)

	applied := &Applied{
		HeaderKey:   "Authorization",
		HeaderValue: authData + "signature=" + signature,
	}
	if resolvedFromBase {
		applied.ResolvedURL = u.String()
	}
	return applied, nil
}

func resolveEdgeGridURL(rawURL, baseURI string) (*url.URL, bool, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, false, err
	}
	if u.Scheme == "" && baseURI != "" {
		bu, bErr := url.Parse(baseURI)
		if bErr != nil {
			return nil, false, bErr
		}
		return bu.ResolveReference(u), true, nil
	}
	return u, false, nil
}

func buildEdgeGridHeaders(headersToSignRaw string, headers []HeaderKV) string {
	if strings.TrimSpace(headersToSignRaw) == "" {
		return ""
	}
	names := strings.FieldsFunc(headersToSignRaw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	})
	var entries []string
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if val, ok := findHeader(headers, name); ok {
			entries = append(entries, strings.ToLower(name)+":"+collapseSpaces(val))
		}
	}
	return strings.Join(entries, "\t")
}

func newEdgeGridUUIDv4() string {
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
