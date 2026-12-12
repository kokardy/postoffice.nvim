package httpexec

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestProtocolProfileBehaviorFollowRedirectsFalse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/end", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("final"))
	}))
	defer srv.Close()

	tomlText := `
[[request]]
method = "GET"
url = "` + srv.URL + `/start"

[request.protocol_profile_behavior]
follow_redirects = false
`
	res, err := Execute(tomlText, Options{Index: 0})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 when follow_redirects=false, got %d", res.StatusCode)
	}
}

func TestProtocolProfileBehaviorMaxRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/r1":
			http.Redirect(w, r, "/r2", http.StatusFound)
		case "/r2":
			http.Redirect(w, r, "/r3", http.StatusFound)
		case "/r3":
			_, _ = w.Write([]byte("ok-r3"))
		}
	}))
	defer srv.Close()

	// max_redirects = 2 なら 2回リダイレクトして /r3 に到達できる
	tomlOK := `
[[request]]
method = "GET"
url = "` + srv.URL + `/r1"

[request.protocol_profile_behavior]
max_redirects = 2
`
	res, err := Execute(tomlOK, Options{Index: 0})
	if err != nil {
		t.Fatalf("expected success with max_redirects=2, got: %v", err)
	}
	if res.StatusCode != 200 || res.Body != "ok-r3" {
		t.Fatalf("unexpected response: %d %q", res.StatusCode, res.Body)
	}

	// max_redirects = 1 なら 2回目のリダイレクトで上限エラーになる
	tomlFail := `
[[request]]
method = "GET"
url = "` + srv.URL + `/r1"

[request.protocol_profile_behavior]
max_redirects = 1
`
	if _, err := Execute(tomlFail, Options{Index: 0}); err == nil {
		t.Fatal("expected max_redirects=1 error, got nil")
	}
}

func TestProtocolProfileBehaviorFollowOriginalHttpMethod(t *testing.T) {
	var seenMethods []string
	var seenBodies []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seenMethods = append(seenMethods, r.Method)
		seenBodies = append(seenBodies, string(b))
		if r.URL.Path == "/submit" {
			http.Redirect(w, r, "/target", http.StatusFound) // 302
			return
		}
		_, _ = w.Write([]byte("method=" + r.Method + ",body=" + string(b)))
	}))
	defer srv.Close()

	// デフォルトでは 302 で POST -> GET に変換される
	seenMethods = nil
	seenBodies = nil
	tomlDefault := `
[[request]]
method = "POST"
url = "` + srv.URL + `/submit"
body_type = "json"
body = '{"k":"v"}'
`
	resDefault, err := Execute(tomlDefault, Options{Index: 0})
	if err != nil {
		t.Fatalf("default Execute failed: %v", err)
	}
	if resDefault.Body != "method=GET,body=" {
		t.Fatalf("expected POST->GET on 302 by default, got %q", resDefault.Body)
	}

	// follow_original_http_method = true では POST とボディを保持してリダイレクト先へ再送する
	seenMethods = nil
	seenBodies = nil
	tomlPreserve := `
[[request]]
method = "POST"
url = "` + srv.URL + `/submit"
body_type = "json"
body = '{"k":"v"}'

[request.protocol_profile_behavior]
follow_original_http_method = true
`
	resPreserve, err := Execute(tomlPreserve, Options{Index: 0})
	if err != nil {
		t.Fatalf("follow_original_http_method Execute failed: %v", err)
	}
	if resPreserve.Body != `method=POST,body={"k":"v"}` {
		t.Fatalf("expected preserved POST and body on 302, got %q (methods=%v, bodies=%v)", resPreserve.Body, seenMethods, seenBodies)
	}
}

func TestProtocolProfileBehaviorFollowAuthorizationHeader(t *testing.T) {
	var targetAuth string
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte("auth=" + targetAuth))
	}))
	defer targetSrv.Close()

	// 別ホスト名 (localhost vs 127.0.0.1) にリダイレクトさせてクロスドメイン相当にする
	targetURL, err := url.Parse(targetSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	crossHostURL := "http://localhost:" + targetURL.Port() + "/dest"

	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, crossHostURL, http.StatusFound)
	}))
	defer originSrv.Close()

	// デフォルトではクロスホストリダイレクト時に Authorization が除去される
	targetAuth = ""
	tomlDefault := `
[[request]]
method = "GET"
url = "` + originSrv.URL + `/start"

[request.auth]
type = "bearer"
token = "cross-domain-tok"
`
	resDefault, err := Execute(tomlDefault, Options{Index: 0})
	if err != nil {
		t.Fatalf("default cross-host Execute failed: %v", err)
	}
	if resDefault.Body != "auth=" {
		t.Fatalf("expected Authorization stripped by default on cross-host redirect, got %q", resDefault.Body)
	}

	// follow_authorization_header = true ではクロスホストでも Authorization が保持される
	targetAuth = ""
	tomlFollowAuth := `
[[request]]
method = "GET"
url = "` + originSrv.URL + `/start"

[request.auth]
type = "bearer"
token = "cross-domain-tok"

[request.protocol_profile_behavior]
follow_authorization_header = true
`
	resFollow, err := Execute(tomlFollowAuth, Options{Index: 0})
	if err != nil {
		t.Fatalf("follow_authorization_header Execute failed: %v", err)
	}
	if resFollow.Body != "auth=Bearer cross-domain-tok" {
		t.Fatalf("expected Authorization preserved on cross-host redirect, got %q", resFollow.Body)
	}
}

