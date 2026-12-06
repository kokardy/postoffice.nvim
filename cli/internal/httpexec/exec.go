package httpexec

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kokardy/postoffice.nvim/cli/internal/auth"
	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
	"github.com/kokardy/postoffice.nvim/cli/internal/tomlconv"
	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

const maxVerboseBodyBytes = 8192

// Options は run / curl 共通の実行オプション。
type Options struct {
	Index       int
	EnvPath     string
	GlobalsPath string
	BaseDir     string
	TimeoutMS   int
	Insecure    bool
}

// KV は展開済みのキー・値ペア。
type KV struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ResolvedFormPart は展開・パス解決済みの formdata パート。
type ResolvedFormPart struct {
	Key         string
	Value       string
	FilePath    string
	ContentType string
}

// ResolvedRequest は変数展開・認証継承・URL/ボディ解決が完了したリクエスト。
type ResolvedRequest struct {
	Method                  string
	URL                     string
	Headers                 []KV
	ExplicitHeaderKeys      map[string]bool
	BodyMode                string // "", "raw", "urlencoded", "formdata", "graphql", "file"
	RawBody                 string
	URLEncoded              []KV
	FormParts               []ResolvedFormPart
	FileSrc                 string
	ContentType             string // 自動付与が必要な場合に設定（既定ヘッダ未設定時）
	ProtocolProfileBehavior *tomlconv.ProtocolProfileBehavior
	Resolver                *vars.Resolver
	Warnings                []string
}

// Timings は通信各フェーズの所要時間（ミリ秒）。
type Timings struct {
	DNSMS   int64 `json:"dns_ms"`
	TCPMS   int64 `json:"tcp_ms"`
	TLSMS   int64 `json:"tls_ms"`
	TTFBMS  int64 `json:"ttfb_ms"`
	TotalMS int64 `json:"total_ms"`
}

// RequestSummary はレスポンス JSON に含める送信リクエスト詳細（secret マスク済み）。
type RequestSummary struct {
	Method  string `json:"method"`
	URL     string `json:"url"`
	Headers []KV   `json:"headers"`
	Body    string `json:"body"`
}

// RunResult は `postoffice run` が stdout に返す JSON 構造。
type RunResult struct {
	StatusCode  int            `json:"status_code"`
	StatusText  string         `json:"status_text"`
	Proto       string         `json:"proto"`
	DurationMS  int64          `json:"duration_ms"`
	Timings     Timings        `json:"timings"`
	SizeBytes   int            `json:"size_bytes"`
	ContentType string         `json:"content_type"`
	Headers     []KV           `json:"headers"`
	Body        string         `json:"body"`
	IsBinary    bool           `json:"is_binary"`
	Request     RequestSummary `json:"request"`
	Verbose     string         `json:"verbose"`
	Warnings    []string       `json:"warnings"`
}

