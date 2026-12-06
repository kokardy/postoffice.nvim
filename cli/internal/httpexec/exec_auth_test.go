package httpexec

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/auth"
)

func TestExecuteDigestChallenge(t *testing.T) {
	const (
		wantUser = "alice"
		wantPass = "digest-secret-pw"
		realm    = "api@example.com"
		nonce    = "dcd98b7102dd2f0e8b11d0f600bfb0c093"
		opaque   = "op123"
	)

	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"hello":"digest"}` {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		authHdr := r.Header.Get("Authorization")
		if authHdr == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="`+realm+`", qop="auth", nonce="`+nonce+`", opaque="`+opaque+`", algorithm=MD5`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		// サーバ側で response を検算
		if !strings.HasPrefix(authHdr, "Digest ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		cnonce := extractQuotedParam(authHdr, "cnonce")
		nc := extractUnquotedOrQuotedParam(authHdr, "nc")
		gotResp := extractQuotedParam(authHdr, "response")

		md5Hex := func(s string) string {
			h := md5.Sum([]byte(s))
			return hex.EncodeToString(h[:])
		}
		ha1 := md5Hex(wantUser + ":" + realm + ":" + wantPass)
		ha2 := md5Hex(r.Method + ":" + r.URL.RequestURI())
		wantResp := md5Hex(ha1 + ":" + nonce + ":" + nc + ":" + cnonce + ":auth:" + ha2)
		if gotResp != wantResp {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"body":` + string(body) + `}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, "env.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Test",
  "values": [
    { "key": "digest_pass", "value": "`+wantPass+`", "type": "secret" }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[[request]]
method = "POST"
url = "` + srv.URL + `/protected?x=1"
body_type = "json"
body = '{"hello":"digest"}'

[request.auth]
type = "digest"
username = "` + wantUser + `"
password = "{{digest_pass}}"
`

	res, err := Execute(tomlText, Options{Index: 0, EnvPath: envPath})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("expected 200 after digest challenge, got %d (verbose:\n%s)", res.StatusCode, res.Verbose)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts (401 + retry), got %d", attempts.Load())
	}
	if !strings.Contains(res.Verbose, "< HTTP/1.1 401 Unauthorized") || !strings.Contains(res.Verbose, "< HTTP/1.1 200 OK") {
		t.Fatalf("expected both 401 and 200 hops in verbose:\n%s", res.Verbose)
	}
	if strings.Contains(res.Verbose, wantPass) {
		t.Fatalf("password leaked in verbose:\n%s", res.Verbose)
	}
	if !strings.Contains(res.Verbose, `response="********"`) {
		t.Fatalf("expected digest response masked in verbose:\n%s", res.Verbose)
	}
}

func TestExecuteNTLMHandshake(t *testing.T) {
	// Type 2 メッセージを構築
	serverChal := [8]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88}
	var av bytes.Buffer
	av.Write([]byte{0x07, 0x00, 0x08, 0x00, 1, 2, 3, 4, 5, 6, 7, 8})
	av.Write([]byte{0x00, 0x00, 0x00, 0x00})
	avBytes := av.Bytes()

	t2 := make([]byte, 48+len(avBytes))
	copy(t2[0:8], "NTLMSSP\x00")
	t2[8] = 2
	t2[20] = 0x01
	t2[21] = 0x02
	t2[22] = 0x88
	copy(t2[24:32], serverChal[:])
	t2[40] = byte(len(avBytes))
	t2[42] = byte(len(avBytes))
	t2[44] = 48
	copy(t2[48:], avBytes)
	t2B64 := base64.StdEncoding.EncodeToString(t2)

	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := step.Add(1)
		body, _ := io.ReadAll(r.Body)
		if string(body) != "ntlm-body" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		authHdr := r.Header.Get("Authorization")
		if n == 1 {
			if !strings.HasPrefix(authHdr, "NTLM ") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(authHdr, "NTLM "))
			if err != nil || len(raw) < 12 || raw[8] != 1 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("WWW-Authenticate", "NTLM "+t2B64)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(authHdr, "NTLM ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(authHdr, "NTLM "))
		if err != nil || len(raw) < 64 || string(raw[:8]) != "NTLMSSP\x00" || raw[8] != 3 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("ntlm-ok"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, "env.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Test",
  "values": [
    { "key": "ntlm_pass", "value": "WinPass#99", "type": "secret" }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[[request]]
method = "POST"
url = "` + srv.URL + `/ntlm"
body_type = "text"
body = "ntlm-body"

[request.auth]
type = "ntlm"
username = "jdoe"
password = "{{ntlm_pass}}"
domain = "CORP"
workstation = "DEVBOX"
`

	res, err := Execute(tomlText, Options{Index: 0, EnvPath: envPath})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.StatusCode != 200 || res.Body != "ntlm-ok" {
		t.Fatalf("expected 200 ntlm-ok, got %d %q (verbose:\n%s)", res.StatusCode, res.Body, res.Verbose)
	}
	if step.Load() != 2 {
		t.Fatalf("expected 2 NTLM hops, got %d", step.Load())
	}
	if !strings.Contains(res.Verbose, "< HTTP/1.1 401 Unauthorized") || !strings.Contains(res.Verbose, "< HTTP/1.1 200 OK") {
		t.Fatalf("expected both hops logged in verbose:\n%s", res.Verbose)
	}
	if !strings.Contains(res.Verbose, "> Authorization: NTLM ********") {
		t.Fatalf("expected Type 3 NTLM token masked in verbose:\n%s", res.Verbose)
	}
}

func TestExecuteAdvancedStatelessAuthSchemes(t *testing.T) {
	t.Run("awsv4 header", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHdr := r.Header.Get("Authorization")
			amzDate := r.Header.Get("X-Amz-Date")
			secTok := r.Header.Get("X-Amz-Security-Token")
			if !strings.HasPrefix(authHdr, "AWS4-HMAC-SHA256 Credential=AKIA123/") || amzDate == "" || secTok != "sess-secret" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte("aws-ok"))
		}))
		defer srv.Close()

		tomlText := `
[[request]]
method = "POST"
url = "` + srv.URL + `/items?a=1"
body_type = "json"
body = '{"x":1}'

[request.auth]
type = "awsv4"
accessKey = "AKIA123"
secretKey = "super-aws-secret"
region = "us-east-1"
service = "execute-api"
sessionToken = "sess-secret"
`
		res, err := Execute(tomlText, Options{Index: 0})
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if res.StatusCode != 200 || res.Body != "aws-ok" {
			t.Fatalf("unexpected awsv4 response: %d %q", res.StatusCode, res.Body)
		}
		if strings.Contains(res.Verbose, "sess-secret") || !strings.Contains(res.Verbose, "Signature=********") {
			t.Fatalf("awsv4 secrets not properly masked in verbose:\n%s", res.Verbose)
		}
	})

	t.Run("oauth1 header with urlencoded body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHdr := r.Header.Get("Authorization")
			if !strings.HasPrefix(authHdr, "OAuth ") || !strings.Contains(authHdr, `oauth_signature_method="HMAC-SHA256"`) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte("oauth1-ok"))
		}))
		defer srv.Close()

		tomlText := `
[[request]]
method = "POST"
url = "` + srv.URL + `/oauth1"

[request.body]
mode = "urlencoded"

[request.body.fields]
status = "hello"

[request.auth]
type = "oauth1"
consumerKey = "ck-1"
consumerSecret = "cs-secret"
token = "tok-1"
tokenSecret = "ts-secret"
signatureMethod = "HMAC-SHA256"
`
		res, err := Execute(tomlText, Options{Index: 0})
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if res.StatusCode != 200 || res.Body != "oauth1-ok" {
			t.Fatalf("unexpected oauth1 response: %d %q", res.StatusCode, res.Body)
		}
		if !strings.Contains(res.Verbose, `oauth_signature="********"`) {
			t.Fatalf("oauth1 signature not masked:\n%s", res.Verbose)
		}
	})

	t.Run("oauth2 client_credentials end-to-end", func(t *testing.T) {
		tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cid, cs, ok := r.BasicAuth()
			if !ok || cid != "cid-e2e" || cs != "cs-e2e" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "e2e-oauth2-token",
				"token_type":   "Bearer",
				"expires_in":   120,
			})
		}))
		defer tokenSrv.Close()

		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer e2e-oauth2-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte("oauth2-ok"))
		}))
		defer apiSrv.Close()

		tomlText := `
[[request]]
method = "GET"
url = "` + apiSrv.URL + `/data"

[request.auth]
type = "oauth2"
grant_type = "client_credentials"
accessTokenUrl = "` + tokenSrv.URL + `"
clientId = "cid-e2e"
clientSecret = "cs-e2e"
`
		res, err := Execute(tomlText, Options{Index: 0})
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if res.StatusCode != 200 || res.Body != "oauth2-ok" {
			t.Fatalf("unexpected oauth2 response: %d %q", res.StatusCode, res.Body)
		}
		if strings.Contains(res.Verbose, "e2e-oauth2-token") || !strings.Contains(res.Verbose, "Bearer ********") {
			t.Fatalf("oauth2 token leaked in verbose:\n%s", res.Verbose)
		}
	})

	t.Run("hawk and edgegrid", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ah := r.Header.Get("Authorization")
			if strings.HasPrefix(ah, "Hawk ") {
				_, _ = w.Write([]byte("hawk-ok"))
				return
			}
			if strings.HasPrefix(ah, "EG1-HMAC-SHA256 ") {
				_, _ = w.Write([]byte("edge-ok"))
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()

		hawkTOML := `
[[request]]
method = "POST"
url = "` + srv.URL + `/hawk"
body_type = "json"
body = '{"a":1}'

[request.auth]
type = "hawk"
authId = "id-1"
authKey = "hawk-secret-key"
algorithm = "sha256"
includePayloadHash = true
`
		hRes, err := Execute(hawkTOML, Options{Index: 0})
		if err != nil || hRes.StatusCode != 200 || hRes.Body != "hawk-ok" {
			t.Fatalf("hawk failed: err=%v res=%+v", err, hRes)
		}
		if !strings.Contains(hRes.Verbose, `mac="********"`) {
			t.Fatalf("hawk mac not masked:\n%s", hRes.Verbose)
		}

		edgeTOML := `
[[request]]
method = "POST"
url = "` + srv.URL + `/edge"
body_type = "json"
body = '{"b":2}'

[request.headers]
X-Test = "val"

[request.auth]
type = "edgegrid"
accessToken = "at-1"
clientToken = "ct-1"
clientSecret = "cs-secret"
headersToSign = "X-Test"
`
		eRes, err := Execute(edgeTOML, Options{Index: 0})
		if err != nil || eRes.StatusCode != 200 || eRes.Body != "edge-ok" {
			t.Fatalf("edgegrid failed: err=%v res=%+v", err, eRes)
		}
		if !strings.Contains(eRes.Verbose, "signature=********") {
			t.Fatalf("edgegrid signature not masked:\n%s", eRes.Verbose)
		}
	})
}