func TestProtocolProfileBehaviorDisableBodyPruning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_, _ = w.Write([]byte("len=" + string(rune('0'+len(b))) + ":" + string(b)))
	}))
	defer srv.Close()

	// GET で disable_body_pruning 未設定ならボディは除外され警告が出る
	tomlPruned := `
[[request]]
method = "GET"
url = "` + srv.URL + `/search"
body_type = "json"
body = '{"q":"go"}'
`
	resPruned, err := Execute(tomlPruned, Options{Index: 0})
	if err != nil {
		t.Fatalf("Execute pruned failed: %v", err)
	}
	if !strings.HasSuffix(resPruned.Body, ":") {
		t.Fatalf("expected pruned empty body on GET, got %q", resPruned.Body)
	}
	if len(resPruned.Warnings) == 0 {
		t.Fatal("expected warning when GET body is pruned")
	}

	// disable_body_pruning = true なら GET でもボディが送信される
	tomlEnabled := `
[[request]]
method = "GET"
url = "` + srv.URL + `/search"
body_type = "json"
body = '{"q":"go"}'

[request.protocol_profile_behavior]
disable_body_pruning = true
`
	resEnabled, err := Execute(tomlEnabled, Options{Index: 0})
	if err != nil {
		t.Fatalf("Execute with disable_body_pruning=true failed: %v", err)
	}
	if !strings.Contains(resEnabled.Body, `{"q":"go"}`) {
		t.Fatalf("expected GET body sent when disable_body_pruning=true, got %q", resEnabled.Body)
	}
	if len(resEnabled.Warnings) != 0 {
		t.Fatalf("expected no pruning warning, got %v", resEnabled.Warnings)
	}
}

func TestProtocolProfileBehaviorDisabledSystemHeadersAndInheritance(t *testing.T) {
	var gotUA string
	var hasUA bool
	var gotAE string
	var hasAE bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hasUA = r.Header["User-Agent"]
		gotUA = r.Header.Get("User-Agent")
		_, hasAE = r.Header["Accept-Encoding"]
		gotAE = r.Header.Get("Accept-Encoding")
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	// Collection -> Folder(outer->inner) -> Request のマージおよび disabled_system_headers のキー単位上書き検証
	tomlText := `
[collection]
name = "Inherit"

[collection.protocol_profile_behavior]
follow_redirects = false

[collection.protocol_profile_behavior.disabled_system_headers]
user-agent = true
accept-encoding = true

[[folder]]
path = "Outer"

[folder.protocol_profile_behavior]
follow_redirects = true

[[folder]]
path = "Outer/Inner"

[folder.protocol_profile_behavior.disabled_system_headers]
User-Agent = false

[[request]]
folder = "Outer/Inner"
method = "GET"
url = "` + srv.URL + `/hdr"
`
	res, err := Execute(tomlText, Options{Index: 0})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("expected 200, got %d", res.StatusCode)
	}
	// Outer/Inner で User-Agent = false により再有効化 -> Go のデフォルト User-Agent が送られる
	if !hasUA || gotUA == "" {
		t.Fatalf("expected User-Agent re-enabled by inner folder, got has=%v val=%q", hasUA, gotUA)
	}
	// Accept-Encoding = true が継承され送信されない
	if hasAE || gotAE != "" {
		t.Fatalf("expected Accept-Encoding suppressed, got has=%v val=%q", hasAE, gotAE)
	}

	// Request レベルで user-agent = true を指定すれば User-Agent も抑止される
	tomlSuppressBoth := `
[[request]]
method = "GET"
url = "` + srv.URL + `/hdr"

[request.protocol_profile_behavior.disabled_system_headers]
user-agent = true
accept-encoding = true
`
	if _, err := Execute(tomlSuppressBoth, Options{Index: 0}); err != nil {
		t.Fatalf("Execute suppress both failed: %v", err)
	}
	if hasUA || gotUA != "" {
		t.Fatalf("expected User-Agent suppressed, got has=%v val=%q", hasUA, gotUA)
	}
	if hasAE || gotAE != "" {
		t.Fatalf("expected Accept-Encoding suppressed, got has=%v val=%q", hasAE, gotAE)
	}
}