// ResolveRequest は TOML テキストと指定インデックスから実行可能なリクエストを組み立てる。
func ResolveRequest(tomlText string, opts Options) (*ResolvedRequest, error) {
	doc, err := tomlconv.ParseTOML(tomlText)
	if err != nil {
		return nil, err
	}
	if opts.Index < 0 || opts.Index >= len(doc.Requests) {
		return nil, fmt.Errorf("request index %d が範囲外です (リクエスト数: %d)", opts.Index, len(doc.Requests))
	}

	var env *postman.Environment
	if opts.EnvPath != "" {
		env, err = postman.LoadEnvironment(opts.EnvPath)
		if err != nil {
			return nil, err
		}
	}
	var globals *postman.Environment
	if opts.GlobalsPath != "" {
		globals, err = postman.LoadGlobals(opts.GlobalsPath)
		if err != nil {
			return nil, err
		}
	}

	req := doc.Requests[opts.Index]

	// フォルダ階層（外->内）の変数と認証を収集
	colVars := kvEntriesToMap(doc.Collection.Variables)
	folderByPath := make(map[string]tomlconv.Folder, len(doc.Folders))
	for _, f := range doc.Folders {
		folderByPath[f.Path] = f
	}
	var folderVars []map[string]string
	var folderAuths []*auth.Config
	var folderPPBs []*tomlconv.ProtocolProfileBehavior
	parts := tomlconv.SplitFolderPath(req.Folder)
	for i := 1; i <= len(parts); i++ {
		prefixPath := tomlconv.JoinFolderPath(parts[:i])
		if f, ok := folderByPath[prefixPath]; ok {
			if len(f.Variables) > 0 {
				folderVars = append(folderVars, kvEntriesToMap(f.Variables))
			}
			folderAuths = append(folderAuths, toAuthConfig(f.Auth))
			folderPPBs = append(folderPPBs, f.ProtocolProfileBehavior)
		}
	}

	effPPB := mergeProtocolProfileBehavior(doc.Collection.ProtocolProfileBehavior, folderPPBs, req.ProtocolProfileBehavior)

	resolver := vars.NewResolver(globals, colVars, folderVars, env)

	// 認証の継承解決
	effAuth := auth.ResolveEffective(toAuthConfig(req.Auth), folderAuths, toAuthConfig(doc.Collection.Auth))
	appliedAuth, err := auth.Apply(effAuth, resolver)
	if err != nil {
		return nil, err
	}

	// URL の展開（{{var}} + :path_variable）
	pathVarMap := kvEntriesToMap(req.PathVariables)
	resolvedURL := resolver.ExpandURLPathVars(req.URL, pathVarMap)

	// クエリパラメータ追記
	var extraQuery []string
	for _, q := range req.Query {
		if q.Disabled {
			continue
		}
		ek, _ := resolver.Expand(q.Key)
		ev, _ := resolver.Expand(q.Value)
		extraQuery = append(extraQuery, url.QueryEscape(ek)+"="+url.QueryEscape(ev))
	}
	if appliedAuth != nil && appliedAuth.QueryKey != "" {
		extraQuery = append(extraQuery, url.QueryEscape(appliedAuth.QueryKey)+"="+url.QueryEscape(appliedAuth.QueryValue))
	}
	if len(extraQuery) > 0 {
		sep := "?"
		if strings.Contains(resolvedURL, "?") {
			sep = "&"
		}
		resolvedURL += sep + strings.Join(extraQuery, "&")
	}

	// ヘッダ構築（明示ヘッダ優先）
	var headers []KV
	explicitHeaderKeys := make(map[string]bool)
	hasHeader := func(name string) bool {
		for _, h := range headers {
			if strings.EqualFold(h.Key, name) {
				return true
			}
		}
		return false
	}
	for _, h := range req.Headers {
		if h.Disabled {
			continue
		}
		hk, _ := resolver.Expand(h.Key)
		hv, _ := resolver.Expand(h.Value)
		headers = append(headers, KV{Key: hk, Value: hv})
		explicitHeaderKeys[textproto.CanonicalMIMEHeaderKey(hk)] = true
	}
	if appliedAuth != nil && appliedAuth.HeaderKey != "" && !hasHeader(appliedAuth.HeaderKey) {
		headers = append(headers, KV{Key: appliedAuth.HeaderKey, Value: appliedAuth.HeaderValue})
		explicitHeaderKeys[textproto.CanonicalMIMEHeaderKey(appliedAuth.HeaderKey)] = true
	}

	baseDir := opts.BaseDir
	if baseDir == "" {
		baseDir, _ = os.Getwd()
	}

	out := &ResolvedRequest{
		Method:                  req.Method,
		URL:                     resolvedURL,
		Headers:                 headers,
		ExplicitHeaderKeys:      explicitHeaderKeys,
		ProtocolProfileBehavior: effPPB,
		Resolver:                resolver,
	}

	var extraWarnings []string
	if req.HasBody && req.Body != nil {
		isPruneMethod := strings.EqualFold(req.Method, "GET") || strings.EqualFold(req.Method, "HEAD")
		disableBodyPruning := effPPB != nil && effPPB.DisableBodyPruning != nil && *effPPB.DisableBodyPruning
		if isPruneMethod && !disableBodyPruning {
			extraWarnings = append(extraWarnings, fmt.Sprintf("%s リクエストのボディを除外しました (送信するには disable_body_pruning = true を設定してください)", strings.ToUpper(req.Method)))
		} else {
			out.BodyMode = req.Body.Mode
			switch req.Body.Mode {
			case "raw":
				expandedBody, _ := resolver.Expand(req.Body.Raw)
				out.RawBody = expandedBody
				if !hasHeader("Content-Type") && !(isSystemHeaderDisabled(effPPB, "Content-Type") && !explicitHeaderKeys["Content-Type"]) {
					if ct := contentTypeFromLanguage(req.Body.Language); ct != "" {
						out.ContentType = ct
						out.Headers = append(out.Headers, KV{Key: "Content-Type", Value: ct})
					}
				}
			case "urlencoded":
				for _, u := range req.Body.URLEncoded {
					if u.Disabled {
						continue
					}
					uk, _ := resolver.Expand(u.Key)
					uv, _ := resolver.Expand(u.Value)
					out.URLEncoded = append(out.URLEncoded, KV{Key: uk, Value: uv})
				}
				out.ContentType = "application/x-www-form-urlencoded"
			case "formdata":
				for _, fd := range req.Body.FormData {
					if fd.Disabled {
						continue
					}
					fk, _ := resolver.Expand(fd.Key)
					ct, _ := resolver.Expand(fd.ContentType)
					if fd.File != "" {
						fPath, _ := resolver.Expand(fd.File)
						out.FormParts = append(out.FormParts, ResolvedFormPart{
							Key:         fk,
							FilePath:    resolveRelPath(baseDir, fPath),
							ContentType: ct,
						})
					} else {
						fv, _ := resolver.Expand(fd.Value)
						out.FormParts = append(out.FormParts, ResolvedFormPart{
							Key:         fk,
							Value:       fv,
							ContentType: ct,
						})
					}
				}
			case "graphql":
				qStr, _ := resolver.Expand(req.Body.Query)
				vStr, _ := resolver.Expand(req.Body.Variables)
				gqlPayload := map[string]any{
					"query": qStr,
				}
				trimmedVars := strings.TrimSpace(vStr)
				if trimmedVars != "" {
					var rawVars json.RawMessage
					if json.Unmarshal([]byte(trimmedVars), &rawVars) == nil {
						gqlPayload["variables"] = rawVars
					} else {
						gqlPayload["variables"] = vStr
					}
				}
				b, _ := json.Marshal(gqlPayload)
				out.RawBody = string(b)
				if !hasHeader("Content-Type") && !(isSystemHeaderDisabled(effPPB, "Content-Type") && !explicitHeaderKeys["Content-Type"]) {
					out.ContentType = "application/json"
					out.Headers = append(out.Headers, KV{Key: "Content-Type", Value: "application/json"})
				}
			case "file":
				fPath, _ := resolver.Expand(req.Body.Src)
				out.FileSrc = resolveRelPath(baseDir, fPath)
			}
		}
	}

	out.Warnings = append(resolver.Warnings(), extraWarnings...)
	return out, nil
}

