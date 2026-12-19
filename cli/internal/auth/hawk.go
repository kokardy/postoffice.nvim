package auth

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"hash"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

func applyHawk(cfg *Config, r *vars.Resolver, ctx RequestContext) (*Applied, error) {
	authID, idSec := expandParam(r, cfg.Params["authId"])
	authKey, _ := expandParam(r, cfg.Params["authKey"])
	algorithm, _ := expandParam(r, cfg.Params["algorithm"])
	_, _ = expandParam(r, cfg.Params["user"])
	nonce, _ := expandParam(r, cfg.Params["nonce"])
	timestamp, _ := expandParam(r, cfg.Params["timestamp"])

	extRaw := cfg.Params["extraData"]
	if extRaw == "" {
		extRaw = cfg.Params["ext"]
	}
	ext, _ := expandParam(r, extRaw)

	app, _ := expandParam(r, cfg.Params["app"])
	dlgRaw := cfg.Params["dlg"]
	if dlgRaw == "" {
		dlgRaw = cfg.Params["delegation"]
	}
	dlg, _ := expandParam(r, dlgRaw)
	incHashRaw, _ := expandParam(r, cfg.Params["includePayloadHash"])

	if authID == "" && authKey == "" {
		return nil, nil
	}
	if authID == "" || authKey == "" {
		return nil, fmt.Errorf("hawk: both authId and authKey are required")
	}

	alg := strings.ToLower(strings.TrimSpace(algorithm))
	if alg == "" {
		alg = "sha256"
	}
	var newHash func() hash.Hash
	switch alg {
	case "sha256":
		newHash = sha256.New
	case "sha1":
		newHash = sha1.New
	default:
		return nil, fmt.Errorf("hawk: unsupported algorithm: %s", algorithm)
	}

	addSecret(r, authKey)
	if idSec {
		addSecret(r, authID)
	}

	ts := strings.TrimSpace(timestamp)
	if ts == "" {
		ts = strconv.FormatInt(ctx.now().Unix(), 10)
	}
	n := strings.TrimSpace(nonce)
	if n == "" {
		var nErr error
		n, nErr = ctx.nonce(4)
		if nErr != nil {
			return nil, nErr
		}
	}

	method := strings.ToUpper(strings.TrimSpace(ctx.Method))
	if method == "" {
		method = "GET"
	}

	u, err := url.Parse(ctx.URL)
	if err != nil {
		return nil, fmt.Errorf("hawk: failed to parse URL: %w", err)
	}
	resource := u.RequestURI()
	if resource == "" {
		resource = "/"
	}

	host, port := hawkHostPort(u, ctx.Headers)

	payloadHash := ""
	if parseBoolParam(incHashRaw, false) {
		ct := ""
		if rawCT, ok := findHeader(ctx.Headers, "Content-Type"); ok {
			ct = strings.ToLower(strings.TrimSpace(strings.Split(rawCT, ";")[0]))
		}
		h := newHash()
		_, _ = h.Write([]byte("hawk.1.payload\n"))
		_, _ = h.Write([]byte(ct))
		_, _ = h.Write([]byte("\n"))
		_, _ = h.Write(ctx.Body)
		_, _ = h.Write([]byte("\n"))
		payloadHash = base64.StdEncoding.EncodeToString(h.Sum(nil))
	}

	var norm strings.Builder
	norm.WriteString("hawk.1.header\n")
	norm.WriteString(ts)
	norm.WriteByte('\n')
	norm.WriteString(n)
	norm.WriteByte('\n')
	norm.WriteString(method)
	norm.WriteByte('\n')
	norm.WriteString(resource)
	norm.WriteByte('\n')
	norm.WriteString(host)
	norm.WriteByte('\n')
	norm.WriteString(port)
	norm.WriteByte('\n')
	norm.WriteString(payloadHash)
	norm.WriteByte('\n')
	norm.WriteString(ext)
	norm.WriteByte('\n')
	if app != "" {
		norm.WriteString(app)
		norm.WriteByte('\n')
		norm.WriteString(dlg)
		norm.WriteByte('\n')
	}

	hm := hmac.New(newHash, []byte(authKey))
	_, _ = hm.Write([]byte(norm.String()))
	macVal := base64.StdEncoding.EncodeToString(hm.Sum(nil))

	addSecret(r, macVal)

	parts := []string{
		fmt.Sprintf(`id="%s"`, escapeDigestQuoted(authID)),
		fmt.Sprintf(`ts="%s"`, escapeDigestQuoted(ts)),
		fmt.Sprintf(`nonce="%s"`, escapeDigestQuoted(n)),
	}
	if payloadHash != "" {
		parts = append(parts, fmt.Sprintf(`hash="%s"`, payloadHash))
	}
	if ext != "" {
		parts = append(parts, fmt.Sprintf(`ext="%s"`, escapeDigestQuoted(ext)))
	}
	parts = append(parts, fmt.Sprintf(`mac="%s"`, macVal))
	if app != "" {
		parts = append(parts, fmt.Sprintf(`app="%s"`, escapeDigestQuoted(app)))
	}
	if dlg != "" {
		parts = append(parts, fmt.Sprintf(`dlg="%s"`, escapeDigestQuoted(dlg)))
	}

	return &Applied{
		HeaderKey:   "Authorization",
		HeaderValue: "Hawk " + strings.Join(parts, ", "),
	}, nil
}

func hawkHostPort(u *url.URL, headers []HeaderKV) (string, string) {
	hostHeader, hasHostHeader := findHeader(headers, "Host")
	hostPort := u.Host
	if hasHostHeader && strings.TrimSpace(hostHeader) != "" {
		hostPort = strings.TrimSpace(hostHeader)
	}

	host := ""
	port := ""
	if h, p, err := net.SplitHostPort(hostPort); err == nil {
		host = h
		port = p
	} else {
		host = strings.TrimPrefix(strings.TrimSuffix(hostPort, "]"), "[")
		if u != nil && host == "" {
			host = u.Hostname()
		}
	}

	if port == "" && u != nil {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return strings.ToLower(host), port
}