func TestProtocolProfileBehaviorStrictSSLFalse(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("tls-ok"))
	}))
	defer srv.Close()

	// strict_ssl 未指定かつ Options.Insecure=false の場合は自己署名証明書でエラー
	tomlStrict := `
[[request]]
method = "GET"
url = "` + srv.URL + `"
`
	if _, err := Execute(tomlStrict, Options{Index: 0, Insecure: false}); err == nil {
		t.Fatal("expected TLS verification error when strict_ssl is default and Insecure=false")
	}

	// strict_ssl = false でも AllowCollectionInsecure=false (デフォルト) なら検証が維持され、エラーにヒントが含まれる
	tomlRelaxed := `
[[request]]
method = "GET"
url = "` + srv.URL + `"

[request.protocol_profile_behavior]
strict_ssl = false
`
	if _, err := Execute(tomlRelaxed, Options{Index: 0, Insecure: false}); err == nil {
		t.Fatal("expected TLS verification error when strict_ssl=false and AllowCollectionInsecure=false")
	} else if !strings.Contains(err.Error(), "allow_collection_insecure") {
		t.Fatalf("expected allow_collection_insecure hint in TLS error, got: %v", err)
	}

	// 平文 HTTP かつ strict_ssl = false, AllowCollectionInsecure=false の場合は成功し Warnings に警告が入る
	plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("plain-ok"))
	}))
	defer plainSrv.Close()
	tomlPlainWarn := `
[[request]]
method = "GET"
url = "` + plainSrv.URL + `"

[request.protocol_profile_behavior]
strict_ssl = false
`
	resPlain, err := Execute(tomlPlainWarn, Options{Index: 0, Insecure: false})
	if err != nil {
		t.Fatalf("expected plain HTTP success with strict_ssl=false, got: %v", err)
	}
	if len(resPlain.Warnings) != 1 || !strings.Contains(resPlain.Warnings[0], "allow_collection_insecure") {
		t.Fatalf("expected single allow_collection_insecure warning, got: %v", resPlain.Warnings)
	}

	// AllowCollectionInsecure=true を明示した場合は strict_ssl=false が適用され警告が出る
	res, err := Execute(tomlRelaxed, Options{Index: 0, Insecure: false, AllowCollectionInsecure: true})
	if err != nil {
		t.Fatalf("expected success with strict_ssl=false and AllowCollectionInsecure=true, got: %v", err)
	}
	if res.StatusCode != 200 || res.Body != "tls-ok" {
		t.Fatalf("unexpected TLS response: %d %q", res.StatusCode, res.Body)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "strict_ssl = false") {
		t.Fatalf("expected single strict_ssl disabled warning, got: %v", res.Warnings)
	}

	// Options.Insecure=true 時はグローバル設定が優先され strict_ssl 警告は出ない
	resGlobal, err := Execute(tomlRelaxed, Options{Index: 0, Insecure: true})
	if err != nil {
		t.Fatalf("expected success with Insecure=true, got: %v", err)
	}
	if len(resGlobal.Warnings) != 0 {
		t.Fatalf("expected no strict_ssl warnings when Insecure=true, got: %v", resGlobal.Warnings)
	}
}