// Execute は HTTP リクエストを実行し、レスポンスおよび curl -v 相当トレースを返す。
func Execute(tomlText string, opts Options) (*RunResult, error) {
	resolved, err := ResolveRequest(tomlText, opts)
	if err != nil {
		return nil, err
	}

	bodyBytes, runtimeContentType, bodyPreview, isBinaryBody, err := buildRequestPayload(resolved)
	if err != nil {
		return nil, err
	}

	// formdata / urlencoded 等でランタイム Content-Type が確定した場合に反映
	execHeaders := append([]KV(nil), resolved.Headers...)
	hasCT := false
	for _, h := range execHeaders {
		if strings.EqualFold(h.Key, "Content-Type") {
			hasCT = true
			break
		}
	}
	if !hasCT && runtimeContentType != "" && !(isSystemHeaderDisabled(resolved.ProtocolProfileBehavior, "Content-Type") && !resolved.ExplicitHeaderKeys["Content-Type"]) {
		execHeaders = append(execHeaders, KV{Key: "Content-Type", Value: runtimeContentType})
	}

	timeout := time.Duration(opts.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	makeBody := func() io.ReadCloser {
		if len(bodyBytes) == 0 {
			return nil
		}
		return io.NopCloser(bytes.NewReader(bodyBytes))
	}

	req, err := http.NewRequestWithContext(ctx, resolved.Method, resolved.URL, makeBody())
	if err != nil {
		return nil, fmt.Errorf("HTTP リクエストの生成に失敗しました: %w", err)
	}
	if len(bodyBytes) > 0 {
		req.ContentLength = int64(len(bodyBytes))
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(bodyBytes)), nil
		}
	}
	for _, h := range execHeaders {
		if strings.EqualFold(h.Key, "Host") {
			req.Host = h.Value
		} else {
			req.Header.Add(h.Key, h.Value)
		}
	}
	effPPB := resolved.ProtocolProfileBehavior
	applyDisabledSystemHeaders(req, effPPB, resolved.ExplicitHeaderKeys)

	followRedirects := true
	if effPPB != nil && effPPB.FollowRedirects != nil {
		followRedirects = *effPPB.FollowRedirects
	}
	maxRedirects := 10
	if effPPB != nil && effPPB.MaxRedirects != nil && *effPPB.MaxRedirects > 0 {
		maxRedirects = *effPPB.MaxRedirects
	}
	followOriginalMethod := effPPB != nil && effPPB.FollowOriginalHttpMethod != nil && *effPPB.FollowOriginalHttpMethod
	followAuthHeader := effPPB != nil && effPPB.FollowAuthorizationHeader != nil && *effPPB.FollowAuthorizationHeader
	insecureSkipVerify := opts.Insecure || (effPPB != nil && effPPB.StrictSSL != nil && !*effPPB.StrictSSL)
	disableCompression := isSystemHeaderDisabled(effPPB, "Accept-Encoding") && !resolved.ExplicitHeaderKeys["Accept-Encoding"]

	// トレースログとタイミング計測
	tl := newTraceLogger(resolved.Resolver, bodyPreview, isBinaryBody, len(bodyBytes))
	baseTransport := &http.Transport{
		Proxy:              http.ProxyFromEnvironment,
		DisableCompression: disableCompression,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: insecureSkipVerify,
		},
	}
	rt := &verboseRoundTripper{
		base:   baseTransport,
		logger: tl,
	}

	client := &http.Client{
		Transport: rt,
		Timeout:   timeout,
		CheckRedirect: func(nextReq *http.Request, via []*http.Request) error {
			if !followRedirects || followOriginalMethod {
				return http.ErrUseLastResponse
			}
			if len(via) > maxRedirects {
				return fmt.Errorf("リダイレクト回数が上限 (%d回) を超えました", maxRedirects)
			}
			if followAuthHeader && len(via) > 0 {
				if authVals := via[0].Header["Authorization"]; len(authVals) > 0 && len(nextReq.Header["Authorization"]) == 0 {
					nextReq.Header["Authorization"] = append([]string(nil), authVals...)
				}
			}
			applyDisabledSystemHeaders(nextReq, effPPB, resolved.ExplicitHeaderKeys)
			tl.logf("* Issue another request to this URL: '%s'", nextReq.URL.String())
			return nil
		},
	}

	trace := &httptrace.ClientTrace{
		DNSStart: func(info httptrace.DNSStartInfo) {
			tl.startDNS()
			tl.logf("* Resolving host %s...", info.Host)
		},
		DNSDone: func(info httptrace.DNSDoneInfo) {
			tl.endDNS()
			if info.Err != nil {
				tl.logf("* Could not resolve host: %v", info.Err)
				return
			}
			addrs := make([]string, 0, len(info.Addrs))
			for _, a := range info.Addrs {
				addrs = append(addrs, a.IP.String())
			}
			if len(addrs) > 0 {
				tl.logf("*   Trying %s...", strings.Join(addrs, ", "))
			}
		},
		ConnectStart: func(_, addr string) {
			tl.startTCP()
			tl.logf("* Connecting to %s...", addr)
		},
		ConnectDone: func(_, addr string, err error) {
			tl.endTCP()
			if err != nil {
				tl.logf("* Connection failed (%s): %v", addr, err)
				return
			}
			tl.logf("* Connected to %s", addr)
		},
		TLSHandshakeStart: func() {
			tl.startTLS()
		},
		TLSHandshakeDone: func(state tls.ConnectionState, err error) {
			tl.endTLS()
			if err != nil {
				tl.logf("* TLS handshake error: %v", err)
				return
			}
			tl.logf("* SSL connection using %s / %s", tlsVersionName(state.Version), tls.CipherSuiteName(state.CipherSuite))
			if state.NegotiatedProtocol != "" {
				tl.logf("* ALPN: server accepted %s", state.NegotiatedProtocol)
			}
			if len(state.PeerCertificates) > 0 {
				cert := state.PeerCertificates[0]
				tl.logf("* Server certificate:")
				tl.logf("*  subject: %s", cert.Subject.String())
				tl.logf("*  expire date: %s", cert.NotAfter.UTC().Format(time.RFC3339))
				tl.logf("*  issuer: %s", cert.Issuer.String())
			}
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			tl.flushPendingRequest()
			tl.markWroteRequest()
			if info.Err != nil {
				tl.logf("* Send failure: %v", info.Err)
			}
		},
		GotFirstResponseByte: func() {
			tl.markFirstByte()
		},
	}

	req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))

	startTotal := time.Now()
	var resp *http.Response
	if followRedirects && followOriginalMethod {
		resp, err = executeWithOriginalMethodRedirects(ctx, client, req, makeBody, bodyBytes, maxRedirects, followAuthHeader, effPPB, resolved.ExplicitHeaderKeys, tl, trace)
	} else {
		resp, err = client.Do(req)
	}
	if err != nil {
		return nil, fmt.Errorf("HTTP リクエストの実行に失敗しました: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("レスポンスボディの読み取りに失敗しました: %w", err)
	}
	totalDur := time.Since(startTotal)

	timings := tl.timings(totalDur)
	tl.logf("* Timings: dns=%dms tcp=%dms tls=%dms ttfb=%dms total=%dms",
		timings.DNSMS, timings.TCPMS, timings.TLSMS, timings.TTFBMS, timings.TotalMS)

	respCT := resp.Header.Get("Content-Type")
	isBin := isBinaryContent(respCT, respBytes)
	displayBody := ""
	if !isBin {
		displayBody = formatResponseBody(respCT, respBytes)
	}

	// レスポンスヘッダ（順序安定）
	respHeaders := flattenHeaders(resp.Header)

	// RequestSummary（secret マスク済み）
	maskedHeaders := make([]KV, 0, len(execHeaders))
	for _, h := range execHeaders {
		maskedHeaders = append(maskedHeaders, KV{
			Key:   h.Key,
			Value: resolved.Resolver.Mask(h.Value),
		})
	}
	summaryBody := bodyPreview
	if isBinaryBody {
		summaryBody = fmt.Sprintf("<binary/multipart data: %d bytes>", len(bodyBytes))
	} else {
		summaryBody = resolved.Resolver.Mask(summaryBody)
	}

	return &RunResult{
		StatusCode:  resp.StatusCode,
		StatusText:  resp.Status,
		Proto:       resp.Proto,
		DurationMS:  timings.TotalMS,
		Timings:     timings,
		SizeBytes:   len(respBytes),
		ContentType: respCT,
		Headers:     respHeaders,
		Body:        displayBody,
		IsBinary:    isBin,
		Request: RequestSummary{
			Method:  resolved.Method,
			URL:     resolved.Resolver.Mask(resolved.URL),
			Headers: maskedHeaders,
			Body:    summaryBody,
		},
		Verbose:  tl.String(),
		Warnings: resolved.Warnings,
	}, nil
}

