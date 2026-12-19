package httpexec

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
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
	"github.com/kokardy/postoffice.nvim/cli/internal/script"
	"github.com/kokardy/postoffice.nvim/cli/internal/tomlconv"
	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

const (
	maxVerboseBodyBytes = 8192
	defaultMaxRedirects = 10
	hardMaxRedirects    = 50
)

// Options は run / curl 共通の実行オプション。
type Options struct {
	Index                       int
	EnvPath                     string
	GlobalsPath                 string
	SourcePath                  string
	StateDir                    string
	BaseDir                     string
	TimeoutMS                   int
	MaxRedirects                int
	Insecure                    bool
	AllowCollectionInsecure     bool
	AllowExternalFiles          bool
	DisableScripts              bool
	DisableNetworkAuth          bool
	AllowCurlSideEffects        bool
	CurlShell                   string
	Context                     context.Context
	SkipBodyMaterialization     bool
	MaxInlineBodyBytes          int
	MaxResponseBodyBytes        int64
	ResponseBodyDir             string
	ResponseBodyCleanup         bool
	ResponseBodyMaxAgeDays      int
	ResponseBodyMaxFiles        int
	ResponseBodyExtraExtensions []string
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
	EffectiveAuth           *auth.Config
	AppliedAuth             *auth.Applied
	SignedBody              []byte
	SignedContentType       string
	Resolver                *vars.Resolver
	Warnings                []string

	payloadBytes       []byte
	runtimeContentType string
	bodyPreview        string
	isBinaryBody       bool
	payloadErr         error
	hasCachedPayload   bool
	baseDir            string
	allowExternalFiles bool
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

// VerboseBodyRange は verbose トレース内のインラインレスポンスボディ行範囲（1-based inclusive）。
type VerboseBodyRange struct {
	StartLine int `json:"start_line"`
	EndLine   int `json:"end_line"`
}

// RunResult は `postoffice run` が stdout に返す JSON 構造。
type RunResult struct {
	StatusCode       int                 `json:"status_code"`
	StatusText       string              `json:"status_text"`
	Proto            string              `json:"proto"`
	DurationMS       int64               `json:"duration_ms"`
	Timings          Timings             `json:"timings"`
	SizeBytes        int                 `json:"size_bytes"`
	ContentType      string              `json:"content_type"`
	Headers          []KV                `json:"headers"`
	Body             string              `json:"body"`
	BodyFile         string              `json:"body_file,omitempty"`
	IsBinary         bool                `json:"is_binary"`
	Request          RequestSummary      `json:"request"`
	Verbose          string              `json:"verbose"`
	VerboseBodyRange *VerboseBodyRange   `json:"verbose_body_range,omitempty"`
	Warnings         []string            `json:"warnings"`
	Tests            []script.TestResult `json:"tests,omitempty"`
	ConsoleLogs      []script.ConsoleLog `json:"console_logs,omitempty"`
	ScriptErrors     []string            `json:"script_errors,omitempty"`
}

type executionContext struct {
	doc           *tomlconv.Document
	req           tomlconv.Request
	folderAuths   []*auth.Config
	folderPPBs    []*tomlconv.ProtocolProfileBehavior
	folderScripts []*tomlconv.Scripts
	resolver      *vars.Resolver
	baseDir       string
	stateKey      string
}

func loadExecutionContext(tomlText string, opts Options) (*executionContext, error) {
	doc, err := tomlconv.ParseTOML(tomlText)
	if err != nil {
		return nil, err
	}
	if opts.Index < 0 || opts.Index >= len(doc.Requests) {
		return nil, fmt.Errorf("request index %d is out of range (total requests: %d)", opts.Index, len(doc.Requests))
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

	baseDir := opts.BaseDir
	if baseDir == "" {
		baseDir, _ = os.Getwd()
	}

	stateKey := postman.CollectionStateKey(opts.SourcePath, baseDir, doc.Collection.Name)
	colState, err := postman.LoadCollectionState(opts.StateDir, stateKey)
	if err != nil {
		return nil, err
	}

	req := doc.Requests[opts.Index]

	// フォルダ階層（外->内）の変数・認証・スクリプトを収集
	colVars := kvEntriesToMap(doc.Collection.Variables)
	folderByPath := make(map[string]tomlconv.Folder, len(doc.Folders))
	for _, f := range doc.Folders {
		folderByPath[f.Path] = f
	}
	var folderVars []map[string]string
	var folderAuths []*auth.Config
	var folderPPBs []*tomlconv.ProtocolProfileBehavior
	var folderScripts []*tomlconv.Scripts
	parts := tomlconv.SplitFolderPath(req.Folder)
	for i := 1; i <= len(parts); i++ {
		prefixPath := tomlconv.JoinFolderPath(parts[:i])
		if f, ok := folderByPath[prefixPath]; ok {
			if len(f.Variables) > 0 {
				folderVars = append(folderVars, kvEntriesToMap(f.Variables))
			}
			folderAuths = append(folderAuths, toAuthConfig(f.Auth))
			folderPPBs = append(folderPPBs, f.ProtocolProfileBehavior)
			folderScripts = append(folderScripts, f.Scripts)
		}
	}

	resolver := vars.NewResolver(globals, colVars, folderVars, env)
	resolver.ApplyCollectionState(colState)

	return &executionContext{
		doc:           doc,
		req:           req,
		folderAuths:   folderAuths,
		folderPPBs:    folderPPBs,
		folderScripts: folderScripts,
		resolver:      resolver,
		baseDir:       baseDir,
		stateKey:      stateKey,
	}, nil
}

type preparedRequest struct {
	execCtx       *executionContext
	reqCopy       tomlconv.Request
	resolved      *ResolvedRequest
	allTests      []script.TestResult
	allLogs       []script.ConsoleLog
	allScriptErrs []string
	extraWarnings []string
}

func prepareRequest(tomlText string, opts Options) (*preparedRequest, error) {
	execCtx, err := loadExecutionContext(tomlText, opts)
	if err != nil {
		return nil, err
	}

	reqCopy := execCtx.req
	prep := &preparedRequest{
		execCtx: execCtx,
		reqCopy: reqCopy,
	}

	preScripts := collectPhaseScripts(execCtx.doc.Collection.Scripts, execCtx.folderScripts, reqCopy.Scripts, true)
	if len(preScripts) > 0 {
		if opts.DisableScripts {
			prep.extraWarnings = append(prep.extraWarnings, "Skipped prerequest script because script execution is disabled")
		} else {
			reqState := buildScriptRequestState(reqCopy)
			preRunner := script.NewRunner(script.RunOptions{
				EventName:   "prerequest",
				RequestName: reqCopy.Name,
				RequestID:   reqCopy.ID,
				Resolver:    execCtx.resolver,
				Request:     reqState,
			})
			for _, code := range preScripts {
				preRunner.Run(code)
			}
			applyScriptRequestMutations(&prep.reqCopy, reqState)
			prep.allTests = append(prep.allTests, preRunner.Tests...)
			prep.allLogs = append(prep.allLogs, preRunner.MaskedConsoleLogs()...)
			prep.allScriptErrs = append(prep.allScriptErrs, preRunner.MaskedScriptErrors()...)
			prep.extraWarnings = append(prep.extraWarnings, preRunner.Warnings...)
		}
	}

	resolved, err := resolveFromContext(execCtx.doc, prep.reqCopy, execCtx.folderAuths, execCtx.folderPPBs, execCtx.resolver, execCtx.baseDir, opts)
	if err != nil {
		return prep, maskResolverError(execCtx.resolver, err)
	}
	resolved.Warnings = mergeWarnings(resolved.Warnings, prep.extraWarnings)
	prep.resolved = resolved
	return prep, nil
}

func persistDirtyScopes(opts Options, execCtx *executionContext) error {
	if execCtx == nil || execCtx.resolver == nil {
		return nil
	}
	if err := postman.SaveLocalOverride(opts.EnvPath, execCtx.resolver.DirtyEnv()); err != nil {
		return err
	}
	if err := postman.SaveLocalOverride(opts.GlobalsPath, execCtx.resolver.DirtyGlobals()); err != nil {
		return err
	}
	if err := postman.SaveCollectionState(opts.StateDir, execCtx.stateKey, execCtx.resolver.DirtyCollection()); err != nil {
		return err
	}
	return nil
}

// ResolveRequest は TOML テキストと指定インデックスから prerequest を適用した実行可能なリクエストを組み立てる。
func ResolveRequest(tomlText string, opts Options) (*ResolvedRequest, error) {
	prep, err := prepareRequest(tomlText, opts)
	if err != nil {
		return nil, err
	}
	return prep.resolved, nil
}

// EffectiveInsecureSkipVerify は Options と protocol_profile_behavior.strict_ssl から
// 最終的な TLS 検証スキップ可否および警告メッセージを返す。
func EffectiveInsecureSkipVerify(opts Options, ppb *tomlconv.ProtocolProfileBehavior) (bool, string) {
	if opts.Insecure {
		return true, ""
	}
	if ppb != nil && ppb.StrictSSL != nil && !*ppb.StrictSSL {
		if opts.AllowCollectionInsecure {
			return true, "TLS certificate verification is disabled because protocol_profile_behavior.strict_ssl = false"
		}
		return false, "protocol_profile_behavior.strict_ssl = false is set, but TLS certificate verification remains enabled because allow_collection_insecure is disabled"
	}
	return false, ""
}

func isTLSCertError(err error) bool {
	if err == nil {
		return false
	}
	var unknownAuth x509.UnknownAuthorityError
	var certInvalid x509.CertificateInvalidError
	var hostErr x509.HostnameError
	var sysRoots x509.SystemRootsError
	var verifyErr *tls.CertificateVerificationError
	if errors.As(err, &unknownAuth) ||
		errors.As(err, &certInvalid) ||
		errors.As(err, &hostErr) ||
		errors.As(err, &sysRoots) ||
		errors.As(err, &verifyErr) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "tls: failed to verify certificate") ||
		strings.Contains(msg, "x509: certificate")
}

func resolveFromContext(doc *tomlconv.Document, req tomlconv.Request, folderAuths []*auth.Config, folderPPBs []*tomlconv.ProtocolProfileBehavior, resolver *vars.Resolver, baseDir string, opts Options) (*ResolvedRequest, error) {
	// 認証の継承解決（適用は URL/ヘッダ/ボディ構築後に行う）
	effAuth := auth.ResolveEffective(toAuthConfig(req.Auth), folderAuths, toAuthConfig(doc.Collection.Auth))
	effPPB := mergeProtocolProfileBehavior(doc.Collection.ProtocolProfileBehavior, folderPPBs, req.ProtocolProfileBehavior)
	insecureSkipVerify, strictSSLWarn := EffectiveInsecureSkipVerify(opts, effPPB)

	// URL の展開（{{var}} + :path_variable）
	pathVarMap := kvEntriesToMap(req.PathVariables)
	resolvedURL := resolver.ExpandURLPathVars(req.URL, pathVarMap)

	// クエリパラメータ追記
	var extraQuery []string
	for _, q := range req.Query {
		if q.Disabled {
			continue
		}
		ek, kSec := resolver.Expand(q.Key)
		ev, vSec := resolver.Expand(q.Value)
		qKeyEsc := url.QueryEscape(ek)
		qValEsc := url.QueryEscape(ev)
		if kSec && resolver.Mask(ek) != ek {
			resolver.AddSecret(qKeyEsc)
			if rfc := strings.ReplaceAll(qKeyEsc, "+", "%20"); rfc != qKeyEsc {
				resolver.AddSecret(rfc)
			}
		}
		if vSec && resolver.Mask(ev) != ev {
			resolver.AddSecret(qValEsc)
			if rfc := strings.ReplaceAll(qValEsc, "+", "%20"); rfc != qValEsc {
				resolver.AddSecret(rfc)
			}
		}
		extraQuery = append(extraQuery, qKeyEsc+"="+qValEsc)
	}
	if len(extraQuery) > 0 {
		sep := "?"
		if strings.Contains(resolvedURL, "?") {
			sep = "&"
		}
		resolvedURL += sep + strings.Join(extraQuery, "&")
	}

	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}

	explicitHeaderKeys := make(map[string]bool)
	out := &ResolvedRequest{
		Method:                  method,
		URL:                     resolvedURL,
		ExplicitHeaderKeys:      explicitHeaderKeys,
		ProtocolProfileBehavior: effPPB,
		EffectiveAuth:           effAuth,
		Resolver:                resolver,
		baseDir:                 baseDir,
		allowExternalFiles:      opts.AllowExternalFiles,
	}

	hasHeader := func(name string) bool {
		for _, h := range out.Headers {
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
		out.Headers = append(out.Headers, KV{Key: hk, Value: hv})
		explicitHeaderKeys[textproto.CanonicalMIMEHeaderKey(hk)] = true
	}

	var extraWarnings []string
	if strictSSLWarn != "" {
		extraWarnings = append(extraWarnings, strictSSLWarn)
	}
	if req.HasBody && req.Body != nil {
		isPruneMethod := out.Method == http.MethodGet || out.Method == http.MethodHead
		disableBodyPruning := effPPB != nil && effPPB.DisableBodyPruning != nil && *effPPB.DisableBodyPruning
		if isPruneMethod && !disableBodyPruning {
			extraWarnings = append(extraWarnings, fmt.Sprintf("Pruned request body for %s request (set disable_body_pruning = true to send it)", out.Method))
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
					uk, kSec := resolver.Expand(u.Key)
					uv, vSec := resolver.Expand(u.Value)
					if kSec && resolver.Mask(uk) != uk {
						qKeyEsc := url.QueryEscape(uk)
						resolver.AddSecret(qKeyEsc)
						if rfc := strings.ReplaceAll(qKeyEsc, "+", "%20"); rfc != qKeyEsc {
							resolver.AddSecret(rfc)
						}
					}
					if vSec && resolver.Mask(uv) != uv {
						qValEsc := url.QueryEscape(uv)
						resolver.AddSecret(qValEsc)
						if rfc := strings.ReplaceAll(qValEsc, "+", "%20"); rfc != qValEsc {
							resolver.AddSecret(rfc)
						}
					}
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
						safePath, pathErr := resolveFilePathWithinBaseDir(baseDir, fPath, opts.AllowExternalFiles)
						if pathErr != nil {
							return nil, pathErr
						}
						out.FormParts = append(out.FormParts, ResolvedFormPart{
							Key:         fk,
							FilePath:    safePath,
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
				safePath, pathErr := resolveFilePathWithinBaseDir(baseDir, fPath, opts.AllowExternalFiles)
				if pathErr != nil {
					return nil, pathErr
				}
				out.FileSrc = safePath
			}
		}
	}

	var (
		bodyBytes   []byte
		runtimeCT   string
		bodyPreview string
		isBinary    bool
		payloadErr  error
	)
	contentTypeSuppressed := isSystemHeaderDisabled(effPPB, "Content-Type") && !explicitHeaderKeys["Content-Type"]
	needBody := !opts.SkipBodyMaterialization || auth.RequiresBody(effAuth, out.BodyMode)
	if needBody {
		bodyBytes, runtimeCT, bodyPreview, isBinary, payloadErr = buildRequestPayload(out)
		out.payloadBytes = bodyBytes
		out.runtimeContentType = runtimeCT
		out.bodyPreview = bodyPreview
		out.isBinaryBody = isBinary
		out.payloadErr = payloadErr
		out.hasCachedPayload = true
		if payloadErr != nil && opts.SkipBodyMaterialization && auth.RequiresBody(effAuth, out.BodyMode) {
			return nil, payloadErr
		}
		if payloadErr == nil && auth.RequiresBody(effAuth, out.BodyMode) && out.BodyMode != "" && out.BodyMode != "file" {
			out.SignedBody = append([]byte(nil), bodyBytes...)
			if !contentTypeSuppressed {
				out.SignedContentType = runtimeCT
			}
		}
	}

	// 認証コンテキスト用ヘッダ（urlencoded/formdata の暗黙 Content-Type も署名計算へ含める）
	ctxHeaders := make([]auth.HeaderKV, 0, len(out.Headers)+1)
	for _, h := range out.Headers {
		ctxHeaders = append(ctxHeaders, auth.HeaderKV{Key: h.Key, Value: h.Value})
	}
	if !hasHeader("Content-Type") && runtimeCT != "" && !contentTypeSuppressed {
		ctxHeaders = append(ctxHeaders, auth.HeaderKV{Key: "Content-Type", Value: runtimeCT})
	}

	timeout := time.Duration(opts.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	appliedAuth, err := auth.ApplyWithContext(effAuth, resolver, auth.RequestContext{
		Method:         out.Method,
		URL:            out.URL,
		Headers:        ctxHeaders,
		Body:           bodyBytes,
		Context:        opts.Context,
		Timeout:        timeout,
		Insecure:       insecureSkipVerify,
		DisableNetwork: opts.DisableNetworkAuth,
	})
	if err != nil {
		if !insecureSkipVerify && strictSSLWarn != "" && isTLSCertError(err) {
			return nil, fmt.Errorf("%w (%s)", err, strictSSLWarn)
		}
		return nil, err
	}
	out.AppliedAuth = appliedAuth

	if appliedAuth != nil {
		if appliedAuth.ResolvedURL != "" {
			out.URL = appliedAuth.ResolvedURL
		}
		if len(appliedAuth.Warnings) > 0 {
			extraWarnings = append(extraWarnings, appliedAuth.Warnings...)
		}
		out.URL = appendAuthQueryParams(out.URL, appliedAuth.AllQueryParams(), resolver)
		for _, h := range appliedAuth.AllHeaders() {
			if h.Key != "" && !hasHeader(h.Key) {
				out.Headers = append(out.Headers, KV{Key: h.Key, Value: h.Value})
				explicitHeaderKeys[textproto.CanonicalMIMEHeaderKey(h.Key)] = true
			}
		}
	}

	out.Warnings = mergeWarnings(resolver.Warnings(), extraWarnings)
	return out, nil
}

// Execute は prerequest / HTTP リクエスト / test スクリプトを実行し、変数永続化と RunResult 構築を行う。
func Execute(tomlText string, opts Options) (*RunResult, error) {
	timeout := time.Duration(opts.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	baseCtx := opts.Context
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, timeout)
	defer cancel()

	resolveOpts := opts
	resolveOpts.Context = ctx
	prep, err := prepareRequest(tomlText, resolveOpts)
	if err != nil {
		if prep != nil && prep.execCtx != nil {
			_ = persistDirtyScopes(opts, prep.execCtx)
			err = maskResolverError(prep.execCtx.resolver, err)
		}
		return nil, err
	}

	execCtx := prep.execCtx
	reqCopy := prep.reqCopy
	resolved := prep.resolved
	allTests := prep.allTests
	allLogs := prep.allLogs
	allScriptErrs := prep.allScriptErrs

	failWithPersist := func(execErr error) (*RunResult, error) {
		_ = persistDirtyScopes(opts, execCtx)
		if execCtx != nil {
			execErr = maskResolverError(execCtx.resolver, execErr)
		}
		return nil, execErr
	}

	var (
		bodyBytes          []byte
		runtimeContentType string
		bodyPreview        string
		isBinaryBody       bool
	)
	if resolved.hasCachedPayload {
		if resolved.payloadErr != nil {
			return failWithPersist(resolved.payloadErr)
		}
		bodyBytes = resolved.payloadBytes
		runtimeContentType = resolved.runtimeContentType
		bodyPreview = resolved.bodyPreview
		isBinaryBody = resolved.isBinaryBody
	} else {
		bodyBytes, runtimeContentType, bodyPreview, isBinaryBody, err = buildRequestPayload(resolved)
		if err != nil {
			return failWithPersist(err)
		}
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

	makeBody := func() io.ReadCloser {
		if len(bodyBytes) == 0 {
			return nil
		}
		return io.NopCloser(bytes.NewReader(bodyBytes))
	}

	req, err := http.NewRequestWithContext(ctx, resolved.Method, resolved.URL, makeBody())
	if err != nil {
		return failWithPersist(fmt.Errorf("failed to build HTTP request: %w", err))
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
	var redirectWarnings []string
	userMaxRedirects := defaultMaxRedirects
	if opts.MaxRedirects < 0 {
		userMaxRedirects = 0
	} else if opts.MaxRedirects > 0 {
		if opts.MaxRedirects > hardMaxRedirects {
			userMaxRedirects = hardMaxRedirects
			redirectWarnings = append(redirectWarnings, fmt.Sprintf("max_redirects (%d) exceeds hard limit (%d); clamped to %d", opts.MaxRedirects, hardMaxRedirects, hardMaxRedirects))
		} else {
			userMaxRedirects = opts.MaxRedirects
		}
	}
	maxRedirects := userMaxRedirects
	if followRedirects && effPPB != nil && effPPB.MaxRedirects != nil && *effPPB.MaxRedirects >= 0 {
		if *effPPB.MaxRedirects > userMaxRedirects {
			redirectWarnings = append(redirectWarnings, fmt.Sprintf("collection max_redirects (%d) exceeds limit (%d); clamped to %d (configure max_redirects to override)", *effPPB.MaxRedirects, userMaxRedirects, userMaxRedirects))
		} else {
			maxRedirects = *effPPB.MaxRedirects
		}
	}
	followOriginalMethod := effPPB != nil && effPPB.FollowOriginalHttpMethod != nil && *effPPB.FollowOriginalHttpMethod
	followAuthHeader := effPPB != nil && effPPB.FollowAuthorizationHeader != nil && *effPPB.FollowAuthorizationHeader
	insecureSkipVerify, strictSSLWarn := EffectiveInsecureSkipVerify(opts, effPPB)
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
	var rt http.RoundTripper = &verboseRoundTripper{
		base:   baseTransport,
		logger: tl,
	}
	if auth.NeedsChallenge(resolved.EffectiveAuth) && resolved.AppliedAuth == nil {
		rt = auth.NewChallengeRoundTripper(rt, resolved.EffectiveAuth, resolved.Resolver)
	}

	rc := newRedirectController(
		req,
		maxRedirects,
		followAuthHeader,
		resolved.EffectiveAuth,
		resolved.AppliedAuth,
		resolved.Resolver,
		effPPB,
		resolved.ExplicitHeaderKeys,
		timeout,
		insecureSkipVerify,
		opts.DisableNetworkAuth,
		tl,
	)

	client := &http.Client{
		Transport: rt,
		Timeout:   timeout,
		CheckRedirect: func(nextReq *http.Request, via []*http.Request) error {
			if !followRedirects || followOriginalMethod {
				return http.ErrUseLastResponse
			}
			var prevReq *http.Request
			if len(via) > 0 {
				prevReq = via[len(via)-1]
			}
			return rc.prepareHop(nextReq, prevReq, len(via))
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
		resp, err = executeWithOriginalMethodRedirects(ctx, client, req, makeBody, bodyBytes, rc, trace)
	} else {
		resp, err = client.Do(req)
	}
	if err != nil {
		if !insecureSkipVerify && strictSSLWarn != "" && isTLSCertError(err) {
			return failWithPersist(fmt.Errorf("HTTP request failed: %w (%s)", err, strictSSLWarn))
		}
		return failWithPersist(fmt.Errorf("HTTP request failed: %w", err))
	}
	defer resp.Body.Close()

	respCT := resp.Header.Get("Content-Type")
	streamed, err := readResponseBodyStream(
		resp.Body,
		respCT,
		resp.Header.Get("Content-Disposition"),
		resolved.Method,
		reqCopy.Name,
		resolved.URL,
		opts.MaxInlineBodyBytes,
		opts.MaxResponseBodyBytes,
		responseBodyWriteOptions{
			Dir:             opts.ResponseBodyDir,
			Cleanup:         opts.ResponseBodyCleanup,
			MaxAgeDays:      opts.ResponseBodyMaxAgeDays,
			MaxFiles:        opts.ResponseBodyMaxFiles,
			ExtraExtensions: opts.ResponseBodyExtraExtensions,
		},
		time.Now(),
	)
	if err != nil {
		return failWithPersist(fmt.Errorf("failed to read response body: %w", err))
	}
	totalDur := time.Since(startTotal)

	isBin := streamed.IsBinary
	maxInlineBytes := opts.MaxInlineBodyBytes
	if maxInlineBytes == 0 {
		maxInlineBytes = defaultMaxInlineBodyBytes
	}

	bodyFile := streamed.BodyFile
	var bodyWarnings []string
	bodyWarnings = append(bodyWarnings, redirectWarnings...)
	bodyWarnings = append(bodyWarnings, rc.warnings...)
	bodyWarnings = append(bodyWarnings, streamed.Warnings...)
	for _, wMsg := range bodyWarnings {
		tl.logf("* %s", wMsg)
	}
	displayBody := ""
	if bodyFile != "" {
		ctLabel := respCT
		if strings.TrimSpace(ctLabel) == "" {
			ctLabel = "unknown"
		}
		if isBin {
			tl.logf("* Binary response (%d bytes, %s)", streamed.SizeBytes, ctLabel)
		} else {
			tl.logf("* Response body (%d bytes, %s) exceeded inline limit (%d bytes)", streamed.SizeBytes, ctLabel, maxInlineBytes)
		}
		tl.logf("* Saved to: %s", bodyFile)
	} else if !isBin && len(streamed.InlineBytes) > 0 {
		displayBody = formatResponseBody(respCT, streamed.InlineBytes)
		if displayBody != "" {
			tl.logResponseBody(displayBody)
		}
	}

	timings := tl.timings(totalDur)
	tl.logf("* Timings: dns=%dms tcp=%dms tls=%dms ttfb=%dms total=%dms",
		timings.DNSMS, timings.TCPMS, timings.TLSMS, timings.TTFBMS, timings.TotalMS)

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

	// test スクリプト実行 (Collection -> Folder -> Request)
	testScripts := collectPhaseScripts(execCtx.doc.Collection.Scripts, execCtx.folderScripts, reqCopy.Scripts, false)
	if len(testScripts) > 0 {
		if opts.DisableScripts {
			bodyWarnings = append(bodyWarnings, "Skipped test script because script execution is disabled")
		} else {
			respStatus := strings.TrimSpace(strings.TrimPrefix(resp.Status, fmt.Sprintf("%d", resp.StatusCode)))
			if respStatus == "" {
				respStatus = http.StatusText(resp.StatusCode)
			}
			scriptRespHeaders := make([]script.Header, 0, len(respHeaders))
			for _, h := range respHeaders {
				scriptRespHeaders = append(scriptRespHeaders, script.Header{Key: h.Key, Value: h.Value})
			}
			scriptReqHeaders := make([]script.Header, 0, len(execHeaders))
			for _, h := range execHeaders {
				scriptReqHeaders = append(scriptReqHeaders, script.Header{Key: h.Key, Value: h.Value})
			}
			testReqState := &script.RequestState{
				Method:   resolved.Method,
				URL:      resolved.URL,
				Headers:  scriptReqHeaders,
				BodyMode: resolved.BodyMode,
				BodyRaw:  resolved.RawBody,
			}
			var scriptBody []byte
			if bodyFile != "" {
				if !isBin && streamed.SizeBytes <= defaultMaxScriptResponseBodyBytes {
					loaded, loadErr := readFileLimited(bodyFile, defaultMaxScriptResponseBodyBytes)
					if loadErr != nil {
						bodyWarnings = append(bodyWarnings, fmt.Sprintf("Failed to read offloaded response file for test script: %v", loadErr))
					} else {
						scriptBody = loaded
					}
				} else if streamed.SizeBytes > 0 {
					bodyWarnings = append(bodyWarnings, fmt.Sprintf("Skipped loading offloaded response body for pm.response.text()/json() in test script because it is binary or exceeds %d bytes", defaultMaxScriptResponseBodyBytes))
				}
			} else if len(streamed.InlineBytes) > 0 {
				if int64(len(streamed.InlineBytes)) <= defaultMaxScriptResponseBodyBytes {
					scriptBody = streamed.InlineBytes
				} else {
					bodyWarnings = append(bodyWarnings, fmt.Sprintf("Skipped loading response body for pm.response.text()/json() in test script because it exceeds %d bytes", defaultMaxScriptResponseBodyBytes))
				}
			}

			testRunner := script.NewRunner(script.RunOptions{
				EventName:   "test",
				RequestName: reqCopy.Name,
				RequestID:   reqCopy.ID,
				Resolver:    execCtx.resolver,
				Request:     testReqState,
				Response: &script.ResponseInfo{
					Code:         resp.StatusCode,
					Status:       respStatus,
					ResponseTime: timings.TotalMS,
					ResponseSize: int(streamed.SizeBytes),
					Headers:      scriptRespHeaders,
					Body:         scriptBody,
				},
			})
			for _, code := range testScripts {
				testRunner.Run(code)
			}
			allTests = append(allTests, testRunner.Tests...)
			allLogs = append(allLogs, testRunner.MaskedConsoleLogs()...)
			allScriptErrs = append(allScriptErrs, testRunner.MaskedScriptErrors()...)
			bodyWarnings = append(bodyWarnings, testRunner.Warnings...)
		}
	}

	// Current Value ローカル永続化
	if err := persistDirtyScopes(opts, execCtx); err != nil {
		return nil, maskResolverError(execCtx.resolver, err)
	}

	// prerequest / test 中に増えた secret 値も確実にマスクされるよう、ここで再度 Mask 適用
	for i := range allTests {
		allTests[i].Name = execCtx.resolver.Mask(allTests[i].Name)
		allTests[i].Error = execCtx.resolver.Mask(allTests[i].Error)
	}
	for i := range allLogs {
		allLogs[i].Message = execCtx.resolver.Mask(allLogs[i].Message)
	}
	for i := range allScriptErrs {
		allScriptErrs[i] = execCtx.resolver.Mask(allScriptErrs[i])
	}

	return &RunResult{
		StatusCode:  resp.StatusCode,
		StatusText:  resp.Status,
		Proto:       resp.Proto,
		DurationMS:  timings.TotalMS,
		Timings:     timings,
		SizeBytes:   int(streamed.SizeBytes),
		ContentType: respCT,
		Headers:     respHeaders,
		Body:        displayBody,
		BodyFile:    bodyFile,
		IsBinary:    isBin,
		Request: RequestSummary{
			Method:  resolved.Method,
			URL:     resolved.Resolver.Mask(resolved.URL),
			Headers: maskedHeaders,
			Body:    summaryBody,
		},
		Verbose:          tl.String(),
		VerboseBodyRange: tl.responseBodyRange(),
		Warnings:         mergeWarnings(resolved.Warnings, prep.extraWarnings, execCtx.resolver.Warnings(), bodyWarnings),
		Tests:            allTests,
		ConsoleLogs:      allLogs,
		ScriptErrors:     allScriptErrs,
	}, nil
}

func collectPhaseScripts(col *tomlconv.Scripts, folders []*tomlconv.Scripts, req *tomlconv.Scripts, isPre bool) []string {
	var out []string
	pick := func(s *tomlconv.Scripts) {
		if s == nil {
			return
		}
		code := s.Test
		if isPre {
			code = s.PreRequest
		}
		if strings.TrimSpace(code) != "" {
			out = append(out, code)
		}
	}
	pick(col)
	for _, f := range folders {
		pick(f)
	}
	pick(req)
	return out
}

func buildScriptRequestState(req tomlconv.Request) *script.RequestState {
	headers := make([]script.Header, 0, len(req.Headers))
	for _, h := range req.Headers {
		if h.Disabled {
			continue
		}
		headers = append(headers, script.Header{Key: h.Key, Value: h.Value})
	}
	var bodyMode, bodyRaw string
	if req.HasBody && req.Body != nil {
		bodyMode = req.Body.Mode
		bodyRaw = req.Body.Raw
	}
	return &script.RequestState{
		Method:   req.Method,
		URL:      req.URL,
		Headers:  headers,
		BodyMode: bodyMode,
		BodyRaw:  bodyRaw,
	}
}

func applyScriptRequestMutations(req *tomlconv.Request, state *script.RequestState) {
	if state == nil {
		return
	}
	if state.Method != "" {
		req.Method = state.Method
	}
	req.URL = state.URL

	newHeaders := make([]tomlconv.KVEntry, 0, len(state.Headers))
	for _, h := range state.Headers {
		newHeaders = append(newHeaders, tomlconv.KVEntry{Key: h.Key, Value: h.Value})
	}
	req.Headers = newHeaders

	if req.HasBody && req.Body != nil {
		if state.BodyMode != req.Body.Mode || state.BodyRaw != req.Body.Raw {
			b := *req.Body
			if state.BodyMode != "" {
				b.Mode = state.BodyMode
			}
			b.Raw = state.BodyRaw
			req.Body = &b
		}
	} else if state.BodyRaw != "" || state.BodyMode != "" {
		mode := state.BodyMode
		if mode == "" {
			mode = "raw"
		}
		req.HasBody = true
		req.Body = &tomlconv.Body{
			Mode: mode,
			Raw:  state.BodyRaw,
		}
	}
}

func readFileLimited(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLimitedFromFile(f, maxBytes)
}

func readLimitedFromFile(f *os.File, maxBytes int64) ([]byte, error) {
	if info, statErr := f.Stat(); statErr == nil && info.Mode().IsRegular() && info.Size() > maxBytes {
		return nil, fmt.Errorf("file size exceeds limit (%d bytes): %d bytes", maxBytes, info.Size())
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("file size exceeds limit (%d bytes)", maxBytes)
	}
	return b, nil
}

func readRequestFileLimited(baseDir, safePath string, allowExternal bool, maxBytes int64) ([]byte, error) {
	if allowExternal {
		return readFileLimited(safePath, maxBytes)
	}
	_, evalBase, err := resolveBaseAndEvalDir(baseDir)
	if err != nil {
		return nil, err
	}
	evalTarget, err := filepath.EvalSymlinks(safePath)
	if err != nil {
		return nil, err
	}
	if !isPathWithinDir(evalBase, evalTarget) || evalTarget == evalBase {
		return nil, fmt.Errorf("file reference outside base_dir via symlink is denied: %s (set allow_external_files = true to allow)", safePath)
	}
	rel, err := filepath.Rel(evalBase, evalTarget)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(evalBase)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLimitedFromFile(f, maxBytes)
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
			return nil, "", "", true, fmt.Errorf("src is not specified for body.mode = \"file\"")
		}
		safeSrc, pathErr := resolveFilePathWithinBaseDir(r.baseDir, r.FileSrc, r.allowExternalFiles)
		if pathErr != nil {
			return nil, "", "", true, pathErr
		}
		b, readErr := readRequestFileLimited(r.baseDir, safeSrc, r.allowExternalFiles, defaultMaxRequestBodyBytes)
		if readErr != nil {
			return nil, "", "", true, fmt.Errorf("failed to read request body file (%s): %w", safeSrc, readErr)
		}
		return b, "", fmt.Sprintf("<file %s: %d bytes>", safeSrc, len(b)), true, nil
	case "formdata":
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		hasFile := false
		var totalFileBytes int64
		for _, p := range r.FormParts {
			if p.FilePath != "" {
				hasFile = true
				safePartPath, pathErr := resolveFilePathWithinBaseDir(r.baseDir, p.FilePath, r.allowExternalFiles)
				if pathErr != nil {
					return nil, "", "", true, pathErr
				}
				remaining := defaultMaxRequestBodyBytes - totalFileBytes
				if remaining < 0 {
					remaining = 0
				}
				fData, readErr := readRequestFileLimited(r.baseDir, safePartPath, r.allowExternalFiles, remaining)
				if readErr != nil {
					return nil, "", "", true, fmt.Errorf("failed to read formdata file (%s): %w", safePartPath, readErr)
				}
				totalFileBytes += int64(len(fData))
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
		preview := ""
		if !hasFile {
			preview = string(b)
		}
		return b, w.FormDataContentType(), preview, hasFile, nil
	default:
		return nil, "", "", false, fmt.Errorf("unsupported body mode: %s", r.BodyMode)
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
	mu            sync.Mutex
	lines         []string
	pendingReq    *http.Request
	resolver      *vars.Resolver
	bodyPreview   string
	isBinaryBody  bool
	bodyLen       int
	hopCount      int
	respBodyRange *VerboseBodyRange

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
	hostLine := fmt.Sprintf("> Host: %s", host)
	if t.resolver != nil {
		hostLine = t.resolver.Mask(hostLine)
	}
	t.lines = append(t.lines, hostLine)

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
	statusLine := fmt.Sprintf("< %s %s", resp.Proto, resp.Status)
	if t.resolver != nil {
		statusLine = t.resolver.Mask(statusLine)
	}
	t.lines = append(t.lines, statusLine)
	keys := make([]string, 0, len(resp.Header))
	for k := range resp.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range resp.Header[k] {
			hl := fmt.Sprintf("< %s: %s", k, v)
			if t.resolver != nil {
				hl = t.resolver.Mask(hl)
			}
			t.lines = append(t.lines, hl)
		}
	}
	t.lines = append(t.lines, "<")
}

func (t *traceLogger) logResponseBody(body string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	text := strings.ReplaceAll(body, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "")
	text = strings.TrimSuffix(text, "\n")
	if t.resolver != nil {
		text = t.resolver.Mask(text)
	}
	bodyLines := strings.Split(text, "\n")
	startLine := len(t.lines) + 1
	t.lines = append(t.lines, bodyLines...)
	endLine := len(t.lines)
	t.respBodyRange = &VerboseBodyRange{
		StartLine: startLine,
		EndLine:   endLine,
	}
}

func (t *traceLogger) responseBodyRange() *VerboseBodyRange {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.respBodyRange == nil {
		return nil
	}
	cp := *t.respBodyRange
	return &cp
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

func isPathWithinDir(baseDir, targetPath string) bool {
	rel, err := filepath.Rel(baseDir, targetPath)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func resolveBaseAndEvalDir(baseDir string) (string, string, error) {
	if strings.TrimSpace(baseDir) == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", "", fmt.Errorf("failed to get base_dir: %w", err)
		}
		baseDir = wd
	}
	absBase, err := filepath.Abs(filepath.Clean(baseDir))
	if err != nil {
		return "", "", fmt.Errorf("failed to resolve base_dir: %w", err)
	}
	evalBase, eErr := filepath.EvalSymlinks(absBase)
	if eErr != nil {
		if !errors.Is(eErr, os.ErrNotExist) {
			return "", "", fmt.Errorf("failed to resolve symlinks in base_dir: %w", eErr)
		}
		evalBase = absBase
	}
	return absBase, evalBase, nil
}

func splitRelSegments(rel string) []string {
	if rel == "" || rel == "." {
		return nil
	}
	parts := strings.Split(rel, string(filepath.Separator))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" && p != "." {
			out = append(out, p)
		}
	}
	return out
}

func matchingBaseDir(absBase, evalBase, target string) (string, string, bool) {
	if isPathWithinDir(evalBase, target) {
		rel, err := filepath.Rel(evalBase, target)
		if err == nil {
			return evalBase, rel, true
		}
	}
	if isPathWithinDir(absBase, target) {
		rel, err := filepath.Rel(absBase, target)
		if err == nil {
			return absBase, rel, true
		}
	}
	return "", "", false
}

func verifyNoDanglingSymlinkEscape(absBase, evalBase, absCandidate, rawLabel string) error {
	startBase, rel, ok := matchingBaseDir(absBase, evalBase, absCandidate)
	if !ok {
		return fmt.Errorf("file reference outside base_dir is denied by default: %s (set allow_external_files = true to allow)", rawLabel)
	}
	segs := splitRelSegments(rel)
	if len(segs) == 0 {
		return fmt.Errorf("base_dir itself cannot be specified as a file: %s", rawLabel)
	}

	const maxSymlinkHops = 40
	hops := 0
	cur := startBase

	for len(segs) > 0 {
		seg := segs[0]
		segs = segs[1:]

		next := filepath.Clean(filepath.Join(cur, seg))
		if !isPathWithinDir(absBase, next) && !isPathWithinDir(evalBase, next) {
			return fmt.Errorf("file reference outside base_dir via symlink is denied: %s (set allow_external_files = true to allow)", rawLabel)
		}

		info, err := os.Lstat(next)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("failed to validate file path (%s): %w", rawLabel, err)
		}

		if info.Mode()&os.ModeSymlink != 0 {
			hops++
			if hops > maxSymlinkHops {
				return fmt.Errorf("file reference denied due to symlink loop or nesting limit exceeded: %s", rawLabel)
			}
			linkTarget, rErr := os.Readlink(next)
			if rErr != nil {
				return fmt.Errorf("failed to read symlink (%s): %w", rawLabel, rErr)
			}
			resolvedTarget := linkTarget
			if !filepath.IsAbs(resolvedTarget) {
				resolvedTarget = filepath.Join(filepath.Dir(next), resolvedTarget)
			}
			absTarget, aErr := filepath.Abs(filepath.Clean(resolvedTarget))
			if aErr != nil {
				return fmt.Errorf("failed to resolve symlink target (%s): %w", rawLabel, aErr)
			}
			nextBase, nextRel, inBase := matchingBaseDir(absBase, evalBase, absTarget)
			if !inBase {
				return fmt.Errorf("file reference outside base_dir via symlink is denied: %s (set allow_external_files = true to allow)", rawLabel)
			}
			prefixSegs := splitRelSegments(nextRel)
			if len(prefixSegs) == 0 && len(segs) == 0 {
				return fmt.Errorf("base_dir itself cannot be specified as a file: %s", rawLabel)
			}
			cur = nextBase
			segs = append(prefixSegs, segs...)
			continue
		}

		cur = next
	}
	return nil
}

func resolveFilePathWithinBaseDir(baseDir, rawPath string, allowExternal bool) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", nil
	}
	if allowExternal {
		resolved := resolveRelPath(baseDir, trimmed)
		absResolved, err := filepath.Abs(filepath.Clean(resolved))
		if err != nil {
			return "", fmt.Errorf("failed to resolve file path (%s): %w", trimmed, err)
		}
		return absResolved, nil
	}

	absBase, evalBase, err := resolveBaseAndEvalDir(baseDir)
	if err != nil {
		return "", err
	}

	var candidate string
	if filepath.IsAbs(trimmed) {
		candidate = filepath.Clean(trimmed)
	} else {
		candidate = filepath.Join(absBase, trimmed)
	}
	absCandidate, err := filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("failed to resolve file path (%s): %w", trimmed, err)
	}
	if !isPathWithinDir(absBase, absCandidate) && !isPathWithinDir(evalBase, absCandidate) {
		return "", fmt.Errorf("file reference outside base_dir is denied by default: %s (set allow_external_files = true to allow)", trimmed)
	}
	if absCandidate == absBase || absCandidate == evalBase {
		return "", fmt.Errorf("base_dir itself cannot be specified as a file: %s", trimmed)
	}

	evalTarget, eErr := filepath.EvalSymlinks(absCandidate)
	if eErr == nil {
		if !isPathWithinDir(evalBase, evalTarget) || evalTarget == evalBase {
			return "", fmt.Errorf("file reference outside base_dir via symlink is denied: %s (set allow_external_files = true to allow)", trimmed)
		}
		if info, sErr := os.Stat(evalTarget); sErr == nil && info.IsDir() {
			return "", fmt.Errorf("directory cannot be specified as a file: %s", trimmed)
		}
		return absCandidate, nil
	}
	if !errors.Is(eErr, os.ErrNotExist) {
		return "", fmt.Errorf("failed to resolve symlinks for file path (%s): %w", trimmed, eErr)
	}

	if dErr := verifyNoDanglingSymlinkEscape(absBase, evalBase, absCandidate, trimmed); dErr != nil {
		return "", dErr
	}

	return absCandidate, nil
}

