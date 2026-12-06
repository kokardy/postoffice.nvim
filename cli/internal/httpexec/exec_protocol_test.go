package httpexec

import (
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

	// strict_ssl = false なら Options.Insecure=false でも成功する
	tomlRelaxed := `
[[request]]
method = "GET"
url = "` + srv.URL + `"

[request.protocol_profile_behavior]
strict_ssl = false
`
	res, err := Execute(tomlRelaxed, Options{Index: 0, Insecure: false})
	if err != nil {
		t.Fatalf("expected success with strict_ssl=false, got: %v", err)
	}
	if res.StatusCode != 200 || res.Body != "tls-ok" {
		t.Fatalf("unexpected TLS response: %d %q", res.StatusCode, res.Body)
	}
}