func extractQuotedParam(hdr, key string) string {
	marker := key + `="`
	idx := strings.Index(hdr, marker)
	if idx < 0 {
		return ""
	}
	rest := hdr[idx+len(marker):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

func extractUnquotedOrQuotedParam(hdr, key string) string {
	if v := extractQuotedParam(hdr, key); v != "" {
		return v
	}
	marker := key + "="
	idx := strings.Index(hdr, marker)
	if idx < 0 {
		return ""
	}
	rest := hdr[idx+len(marker):]
	if comma := strings.IndexByte(rest, ','); comma >= 0 {
		rest = rest[:comma]
	}
	return strings.TrimSpace(rest)
}

var _ = auth.NeedsChallenge

func TestExecuteDigestChallengeWithoutQop(t *testing.T) {
	const (
		wantUser = "alice"
		wantPass = "pw-noqop"
		realm    = "legacy"
		nonce    = "n-legacy"
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHdr := r.Header.Get("Authorization")
		if authHdr == "" {
			// qop を省略したレガシーチャレンジ
			w.Header().Set("WWW-Authenticate", `Digest realm="`+realm+`", nonce="`+nonce+`", algorithm=MD5`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.Contains(authHdr, "qop=") || strings.Contains(authHdr, "nc=") {
			t.Errorf("unexpected qop/nc in legacy digest response: %s", authHdr)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		md5Hex := func(s string) string {
			h := md5.Sum([]byte(s))
			return hex.EncodeToString(h[:])
		}
		ha1 := md5Hex(wantUser + ":" + realm + ":" + wantPass)
		ha2 := md5Hex(r.Method + ":" + r.URL.RequestURI())
		wantResp := md5Hex(ha1 + ":" + nonce + ":" + ha2)
		if extractQuotedParam(authHdr, "response") != wantResp {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("legacy-ok"))
	}))
	defer srv.Close()

	tomlText := `
[[request]]
method = "GET"
url = "` + srv.URL + `/legacy"

[request.auth]
type = "digest"
username = "` + wantUser + `"
password = "` + wantPass + `"
qop = "auth"
`
	res, err := Execute(tomlText, Options{Index: 0})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.StatusCode != 200 || res.Body != "legacy-ok" {
		t.Fatalf("expected 200 legacy-ok, got %d %q", res.StatusCode, res.Body)
	}
}

func TestExecuteEdgeGridBaseURIAndOAuth2Insecure(t *testing.T) {
	t.Run("edgegrid relative URL resolved against baseUri", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RequestURI() != "/edge/ping?ok=1" || !strings.HasPrefix(r.Header.Get("Authorization"), "EG1-HMAC-SHA256 ") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte("edge-rel-ok"))
		}))
		defer srv.Close()

		tomlText := `
[[request]]
method = "GET"
url = "/edge/ping?ok=1"

[request.auth]
type = "edgegrid"
baseUri = "` + srv.URL + `"
accessToken = "at1"
clientToken = "ct1"
clientSecret = "cs1"
`
		res, err := Execute(tomlText, Options{Index: 0})
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if res.StatusCode != 200 || res.Body != "edge-rel-ok" {
			t.Fatalf("unexpected response: %+v", res)
		}
		if res.Request.URL != srv.URL+"/edge/ping?ok=1" {
			t.Fatalf("expected resolved URL in RequestSummary, got %q", res.Request.URL)
		}
	})

	t.Run("oauth2 token fetch inherits Insecure option", func(t *testing.T) {
		tokenSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "tls-exec-token",
				"token_type":   "Bearer",
				"expires_in":   60,
			})
		}))
		defer tokenSrv.Close()

		apiSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer tls-exec-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte("tls-ok"))
		}))
		defer apiSrv.Close()

		tomlText := `
[[request]]
method = "GET"
url = "` + apiSrv.URL + `/secure"

[request.auth]
type = "oauth2"
grant_type = "client_credentials"
accessTokenUrl = "` + tokenSrv.URL + `"
clientId = "tls-cid"
clientSecret = "tls-cs"
`
		res, err := Execute(tomlText, Options{Index: 0, Insecure: true})
		if err != nil {
			t.Fatalf("Execute with Insecure=true failed: %v", err)
		}
		if res.StatusCode != 200 || res.Body != "tls-ok" {
			t.Fatalf("unexpected response: %+v", res)
		}
	})
}