func mergeWarnings(groups ...[]string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, g := range groups {
		for _, w := range g {
			if w == "" || seen[w] {
				continue
			}
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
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

type redirectController struct {
	initialReq         *http.Request
	initialURL         *url.URL
	initialOrigin      string
	initialAuthHeader  []string
	maxRedirects       int
	followAuthHeader   bool
	effAuth            *auth.Config
	appliedAuth        *auth.Applied
	lastAppliedAuth    *auth.Applied
	resolver           *vars.Resolver
	effPPB             *tomlconv.ProtocolProfileBehavior
	explicitHeaders    map[string]bool
	timeout            time.Duration
	insecure           bool
	disableNetworkAuth bool
	tl                 *traceLogger
	crossedOrigin      bool
	downgraded         bool
	warnings           []string
	warningSet         map[string]bool
}

func (rc *redirectController) addWarning(msg string) {
	if rc == nil || msg == "" {
		return
	}
	if rc.warningSet == nil {
		rc.warningSet = make(map[string]bool)
	}
	if rc.warningSet[msg] {
		return
	}
	rc.warningSet[msg] = true
	rc.warnings = append(rc.warnings, msg)
}

func newRedirectController(
	initialReq *http.Request,
	maxRedirects int,
	followAuthHeader bool,
	effAuth *auth.Config,
	appliedAuth *auth.Applied,
	resolver *vars.Resolver,
	effPPB *tomlconv.ProtocolProfileBehavior,
	explicitHeaders map[string]bool,
	timeout time.Duration,
	insecure bool,
	disableNetworkAuth bool,
	tl *traceLogger,
) *redirectController {
	var initAuth []string
	if initialReq != nil {
		if vals := initialReq.Header["Authorization"]; len(vals) > 0 {
			initAuth = append([]string(nil), vals...)
		}
	}
	var initURL *url.URL
	if initialReq != nil {
		initURL = initialReq.URL
	}
	return &redirectController{
		initialReq:         initialReq,
		initialURL:         initURL,
		initialOrigin:      auth.OriginKey(initURL),
		initialAuthHeader:  initAuth,
		maxRedirects:       maxRedirects,
		followAuthHeader:   followAuthHeader,
		effAuth:            effAuth,
		appliedAuth:        appliedAuth,
		lastAppliedAuth:    appliedAuth,
		resolver:           resolver,
		effPPB:             effPPB,
		explicitHeaders:    explicitHeaders,
		timeout:            timeout,
		insecure:           insecure,
		disableNetworkAuth: disableNetworkAuth,
		tl:                 tl,
	}
}

func (rc *redirectController) prepareHop(nextReq, prevReq *http.Request, viaCount int) error {
	if viaCount > rc.maxRedirects {
		return fmt.Errorf("redirect count exceeded limit (%d)", rc.maxRedirects)
	}

	nextOrigin := auth.OriginKey(nextReq.URL)
	prevOrigin := ""
	if prevReq != nil {
		prevOrigin = auth.OriginKey(prevReq.URL)
	}
	if rc.initialURL != nil && strings.EqualFold(rc.initialURL.Scheme, "https") &&
		nextReq.URL != nil && !strings.EqualFold(nextReq.URL.Scheme, "https") {
		rc.downgraded = true
	}
	if rc.crossedOrigin || nextOrigin != rc.initialOrigin || (prevOrigin != "" && nextOrigin != prevOrigin) {
		rc.crossedOrigin = true
	}

	if rc.crossedOrigin {
		restoredAuth := rc.followAuthHeader && !rc.downgraded && len(rc.initialAuthHeader) > 0
		strippedHeaders := stripRedirectAuthHeaders(nextReq.Header, rc.appliedAuth, rc.lastAppliedAuth, rc.resolver, !restoredAuth)
		if len(strippedHeaders) > 0 {
			rc.addWarning(fmt.Sprintf("Stripped sensitive headers (%s) due to cross-origin redirect", strings.Join(strippedHeaders, ", ")))
		}
		if restoredAuth {
			nextReq.Header["Authorization"] = append([]string(nil), rc.initialAuthHeader...)
		}
		if stripCrossOriginBody(nextReq) {
			rc.addWarning("Suppressed forwarding request body and original HTTP method on cross-origin redirect for security")
		}
	} else if auth.IsRequestBound(rc.effAuth) {
		if rc.appliedAuth != nil {
			for _, ah := range rc.appliedAuth.AllHeaders() {
				if ah.Key != "" {
					nextReq.Header.Del(ah.Key)
				}
			}
		}
		if err := resignRedirectRequest(nextReq, rc.effAuth, rc.resolver, &rc.lastAppliedAuth, rc.timeout, rc.insecure, rc.disableNetworkAuth); err != nil {
			return err
		}
	}

	applyDisabledSystemHeaders(nextReq, rc.effPPB, rc.explicitHeaders)
	rc.tl.logf("* Issue another request to this URL: '%s'", nextReq.URL.String())
	return nil
}

func executeWithOriginalMethodRedirects(
	ctx context.Context,
	client *http.Client,
	initialReq *http.Request,
	makeBody func() io.ReadCloser,
	bodyBytes []byte,
	rc *redirectController,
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
		if len(via) > rc.maxRedirects {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			return nil, fmt.Errorf("redirect count exceeded limit (%d)", rc.maxRedirects)
		}

		locURL, parseErr := curReq.URL.Parse(loc)
		if parseErr != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			return nil, fmt.Errorf("failed to parse redirect target URL: %w", parseErr)
		}

		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()

		nextOrigin := auth.OriginKey(locURL)
		curOrigin := auth.OriginKey(curReq.URL)
		isCrossOriginHop := rc.crossedOrigin || nextOrigin != rc.initialOrigin || (curOrigin != "" && nextOrigin != curOrigin)

		nextMethod := initialReq.Method
		var nextBody io.ReadCloser
		blockedCrossOriginBody := false
		if isCrossOriginHop {
			if len(bodyBytes) > 0 || (nextMethod != http.MethodGet && nextMethod != http.MethodHead) {
				blockedCrossOriginBody = true
			}
			if nextMethod != http.MethodGet && nextMethod != http.MethodHead {
				nextMethod = http.MethodGet
			}
		} else {
			nextBody = makeBody()
		}

		nextReq, reqErr := http.NewRequestWithContext(ctx, nextMethod, locURL.String(), nextBody)
		if reqErr != nil {
			return nil, fmt.Errorf("failed to build redirect request: %w", reqErr)
		}
		if !isCrossOriginHop && len(bodyBytes) > 0 {
			nextReq.ContentLength = int64(len(bodyBytes))
			nextReq.GetBody = func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(bodyBytes)), nil
			}
		}

		for k, vals := range initialReq.Header {
			if strings.EqualFold(k, "Content-Length") {
				continue
			}
			if isCrossOriginHop && isCrossOriginBodyHeader(k) {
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
		if blockedCrossOriginBody {
			rc.addWarning("Suppressed forwarding request body and original HTTP method on cross-origin redirect for security")
		}
		if !isCrossOriginHop && initialReq.Host != "" && locURL.Host == initialReq.URL.Host {
			nextReq.Host = initialReq.Host
		}
		if err := rc.prepareHop(nextReq, curReq, len(via)); err != nil {
			return nil, err
		}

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

type maskedError struct {
	msg string
	err error
}

func (e *maskedError) Error() string { return e.msg }
func (e *maskedError) Unwrap() error { return e.err }

func maskResolverError(r *vars.Resolver, err error) error {
	if err == nil || r == nil {
		return err
	}
	if masked := r.Mask(err.Error()); masked != err.Error() {
		return &maskedError{msg: masked, err: err}
	}
	return err
}

func appendAuthQueryParams(rawURL string, authQueries []auth.QueryKV, resolver *vars.Resolver) string {
	if len(authQueries) == 0 {
		return rawURL
	}
	qParts := make([]string, 0, len(authQueries))
	for _, q := range authQueries {
		if resolver != nil {
			if q.Key != "" && resolver.Mask(q.Key) != q.Key {
				resolver.AddSecret(url.QueryEscape(q.Key))
			}
			if q.Value != "" && resolver.Mask(q.Value) != q.Value {
				resolver.AddSecret(url.QueryEscape(q.Value))
			}
		}
		qParts = append(qParts, url.QueryEscape(q.Key)+"="+url.QueryEscape(q.Value))
	}
	sep := "?"
	if strings.Contains(rawURL, "?") {
		sep = "&"
	}
	return rawURL + sep + strings.Join(qParts, "&")
}

func isCrossOriginBodyHeader(key string) bool {
	return strings.EqualFold(key, "Content-Type") ||
		strings.EqualFold(key, "Content-Length") ||
		strings.EqualFold(key, "Content-Encoding") ||
		strings.EqualFold(key, "Content-MD5")
}

func stripCrossOriginBody(req *http.Request) bool {
	if req == nil {
		return false
	}
	hasBody := req.Body != nil || req.ContentLength > 0 || req.GetBody != nil
	isNonSafeMethod := req.Method != http.MethodGet && req.Method != http.MethodHead
	hasBodyHeader := false
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Encoding", "Content-MD5"} {
		if _, exists := req.Header[textproto.CanonicalMIMEHeaderKey(h)]; exists {
			hasBodyHeader = true
			break
		}
	}
	if !hasBody && !isNonSafeMethod && !hasBodyHeader {
		return false
	}
	req.Body = nil
	req.GetBody = nil
	req.ContentLength = 0
	req.Header.Del("Content-Type")
	req.Header.Del("Content-Length")
	req.Header.Del("Content-Encoding")
	req.Header.Del("Content-MD5")
	if isNonSafeMethod {
		req.Method = http.MethodGet
	}
	return true
}

func stripRedirectAuthHeaders(h http.Header, initialApplied, lastApplied *auth.Applied, resolver *vars.Resolver, includeAuthorization bool) []string {
	if h == nil {
		return nil
	}
	removedSet := make(map[string]bool)
	delAndTrack := func(key string, trackWarning bool) {
		canon := textproto.CanonicalMIMEHeaderKey(key)
		if _, exists := h[canon]; exists {
			h.Del(canon)
			if trackWarning {
				removedSet[canon] = true
			}
		}
	}

	if includeAuthorization {
		delAndTrack("Authorization", true)
	} else {
		h.Del("Authorization")
	}
	for _, fixed := range []string{
		"Cookie",
		"Proxy-Authorization",
		"X-Amz-Security-Token",
		"X-Amz-Date",
		"X-Amz-Content-Sha256",
		"X-Api-Key",
		"X-Auth-Token",
		"Api-Key",
	} {
		delAndTrack(fixed, true)
	}
	for _, applied := range []*auth.Applied{initialApplied, lastApplied} {
		if applied == nil {
			continue
		}
		for _, ah := range applied.AllHeaders() {
			if ah.Key != "" {
				track := includeAuthorization || !strings.EqualFold(ah.Key, "Authorization")
				delAndTrack(ah.Key, track)
			}
		}
	}
	if resolver != nil {
		for k, vals := range h {
			for _, v := range vals {
				if v != "" && resolver.Mask(v) != v {
					delAndTrack(k, true)
					break
				}
			}
		}
	}
	if len(removedSet) == 0 {
		return nil
	}
	out := make([]string, 0, len(removedSet))
	for k := range removedSet {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func resignRedirectRequest(
	nextReq *http.Request,
	effAuth *auth.Config,
	resolver *vars.Resolver,
	lastApplied **auth.Applied,
	timeout time.Duration,
	insecure bool,
	disableNetworkAuth bool,
) error {
	var prevApplied *auth.Applied
	if lastApplied != nil {
		prevApplied = *lastApplied
	}

	if prevApplied != nil {
		for _, ah := range prevApplied.AllHeaders() {
			if ah.Key != "" {
				nextReq.Header.Del(ah.Key)
			}
		}
	}
	nextReq.Header.Del("Authorization")

	if prevApplied != nil && nextReq.URL != nil && nextReq.URL.RawQuery != "" {
		prevQs := prevApplied.AllQueryParams()
		if len(prevQs) > 0 {
			removeKeys := make(map[string]struct{}, len(prevQs))
			for _, q := range prevQs {
				removeKeys[q.Key] = struct{}{}
			}
			q := nextReq.URL.Query()
			changed := false
			for k := range removeKeys {
				if q.Has(k) {
					q.Del(k)
					changed = true
				}
			}
			if changed {
				nextReq.URL.RawQuery = q.Encode()
			}
		}
	}

	var hopBody []byte
	if nextReq.GetBody != nil {
		rc, err := nextReq.GetBody()
		if err != nil {
			return fmt.Errorf("failed to obtain request body during redirect: %w", err)
		}
		hopBody, err = io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return fmt.Errorf("failed to read request body during redirect: %w", err)
		}
	} else if nextReq.Body != nil {
		var err error
		hopBody, err = io.ReadAll(nextReq.Body)
		_ = nextReq.Body.Close()
		if err != nil {
			return fmt.Errorf("failed to read request body during redirect: %w", err)
		}
		nextReq.Body = io.NopCloser(bytes.NewReader(hopBody))
		nextReq.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(hopBody)), nil
		}
	}

	keys := make([]string, 0, len(nextReq.Header))
	for k := range nextReq.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	hopHeaders := make([]auth.HeaderKV, 0, len(keys)+1)
	if nextReq.Host != "" {
		hopHeaders = append(hopHeaders, auth.HeaderKV{Key: "Host", Value: nextReq.Host})
	}
	for _, k := range keys {
		for _, v := range nextReq.Header[k] {
			hopHeaders = append(hopHeaders, auth.HeaderKV{Key: k, Value: v})
		}
	}

	reApplied, err := auth.ApplyWithContext(effAuth, resolver, auth.RequestContext{
		Method:         nextReq.Method,
		URL:            nextReq.URL.String(),
		Headers:        hopHeaders,
		Body:           hopBody,
		Context:        nextReq.Context(),
		Timeout:        timeout,
		Insecure:       insecure,
		DisableNetwork: disableNetworkAuth,
	})
	if err != nil {
		return err
	}
	if lastApplied != nil {
		*lastApplied = reApplied
	}
	if reApplied != nil {
		if reApplied.ResolvedURL != "" {
			if parsedU, pErr := url.Parse(reApplied.ResolvedURL); pErr == nil {
				nextReq.URL = parsedU
			}
		}
		if qs := reApplied.AllQueryParams(); len(qs) > 0 {
			if parsedU, pErr := url.Parse(appendAuthQueryParams(nextReq.URL.String(), qs, resolver)); pErr == nil {
				nextReq.URL = parsedU
			}
		}
		for _, h := range reApplied.AllHeaders() {
			if h.Key != "" && nextReq.Header.Get(h.Key) == "" {
				nextReq.Header.Set(h.Key, h.Value)
			}
		}
	}
	return nil
}