func buildRequestPayload(r *ResolvedRequest) (payload []byte, contentType string, preview string, isBinary bool, err error) {
	switch r.BodyMode {
	case "":
		return nil, "", "", false, nil
	case "raw", "graphql":
		b := []byte(r.RawBody)
		return b, r.ContentType, r.RawBody, false, nil
	case "urlencoded":
		vals := url.Values{}
		for _, kv := range r.URLEncoded {
			vals.Add(kv.Key, kv.Value)
		}
		encoded := vals.Encode()
		return []byte(encoded), "application/x-www-form-urlencoded", encoded, false, nil
	case "file":
		if r.FileSrc == "" {
			return nil, "", "", true, fmt.Errorf("body.mode = \"file\" の src が指定されていません")
		}
		b, readErr := os.ReadFile(r.FileSrc)
		if readErr != nil {
			return nil, "", "", true, fmt.Errorf("送信ファイルの読み込みに失敗しました (%s): %w", r.FileSrc, readErr)
		}
		return b, "", fmt.Sprintf("<file %s: %d bytes>", r.FileSrc, len(b)), true, nil
	case "formdata":
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		hasFile := false
		for _, p := range r.FormParts {
			if p.FilePath != "" {
				hasFile = true
				fData, readErr := os.ReadFile(p.FilePath)
				if readErr != nil {
					return nil, "", "", true, fmt.Errorf("formdata ファイルの読み込みに失敗しました (%s): %w", p.FilePath, readErr)
				}
				partHeader := make(textproto.MIMEHeader)
				partHeader.Set("Content-Disposition",
					fmt.Sprintf(`form-data; name="%s"; filename="%s"`, escapeQuotes(p.Key), escapeQuotes(filepath.Base(p.FilePath))))
				ct := p.ContentType
				if ct == "" {
					ct = "application/octet-stream"
				}
				partHeader.Set("Content-Type", ct)
				pw, partErr := w.CreatePart(partHeader)
				if partErr != nil {
					return nil, "", "", true, partErr
				}
				if _, wErr := pw.Write(fData); wErr != nil {
					return nil, "", "", true, wErr
				}
			} else if p.ContentType != "" {
				partHeader := make(textproto.MIMEHeader)
				partHeader.Set("Content-Disposition",
					fmt.Sprintf(`form-data; name="%s"`, escapeQuotes(p.Key)))
				partHeader.Set("Content-Type", p.ContentType)
				pw, partErr := w.CreatePart(partHeader)
				if partErr != nil {
					return nil, "", "", hasFile, partErr
				}
				if _, wErr := pw.Write([]byte(p.Value)); wErr != nil {
					return nil, "", "", hasFile, wErr
				}
			} else {
				if fErr := w.WriteField(p.Key, p.Value); fErr != nil {
					return nil, "", "", hasFile, fErr
				}
			}
		}
		if cErr := w.Close(); cErr != nil {
			return nil, "", "", hasFile, cErr
		}
		b := buf.Bytes()
		return b, w.FormDataContentType(), string(b), hasFile, nil
	default:
		return nil, "", "", false, fmt.Errorf("未対応のボディモードです: %s", r.BodyMode)
	}
}