func TestExecuteRedirectsAuthHandling(t *testing.T) {
	t.Run("cross-origin redirect strips AWSv4 companion headers and custom apikey", func(t *testing.T) {
		var leaked []string
		targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, name := range []string{"Authorization", "X-Amz-Security-Token", "X-Amz-Date", "X-Amz-Content-Sha256", "X-Api-Key"} {
				if v := r.Header.Get(name); v != "" {
					leaked = append(leaked, name+"="+v)
				}
			}
			_, _ = w.Write([]byte("target-ok"))
		}))
		defer targetSrv.Close()

		redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, targetSrv.URL+"/dest", http.StatusFound)
		}))
		defer redirSrv.Close()

		awsTOML := `
[[request]]
method = "GET"
url = "` + redirSrv.URL + `/start"

[request.auth]
type = "awsv4"
accessKey = "AKID1"
secretKey = "SEC1"
region = "us-east-1"
service = "s3"
sessionToken = "sess-1"
`
		res, err := Execute(awsTOML, Options{Index: 0})
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("awsv4 cross-origin execute failed: err=%v res=%+v", err, res)
		}
		if len(leaked) > 0 {
			t.Fatalf("auth headers leaked on cross-origin redirect: %v", leaked)
		}

		leaked = nil
		apiKeyTOML := `
[[request]]
method = "GET"
url = "` + redirSrv.URL + `/start"

[request.auth]
type = "apikey"
key = "X-Api-Key"
value = "secret-api-key"
in = "header"
`
		res2, err := Execute(apiKeyTOML, Options{Index: 0})
		if err != nil || res2.StatusCode != 200 {
			t.Fatalf("apikey cross-origin execute failed: err=%v res=%+v", err, res2)
		}
		if len(leaked) > 0 {
			t.Fatalf("apikey header leaked on cross-origin redirect: %v", leaked)
		}
	})

	t.Run("same-origin redirect re-signs AWSv4 header (307 POST and 302 GET) and query mode", func(t *testing.T) {
		const (
			ak     = "AKIDREDIR"
			sk     = "SECRETREDIR"
			region = "us-east-1"
			svc    = "execute-api"
		)
		hmacSum := func(key []byte, data string) []byte {
			m := hmac.New(sha256.New, key)
			_, _ = m.Write([]byte(data))
			return m.Sum(nil)
		}
		verifyAWSv4Header := func(r *http.Request, body []byte) bool {
			authHdr := r.Header.Get("Authorization")
			amzDate := r.Header.Get("X-Amz-Date")
			if authHdr == "" || len(amzDate) < 8 {
				return false
			}
			dateStamp := amzDate[:8]
			scope := dateStamp + "/" + region + "/" + svc + "/aws4_request"
			// SignedHeaders を抽出
			shStart := strings.Index(authHdr, "SignedHeaders=")
			sigStart := strings.Index(authHdr, ", Signature=")
			if shStart < 0 || sigStart < 0 {
				return false
			}
			signedHeaders := authHdr[shStart+len("SignedHeaders=") : sigStart]
			gotSig := authHdr[sigStart+len(", Signature="):]

			var ch strings.Builder
			for _, hName := range strings.Split(signedHeaders, ";") {
				var val string
				if hName == "host" {
					val = r.Host
				} else {
					val = strings.Join(r.Header.Values(hName), ",")
				}
				ch.WriteString(hName + ":" + strings.Join(strings.Fields(val), " ") + "\n")
			}

			bodySum := sha256.Sum256(body)
			payloadHash := hex.EncodeToString(bodySum[:])
			canonReq := strings.Join([]string{
				r.Method,
				r.URL.EscapedPath(),
				"",
				ch.String(),
				signedHeaders,
				payloadHash,
			}, "\n")
			crSum := sha256.Sum256([]byte(canonReq))
			sts := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(crSum[:])
			kDate := hmacSum([]byte("AWS4"+sk), dateStamp)
			kReg := hmacSum(kDate, region)
			kSvc := hmacSum(kReg, svc)
			kSign := hmacSum(kSvc, "aws4_request")
			wantSig := hex.EncodeToString(hmacSum(kSign, sts))
			return gotSig == wantSig
		}

		var step1Sig, step2Sig string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if !verifyAWSv4Header(r, body) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte("bad-sig-on-" + r.URL.Path))
				return
			}
			switch r.URL.Path {
			case "/step1":
				step1Sig = r.Header.Get("Authorization")
				http.Redirect(w, r, "/step2", http.StatusTemporaryRedirect)
			case "/step2":
				step2Sig = r.Header.Get("Authorization")
				http.Redirect(w, r, "/step3", http.StatusFound)
			case "/step3":
				if r.Method != http.MethodGet || len(body) != 0 {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_, _ = w.Write([]byte("resigned-ok"))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		tomlText := `
[[request]]
method = "POST"
url = "` + srv.URL + `/step1"
body_type = "json"
body = '{"k":"v"}'

[request.auth]
type = "awsv4"
accessKey = "` + ak + `"
secretKey = "` + sk + `"
region = "` + region + `"
service = "` + svc + `"
`
		res, err := Execute(tomlText, Options{Index: 0})
		if err != nil {
			t.Fatalf("Execute same-origin redirect failed: %v", err)
		}
		if res.StatusCode != 200 || res.Body != "resigned-ok" {
			t.Fatalf("expected 200 resigned-ok, got %d %q (verbose:\n%s)", res.StatusCode, res.Body, res.Verbose)
		}
		if step1Sig == "" || step2Sig == "" || step1Sig == step2Sig {
			t.Fatalf("expected different re-signed Authorization per hop: step1=%q step2=%q", step1Sig, step2Sig)
		}

		// query モードの同一オリジンリダイレクト再署名も確認
		var qSig1, qSig2 string
		qSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/q1" {
				qSig1 = r.URL.Query().Get("X-Amz-Signature")
				http.Redirect(w, r, "/q2", http.StatusFound)
				return
			}
			if r.URL.Path == "/q2" {
				qSig2 = r.URL.Query().Get("X-Amz-Signature")
				if qSig2 == "" || qSig2 == qSig1 {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				_, _ = w.Write([]byte("q-resigned-ok"))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer qSrv.Close()

		qTOML := `
[[request]]
method = "GET"
url = "` + qSrv.URL + `/q1"

[request.auth]
type = "awsv4"
accessKey = "` + ak + `"
secretKey = "` + sk + `"
region = "` + region + `"
service = "` + svc + `"
addAuthDataToQuery = true
`
		qRes, err := Execute(qTOML, Options{Index: 0})
		if err != nil || qRes.StatusCode != 200 || qRes.Body != "q-resigned-ok" {
			t.Fatalf("query mode same-origin redirect failed: err=%v res=%+v", err, qRes)
		}
	})
}

func TestExecuteMasksURLEscapedSecretQueryValues(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("access_token") != "session+/= token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, "env.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Test",
  "values": [
    { "key": "q_sec", "value": "session+/= token", "type": "secret" }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[[request]]
method = "GET"
url = "` + srv.URL + `/me"

[request.auth]
type = "oauth2"
accessToken = "{{q_sec}}"
addTokenTo = "query"
`
	res, err := Execute(tomlText, Options{Index: 0, EnvPath: envPath})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("expected 200, got %d", res.StatusCode)
	}
	escaped := url.QueryEscape("session+/= token")
	if strings.Contains(res.Request.URL, escaped) || strings.Contains(res.Verbose, escaped) {
		t.Fatalf("URL-escaped secret %q leaked: url=%s\nverbose=\n%s", escaped, res.Request.URL, res.Verbose)
	}
	if !strings.Contains(res.Request.URL, "access_token=********") {
		t.Fatalf("expected masked access_token in RequestSummary.URL: %s", res.Request.URL)
	}
}