func TestProtocolProfileBehaviorRedirectSecurityAndResign(t *testing.T) {
	t.Run("bounce A->evil->A and cross-port strip Authorization and Cookie", func(t *testing.T) {
		var srvA *httptest.Server
		var evilAuth, evilCookie, finalAuth, finalCookie string

		evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			evilAuth = r.Header.Get("Authorization")
			evilCookie = r.Header.Get("Cookie")
			http.Redirect(w, r, srvA.URL+"/final", http.StatusTemporaryRedirect)
		}))
		defer evilSrv.Close()

		srvA = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/start" {
				http.Redirect(w, r, evilSrv.URL+"/bounce", http.StatusTemporaryRedirect)
				return
			}
			finalAuth = r.Header.Get("Authorization")
			finalCookie = r.Header.Get("Cookie")
			_, _ = w.Write([]byte("done"))
		}))
		defer srvA.Close()

		for _, origMethod := range []bool{false, true} {
			evilAuth, evilCookie, finalAuth, finalCookie = "", "", "", ""
			tomlText := `
[[request]]
method = "POST"
url = "` + srvA.URL + `/start"

[[request.headers]]
key = "Authorization"
value = "Bearer top-secret"

[[request.headers]]
key = "Cookie"
value = "sid=secret-cookie"

[request.protocol_profile_behavior]
follow_authorization_header = false
follow_original_http_method = ` + map[bool]string{true: "true", false: "false"}[origMethod] + `
`
			res, err := Execute(tomlText, Options{Index: 0, AllowCollectionInsecure: true})
			if err != nil {
				t.Fatalf("origMethod=%v Execute failed: %v", origMethod, err)
			}
			if res.Body != "done" {
				t.Fatalf("expected done, got %q", res.Body)
			}
			if evilAuth != "" || evilCookie != "" {
				t.Fatalf("origMethod=%v leaked creds to evil: auth=%q cookie=%q", origMethod, evilAuth, evilCookie)
			}
			if finalAuth != "" || finalCookie != "" {
				t.Fatalf("origMethod=%v re-attached creds on bounce back to A: auth=%q cookie=%q", origMethod, finalAuth, finalCookie)
			}
		}
	})

	t.Run("HTTPS to HTTP downgrade strips Authorization even with follow_authorization_header=true", func(t *testing.T) {
		var plainAuth string
		plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			plainAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte("downgraded"))
		}))
		defer plainSrv.Close()

		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, plainSrv.URL+"/land", http.StatusFound)
		}))
		defer tlsSrv.Close()

		for _, origMethod := range []bool{false, true} {
			plainAuth = ""
			tomlText := `
[[request]]
method = "GET"
url = "` + tlsSrv.URL + `/start"

[[request.headers]]
key = "Authorization"
value = "Bearer tls-secret"

[request.protocol_profile_behavior]
strict_ssl = false
follow_authorization_header = true
follow_original_http_method = ` + map[bool]string{true: "true", false: "false"}[origMethod] + `
`
			res, err := Execute(tomlText, Options{Index: 0, AllowCollectionInsecure: true})
			if err != nil {
				t.Fatalf("origMethod=%v downgrade Execute failed: %v", origMethod, err)
			}
			if res.Body != "downgraded" {
				t.Fatalf("expected downgraded, got %q", res.Body)
			}
			if plainAuth != "" {
				t.Fatalf("origMethod=%v leaked Authorization on HTTPS->HTTP downgrade: %q", origMethod, plainAuth)
			}
		}
	})

	t.Run("follow_original_http_method resigns same-origin AWSv4 and strips on cross-origin", func(t *testing.T) {
		var crossAuth, crossSecTok, sameAuth, sameMethod string
		otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			crossAuth = r.Header.Get("Authorization")
			crossSecTok = r.Header.Get("X-Amz-Security-Token")
			_, _ = w.Write([]byte("other"))
		}))
		defer otherSrv.Close()

		mainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/start":
				http.Redirect(w, r, "/signed-hop", http.StatusFound)
			case "/signed-hop":
				sameAuth = r.Header.Get("Authorization")
				sameMethod = r.Method
				http.Redirect(w, r, otherSrv.URL+"/ext", http.StatusTemporaryRedirect)
			}
		}))
		defer mainSrv.Close()

		tomlText := `
[[request]]
method = "POST"
url = "` + mainSrv.URL + `/start"

[request.protocol_profile_behavior]
follow_original_http_method = true

[request.auth]
type = "awsv4"
accessKey = "AKIAEXAMPLE"
secretKey = "secretkeyexample"
sessionToken = "sess-token"
region = "us-east-1"
service = "execute-api"

[request.body]
mode = "raw"
raw = "{\"x\":1}"
`
		res, err := Execute(tomlText, Options{Index: 0})
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if res.Body != "other" {
			t.Fatalf("expected other, got %q", res.Body)
		}
		if sameMethod != "POST" || !strings.HasPrefix(sameAuth, "AWS4-HMAC-SHA256") {
			t.Fatalf("expected POST and AWS4 auth on same-origin hop, got method=%q auth=%q", sameMethod, sameAuth)
		}
		if crossAuth != "" || crossSecTok != "" {
			t.Fatalf("leaked AWS creds cross-origin: auth=%q sec=%q", crossAuth, crossSecTok)
		}
	})

	t.Run("malformed Location with follow_original_http_method errors", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "http://[::1")
			w.WriteHeader(http.StatusFound)
		}))
		defer srv.Close()

		tomlText := `
[[request]]
method = "POST"
url = "` + srv.URL + `"

[request.protocol_profile_behavior]
follow_original_http_method = true
`
		if _, err := Execute(tomlText, Options{Index: 0}); err == nil {
			t.Fatal("expected error on malformed Location header")
		}
	})
}