func escapeQuotes(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

type verboseRoundTripper struct {
	base   http.RoundTripper
	logger *traceLogger
}

func (v *verboseRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	v.logger.setPendingRequest(req)
	resp, err := v.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	v.logger.flushPendingRequest()
	v.logger.logResponse(resp)
	return resp, nil
}

type traceLogger struct {
	mu           sync.Mutex
	lines        []string
	pendingReq   *http.Request
	resolver     *vars.Resolver
	bodyPreview  string
	isBinaryBody bool
	bodyLen      int
	hopCount     int

	dnsStart  time.Time
	dnsDur    time.Duration
	tcpStart  time.Time
	tcpDur    time.Duration
	tlsStart  time.Time
	tlsDur    time.Duration
	wroteAt   time.Time
	firstByte time.Duration
}

func newTraceLogger(resolver *vars.Resolver, bodyPreview string, isBinary bool, bodyLen int) *traceLogger {
	return &traceLogger{
		resolver:     resolver,
		bodyPreview:  bodyPreview,
		isBinaryBody: isBinary,
		bodyLen:      bodyLen,
	}
}

func (t *traceLogger) logf(format string, args ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	msg := fmt.Sprintf(format, args...)
	if t.resolver != nil {
		msg = t.resolver.Mask(msg)
	}
	t.lines = append(t.lines, msg)
}

func (t *traceLogger) setPendingRequest(req *http.Request) {
	t.mu.Lock()
	t.pendingReq = req
	t.mu.Unlock()
}

func (t *traceLogger) flushPendingRequest() {
	t.mu.Lock()
	req := t.pendingReq
	t.pendingReq = nil
	t.mu.Unlock()
	if req != nil {
		t.logRequest(req)
	}
}

func (t *traceLogger) logRequest(req *http.Request) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.hopCount++

	reqTarget := req.URL.RequestURI()
	if reqTarget == "" {
		reqTarget = "/"
	}
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}

	line := fmt.Sprintf("> %s %s HTTP/1.1", req.Method, reqTarget)
	if t.resolver != nil {
		line = t.resolver.Mask(line)
	}
	t.lines = append(t.lines, line)
	t.lines = append(t.lines, fmt.Sprintf("> Host: %s", host))

	keys := make([]string, 0, len(req.Header))
	for k := range req.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range req.Header[k] {
			hl := fmt.Sprintf("> %s: %s", k, v)
			if t.resolver != nil {
				hl = t.resolver.Mask(hl)
			}
			t.lines = append(t.lines, hl)
		}
	}
	t.lines = append(t.lines, ">")

	// 初回ホップのみ元リクエストボディをプレビュー記録
	if t.hopCount == 1 && t.bodyLen > 0 {
		if t.isBinaryBody {
			t.lines = append(t.lines, fmt.Sprintf("> <binary/multipart data: %d bytes>", t.bodyLen))
		} else {
			preview := t.bodyPreview
			truncated := false
			if len(preview) > maxVerboseBodyBytes {
				preview = preview[:maxVerboseBodyBytes]
				truncated = true
			}
			if t.resolver != nil {
				preview = t.resolver.Mask(preview)
			}
			for _, bl := range strings.Split(preview, "\n") {
				t.lines = append(t.lines, "> "+bl)
			}
			if truncated {
				t.lines = append(t.lines, fmt.Sprintf("> ... (truncated, total %d bytes)", t.bodyLen))
			}
		}
	}
}

func (t *traceLogger) logResponse(resp *http.Response) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, fmt.Sprintf("< %s %s", resp.Proto, resp.Status))
	keys := make([]string, 0, len(resp.Header))
	for k := range resp.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range resp.Header[k] {
			t.lines = append(t.lines, fmt.Sprintf("< %s: %s", k, v))
		}
	}
	t.lines = append(t.lines, "<")
}

func (t *traceLogger) startDNS() {
	t.mu.Lock()
	t.dnsStart = time.Now()
	t.mu.Unlock()
}

func (t *traceLogger) endDNS() {
	t.mu.Lock()
	if !t.dnsStart.IsZero() {
		t.dnsDur += time.Since(t.dnsStart)
		t.dnsStart = time.Time{}
	}
	t.mu.Unlock()
}

func (t *traceLogger) startTCP() {
	t.mu.Lock()
	t.tcpStart = time.Now()
	t.mu.Unlock()
}

func (t *traceLogger) endTCP() {
	t.mu.Lock()
	if !t.tcpStart.IsZero() {
		t.tcpDur += time.Since(t.tcpStart)
		t.tcpStart = time.Time{}
	}
	t.mu.Unlock()
}

func (t *traceLogger) startTLS() {
	t.mu.Lock()
	t.tlsStart = time.Now()
	t.mu.Unlock()
}

func (t *traceLogger) endTLS() {
	t.mu.Lock()
	if !t.tlsStart.IsZero() {
		t.tlsDur += time.Since(t.tlsStart)
		t.tlsStart = time.Time{}
	}
	t.mu.Unlock()
}

func (t *traceLogger) markWroteRequest() {
	t.mu.Lock()
	t.wroteAt = time.Now()
	t.mu.Unlock()
}