func TestProtocolProfileBehaviorMaxRedirectsZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/next", http.StatusFound)
	}))
	defer srv.Close()

	for _, origMethod := range []bool{false, true} {
		tomlText := `
[[request]]
method = "GET"
url = "` + srv.URL + `/start"

[request.protocol_profile_behavior]
max_redirects = 0
follow_original_http_method = ` + map[bool]string{true: "true", false: "false"}[origMethod] + `
`
		if _, err := Execute(tomlText, Options{Index: 0}); err == nil {
			t.Fatalf("origMethod=%v expected max_redirects=0 to error on redirect", origMethod)
		}
	}
}

func TestProtocolProfileBehaviorDisabledCTAndWarningsAndStrictSSLOAuth2(t *testing.T) {
	t.Run("disabled Content-Type suppressed in request and AWSv4 SignedHeaders", func(t *testing.T) {
		var hasCT bool
		var gotAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, hasCT = r.Header["Content-Type"]
			gotAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte("ok"))
		}))
		defer srv.Close()

		tomlText := `
[[request]]
method = "POST"
url = "` + srv.URL + `"

[request.protocol_profile_behavior.disabled_system_headers]
Content-Type = true

[request.auth]
type = "awsv4"
accessKey = "AKIAEXAMPLE"
secretKey = "secret"
region = "us-east-1"
service = "s3"

[request.body]
mode = "urlencoded"

[request.body.fields]
a = "1"
`
		if _, err := Execute(tomlText, Options{Index: 0}); err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if hasCT {
			t.Fatal("expected Content-Type suppressed on wire")
		}
		if strings.Contains(gotAuth, "content-type") {
			t.Fatalf("expected content-type excluded from SignedHeaders when disabled, got %q", gotAuth)
		}
	})

	t.Run("strict_ssl=false applies to OAuth2 token endpoint and prerequest method change keeps pruning warning", func(t *testing.T) {
		oauthSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token" {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "oauth-tok-1",
					"token_type":   "Bearer",
				})
				return
			}
			bodyBytes, _ := io.ReadAll(r.Body)
			if len(bodyBytes) != 0 {
				t.Fatalf("expected body pruned after prerequest changed method to GET, got %q", string(bodyBytes))
			}
			if r.Header.Get("Authorization") != "Bearer oauth-tok-1" {
				t.Fatalf("unexpected Authorization header: %q", r.Header.Get("Authorization"))
			}
			_, _ = w.Write([]byte("oauth-ok"))
		}))
		defer oauthSrv.Close()

		tomlText := `
[[request]]
method = "POST"
url = "` + oauthSrv.URL + `/resource"

[request.protocol_profile_behavior]
strict_ssl = false

[request.auth]
type = "oauth2"
grant_type = "client_credentials"
accessTokenUrl = "` + oauthSrv.URL + `/token"
clientId = "cid"
clientSecret = "csec"

[request.body]
mode = "raw"
raw = "should-be-pruned"

[request.scripts]
prerequest = '''
pm.request.method = " get ";
'''
`
		// AllowCollectionInsecure=false (デフォルト) では OAuth2 トークン取得時も TLS 検証が維持される
		if _, err := Execute(tomlText, Options{Index: 0, Insecure: false}); err == nil {
			t.Fatal("expected OAuth2 TLS error when AllowCollectionInsecure=false")
		} else if !strings.Contains(err.Error(), "allow_collection_insecure") {
			t.Fatalf("expected allow_collection_insecure hint in OAuth2 TLS error, got: %v", err)
		}

		res, err := Execute(tomlText, Options{Index: 0, Insecure: false, AllowCollectionInsecure: true})
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if res.Body != "oauth-ok" {
			t.Fatalf("expected oauth-ok, got %q", res.Body)
		}
		foundPruningWarn := false
		foundStrictSSLWarn := false
		for _, w := range res.Warnings {
			if strings.Contains(w, "disable_body_pruning") {
				foundPruningWarn = true
			}
			if strings.Contains(w, "strict_ssl = false") {
				foundStrictSSLWarn = true
			}
		}
		if !foundPruningWarn {
			t.Fatalf("expected body pruning warning preserved in RunResult.Warnings, got %v", res.Warnings)
		}
		if !foundStrictSSLWarn {
			t.Fatalf("expected strict_ssl warning in RunResult.Warnings, got %v", res.Warnings)
		}
	})
}