func (t *traceLogger) markFirstByte() {
	t.mu.Lock()
	if !t.wroteAt.IsZero() {
		t.firstByte = time.Since(t.wroteAt)
	}
	t.mu.Unlock()
}

func (t *traceLogger) timings(total time.Duration) Timings {
	t.mu.Lock()
	defer t.mu.Unlock()
	return Timings{
		DNSMS:   t.dnsDur.Milliseconds(),
		TCPMS:   t.tcpDur.Milliseconds(),
		TLSMS:   t.tlsDur.Milliseconds(),
		TTFBMS:  t.firstByte.Milliseconds(),
		TotalMS: total.Milliseconds(),
	}
}

func (t *traceLogger) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, "\n")
}

func tlsVersionName(v uint16) string {
	switch v {
	case tls.VersionTLS13:
		return "TLSv1.3"
	case tls.VersionTLS12:
		return "TLSv1.2"
	case tls.VersionTLS11:
		return "TLSv1.1"
	case tls.VersionTLS10:
		return "TLSv1.0"
	default:
		return fmt.Sprintf("TLS(0x%04x)", v)
	}
}

func flattenHeaders(h http.Header) []KV {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]KV, 0, len(keys))
	for _, k := range keys {
		for _, v := range h[k] {
			out = append(out, KV{Key: k, Value: v})
		}
	}
	return out
}

func isBinaryContent(ct string, data []byte) bool {
	if len(data) == 0 {
		return false
	}
	lowerCT := strings.ToLower(ct)
	if strings.HasPrefix(lowerCT, "image/") ||
		strings.HasPrefix(lowerCT, "audio/") ||
		strings.HasPrefix(lowerCT, "video/") ||
		strings.Contains(lowerCT, "application/octet-stream") ||
		strings.Contains(lowerCT, "application/pdf") ||
		strings.Contains(lowerCT, "application/zip") {
		return true
	}
	sample := data
	if len(sample) > 512 {
		sample = sample[:512]
	}
	if !utf8.Valid(sample) {
		return true
	}
	for _, b := range sample {
		if b == 0 {
			return true
		}
	}
	return false
}

func formatResponseBody(ct string, data []byte) string {
	if len(data) == 0 {
		return ""
	}
	lowerCT := strings.ToLower(ct)
	trimmed := bytes.TrimSpace(data)
	looksJSON := strings.Contains(lowerCT, "json") ||
		(len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '['))
	if looksJSON {
		var buf bytes.Buffer
		if json.Indent(&buf, trimmed, "", "  ") == nil {
			return buf.String()
		}
	}
	return string(data)
}

func kvEntriesToMap(entries []tomlconv.KVEntry) map[string]string {
	m := make(map[string]string, len(entries))
	for _, e := range entries {
		if e.Disabled {
			continue
		}
		m[e.Key] = e.Value
	}
	return m
}

func toAuthConfig(a *tomlconv.Auth) *auth.Config {
	if a == nil {
		return nil
	}
	return &auth.Config{
		Type:   a.Type,
		Params: a.Params,
	}
}

func contentTypeFromLanguage(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "json":
		return "application/json"
	case "xml":
		return "application/xml"
	case "html":
		return "text/html"
	case "javascript", "js":
		return "application/javascript"
	case "text":
		return "text/plain"
	default:
		return ""
	}
}

func resolveRelPath(baseDir, p string) string {
	if p == "" || filepath.IsAbs(p) || baseDir == "" {
		return p
	}
	return filepath.Join(baseDir, p)
}

func mergeProtocolProfileBehavior(col *tomlconv.ProtocolProfileBehavior, folders []*tomlconv.ProtocolProfileBehavior, req *tomlconv.ProtocolProfileBehavior) *tomlconv.ProtocolProfileBehavior {
	layers := make([]*tomlconv.ProtocolProfileBehavior, 0, len(folders)+2)
	layers = append(layers, col)
	layers = append(layers, folders...)
	layers = append(layers, req)

	out := &tomlconv.ProtocolProfileBehavior{}
	hasAny := false
	for _, layer := range layers {
		if layer == nil {
			continue
		}
		if layer.FollowRedirects != nil {
			v := *layer.FollowRedirects
			out.FollowRedirects = &v
			hasAny = true
		}
		if layer.MaxRedirects != nil {
			v := *layer.MaxRedirects
			out.MaxRedirects = &v
			hasAny = true
		}
		if layer.FollowOriginalHttpMethod != nil {
			v := *layer.FollowOriginalHttpMethod
			out.FollowOriginalHttpMethod = &v
			hasAny = true
		}
		if layer.FollowAuthorizationHeader != nil {
			v := *layer.FollowAuthorizationHeader
			out.FollowAuthorizationHeader = &v
			hasAny = true
		}
		if layer.DisableBodyPruning != nil {
			v := *layer.DisableBodyPruning
			out.DisableBodyPruning = &v
			hasAny = true
		}
		if layer.StrictSSL != nil {
			v := *layer.StrictSSL
			out.StrictSSL = &v
			hasAny = true
		}
		if len(layer.DisabledSystemHeaders) > 0 {
			if out.DisabledSystemHeaders == nil {
				out.DisabledSystemHeaders = make(map[string]bool)
			}
			for k, v := range layer.DisabledSystemHeaders {
				out.DisabledSystemHeaders[textproto.CanonicalMIMEHeaderKey(k)] = v
			}
			hasAny = true
		}
	}
	if !hasAny {
		return nil
	}
	return out
}

func isSystemHeaderDisabled(ppb *tomlconv.ProtocolProfileBehavior, headerName string) bool {
	if ppb == nil || len(ppb.DisabledSystemHeaders) == 0 {
		return false
	}
	return ppb.DisabledSystemHeaders[textproto.CanonicalMIMEHeaderKey(headerName)]
}

func applyDisabledSystemHeaders(req *http.Request, ppb *tomlconv.ProtocolProfileBehavior, explicit map[string]bool) {
	if ppb == nil || len(ppb.DisabledSystemHeaders) == 0 {
		return
	}
	for k, disabled := range ppb.DisabledSystemHeaders {
		if !disabled {
			continue
		}
		canon := textproto.CanonicalMIMEHeaderKey(k)
		if explicit[canon] {
			continue
		}
		req.Header[canon] = nil
	}
}

func executeWithOriginalMethodRedirects(
	ctx context.Context,
	client *http.Client,
	initialReq *http.Request,
	makeBody func() io.ReadCloser,
	bodyBytes []byte,
	maxRedirects int,
	followAuthHeader bool,
	ppb *tomlconv.ProtocolProfileBehavior,
	explicitHeaders map[string]bool,
	tl *traceLogger,
	trace *httptrace.ClientTrace,
) (*http.Response, error) {
	var via []*http.Request
	curReq := initialReq

	for {
		resp, err := client.Do(curReq)
		if err != nil {
			return nil, err
		}
		if !isRedirectStatus(resp.StatusCode) {
			return resp, nil
		}
		loc := resp.Header.Get("Location")
		if loc == "" {
			return resp, nil
		}

		via = append(via, curReq)
		if len(via) > maxRedirects {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("リダイレクト回数が上限 (%d回) を超えました", maxRedirects)
		}

		locURL, parseErr := curReq.URL.Parse(loc)
		if parseErr != nil {
			return resp, nil
		}

		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()

		nextReq, reqErr := http.NewRequestWithContext(ctx, initialReq.Method, locURL.String(), makeBody())
		if reqErr != nil {
			return nil, fmt.Errorf("リダイレクト先リクエストの生成に失敗しました: %w", reqErr)
		}
		if len(bodyBytes) > 0 {
			nextReq.ContentLength = int64(len(bodyBytes))
			nextReq.GetBody = func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(bodyBytes)), nil
			}
		}

		for k, vals := range initialReq.Header {
			if strings.EqualFold(k, "Content-Length") {
				continue
			}
			if strings.EqualFold(k, "Authorization") && !followAuthHeader && !shouldCopyAuthOnRedirect(locURL, initialReq.URL) {
				continue
			}
			if vals == nil {
				nextReq.Header[k] = nil
			} else {
				cp := make([]string, len(vals))
				copy(cp, vals)
				nextReq.Header[k] = cp
			}
		}
		if initialReq.Host != "" && locURL.Host == initialReq.URL.Host {
			nextReq.Host = initialReq.Host
		}
		applyDisabledSystemHeaders(nextReq, ppb, explicitHeaders)
		tl.logf("* Issue another request to this URL: '%s'", nextReq.URL.String())

		curReq = nextReq.WithContext(httptrace.WithClientTrace(ctx, trace))
	}
}

func isRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently,
		http.StatusFound,
		http.StatusSeeOther,
		http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func shouldCopyAuthOnRedirect(nextURL, origURL *url.URL) bool {
	if nextURL == nil || origURL == nil {
		return false
	}
	if origURL.Scheme == "https" && nextURL.Scheme != "https" {
		return false
	}
	return isDomainOrSubdomain(nextURL.Hostname(), origURL.Hostname())
}

func isDomainOrSubdomain(sub, parent string) bool {
	if strings.EqualFold(sub, parent) {
		return true
	}
	subLower := strings.ToLower(sub)
	parentLower := strings.ToLower(parent)
	return strings.HasSuffix(subLower, "."+parentLower)
}
