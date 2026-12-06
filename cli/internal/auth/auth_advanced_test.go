package auth

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

func newAdvancedTestResolver() *vars.Resolver {
	env := &postman.Environment{
		Values: []postman.EnvVar{
			{Key: "sec_tok", Value: "tok-secret-123", Type: "secret", Enabled: true},
			{Key: "sec_client_secret", Value: "cs-secret-456", Type: "secret", Enabled: true},
			{Key: "sec_aws_secret", Value: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", Type: "secret", Enabled: true},
			{Key: "sec_aws_session", Value: "session-tok-xyz", Type: "secret", Enabled: true},
			{Key: "sec_oauth_cs", Value: "kAcSOqF21Fu85e7zjz7ZN2U4ZRhfV3WpwPAoE3Z7kBw", Type: "secret", Enabled: true},
			{Key: "sec_oauth_ts", Value: "LswwdoUaIvS8ltyTt5jkRh4J50vUPVVHtR2YPi5kE", Type: "secret", Enabled: true},
			{Key: "sec_pass", Value: "Circle Of Life", Type: "secret", Enabled: true},
			{Key: "sec_hawk_key", Value: "werxhqb98rpaxn39848xrunpaw3489ruxnpa98w4rxn", Type: "secret", Enabled: true},
			{Key: "sec_edge_secret", Value: "edge-secret-key-999", Type: "secret", Enabled: true},
		},
	}
	return vars.NewResolver(nil, nil, nil, env)
}

func TestAppliedAllHelpers(t *testing.T) {
	a := &Applied{
		HeaderKey:   "Authorization",
		HeaderValue: "Bearer abc",
		Headers: []HeaderKV{
			{Key: "X-Amz-Date", Value: "20260101T000000Z"},
			{Key: "Authorization", Value: "Bearer abc"},
		},
		QueryKey:   "token",
		QueryValue: "xyz",
		QueryParams: []QueryKV{
			{Key: "extra", Value: "1"},
			{Key: "token", Value: "xyz"},
		},
	}

	hdrs := a.AllHeaders()
	if len(hdrs) != 2 {
		t.Fatalf("expected 2 deduplicated headers, got %+v", hdrs)
	}
	qs := a.AllQueryParams()
	if len(qs) != 2 {
		t.Fatalf("expected 2 deduplicated queries, got %+v", qs)
	}

	var nilApplied *Applied
	if nilApplied.AllHeaders() != nil || nilApplied.AllQueryParams() != nil {
		t.Fatal("expected nil slices for nil Applied")
	}
}

func TestApplyOAuth2(t *testing.T) {
	t.Run("accessToken in header with secret masking", func(t *testing.T) {
		r := newAdvancedTestResolver()
		applied, err := Apply(&Config{
			Type: "oauth2",
			Params: map[string]string{
				"accessToken":  "{{sec_tok}}",
				"headerPrefix": "Token",
			},
		}, r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if applied == nil || applied.HeaderKey != "Authorization" || applied.HeaderValue != "Token tok-secret-123" {
			t.Fatalf("unexpected applied: %+v", applied)
		}
		if masked := r.Mask(applied.HeaderValue); masked != "Token ********" {
			t.Fatalf("expected masked token, got %q", masked)
		}
	})

	t.Run("accessToken in query", func(t *testing.T) {
		r := newAdvancedTestResolver()
		applied, err := Apply(&Config{
			Type: "oauth2",
			Params: map[string]string{
				"accessToken":   "{{sec_tok}}",
				"addTokenTo":    "query",
				"queryParamKey": "auth_token",
			},
		}, r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if applied == nil || applied.QueryKey != "auth_token" || applied.QueryValue != "tok-secret-123" {
			t.Fatalf("unexpected applied: %+v", applied)
		}
		if masked := r.Mask(applied.QueryValue); masked != "********" {
			t.Fatalf("expected masked query value, got %q", masked)
		}
	})

	t.Run("client_credentials header auth and caching", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			cid, cs, ok := r.BasicAuth()
			if !ok || cid != "my-client" || cs != "cs-secret-456" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = r.ParseForm()
			if r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("scope") != "read" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "cc-issued-token-789",
				"token_type":   "bearer",
				"expires_in":   60,
			})
		}))
		defer srv.Close()

		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		cfg := &Config{
			Type: "oauth2",
			Params: map[string]string{
				"grant_type":     "client_credentials",
				"accessTokenUrl": srv.URL,
				"clientId":       "my-client",
				"clientSecret":   "{{sec_client_secret}}",
				"scope":          "read",
			},
		}

		r1 := newAdvancedTestResolver()
		applied1, err := ApplyWithContext(cfg, r1, RequestContext{Now: func() time.Time { return now }})
		if err != nil {
			t.Fatalf("first ApplyWithContext failed: %v", err)
		}
		if applied1 == nil || applied1.HeaderValue != "Bearer cc-issued-token-789" {
			t.Fatalf("unexpected applied1: %+v", applied1)
		}
		if masked := r1.Mask(applied1.HeaderValue); masked != "Bearer ********" {
			t.Fatalf("expected fetched token masked, got %q", masked)
		}

		// キャッシュ有効期間内は再リクエストしない
		r2 := newAdvancedTestResolver()
		applied2, err := ApplyWithContext(cfg, r2, RequestContext{Now: func() time.Time { return now.Add(30 * time.Second) }})
		if err != nil {
			t.Fatalf("second ApplyWithContext failed: %v", err)
		}
		if applied2.HeaderValue != "Bearer cc-issued-token-789" {
			t.Fatalf("unexpected cached token: %+v", applied2)
		}
		if calls.Load() != 1 {
			t.Fatalf("expected 1 token endpoint call due to cache, got %d", calls.Load())
		}

		// 有効期限切れ後は再取得する
		r3 := newAdvancedTestResolver()
		_, err = ApplyWithContext(cfg, r3, RequestContext{Now: func() time.Time { return now.Add(61 * time.Second) }})
		if err != nil {
			t.Fatalf("third ApplyWithContext failed: %v", err)
		}
		if calls.Load() != 2 {
			t.Fatalf("expected 2 token endpoint calls after expiry, got %d", calls.Load())
		}
	})

	t.Run("client_credentials body auth", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = r.ParseForm()
			if r.Form.Get("client_id") != "body-client" || r.Form.Get("client_secret") != "body-secret" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "body-tok-111",
				"token_type":   "Bearer",
				"expires_in":   10,
			})
		}))
		defer srv.Close()

		r := newAdvancedTestResolver()
		applied, err := ApplyWithContext(&Config{
			Type: "oauth2",
			Params: map[string]string{
				"grant_type":            "client_credentials",
				"accessTokenUrl":        srv.URL,
				"clientId":              "body-client",
				"clientSecret":          "body-secret",
				"client_authentication": "body",
			},
		}, r, RequestContext{})
		if err != nil {
			t.Fatalf("body auth ApplyWithContext failed: %v", err)
		}
		if applied == nil || applied.HeaderValue != "Bearer body-tok-111" {
			t.Fatalf("unexpected applied: %+v", applied)
		}
	})
}

func TestApplyAWSv4(t *testing.T) {
	t.Run("AWS official IAM reference signature vector", func(t *testing.T) {
		r := newAdvancedTestResolver()
		fixedNow := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
		applied, err := ApplyWithContext(&Config{
			Type: "awsv4",
			Params: map[string]string{
				"accessKey": "AKIDEXAMPLE",
				"secretKey": "{{sec_aws_secret}}",
				"region":    "us-east-1",
				"service":   "iam",
			},
		}, r, RequestContext{
			Method: "GET",
			URL:    "https://iam.amazonaws.com/?Action=ListUsers&Version=2010-05-08",
			Headers: []HeaderKV{
				{Key: "Content-Type", Value: "application/x-www-form-urlencoded; charset=utf-8"},
			},
			Now: func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantSig := "5d672d79c15b13162d9279b0855cfba6789a8edb4c82c400e06b5924a6f2b5d7"
		wantAuth := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/iam/aws4_request, SignedHeaders=content-type;host;x-amz-date, Signature=" + wantSig
		if applied == nil || applied.HeaderValue != wantAuth {
			t.Fatalf("got Authorization=%q\nwant=%q", applied.HeaderValue, wantAuth)
		}

		allHdrs := applied.AllHeaders()
		if len(allHdrs) != 2 {
			t.Fatalf("expected 2 headers (Authorization + X-Amz-Date), got %+v", allHdrs)
		}

		masked := r.Mask(applied.HeaderValue)
		if strings.Contains(masked, wantSig) {
			t.Fatalf("signature was not masked: %q", masked)
		}
		if !strings.HasSuffix(masked, "Signature=********") {
			t.Fatalf("expected masked signature suffix, got %q", masked)
		}
	})

	t.Run("sessionToken and presigned query mode", func(t *testing.T) {
		r := newAdvancedTestResolver()
		fixedNow := time.Date(2026, 2, 1, 10, 20, 30, 0, time.UTC)
		applied, err := ApplyWithContext(&Config{
			Type: "awsv4",
			Params: map[string]string{
				"accessKey":          "AKIDTEST",
				"secretKey":          "{{sec_aws_secret}}",
				"region":             "ap-northeast-1",
				"service":            "s3",
				"sessionToken":       "{{sec_aws_session}}",
				"addAuthDataToQuery": "true",
			},
		}, r, RequestContext{
			Method: "PUT",
			URL:    "https://my-bucket.s3.ap-northeast-1.amazonaws.com/dir/my file.txt",
			Body:   []byte("hello-s3"),
			Now:    func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		qMap := make(map[string]string)
		for _, q := range applied.AllQueryParams() {
			qMap[q.Key] = q.Value
		}
		if qMap["X-Amz-Algorithm"] != "AWS4-HMAC-SHA256" ||
			qMap["X-Amz-Date"] != "20260201T102030Z" ||
			qMap["X-Amz-SignedHeaders"] != "host" ||
			qMap["X-Amz-Security-Token"] != "session-tok-xyz" ||
			qMap["X-Amz-Signature"] == "" {
			t.Fatalf("unexpected presigned query params: %+v", qMap)
		}
		if r.Mask(qMap["X-Amz-Signature"]) != "********" || r.Mask(qMap["X-Amz-Security-Token"]) != "********" {
			t.Fatalf("expected presigned signature and session token masked")
		}
	})
}

func TestApplyOAuth1(t *testing.T) {
	t.Run("HMAC-SHA1 RFC 5849 Twitter reference vector", func(t *testing.T) {
		r := newAdvancedTestResolver()
		applied, err := ApplyWithContext(&Config{
			Type: "oauth1",
			Params: map[string]string{
				"consumerKey":     "xvz1evFS4wEEPTGEFPHBog",
				"consumerSecret":  "{{sec_oauth_cs}}",
				"token":           "370773112-GmHxMAgYyLbNEtIKZeRNFsMKPR9EyMZeS9weJAEb",
				"tokenSecret":     "{{sec_oauth_ts}}",
				"signatureMethod": "HMAC-SHA1",
				"timestamp":       "1318622958",
				"nonce":           "kYjzVBB8Y0ZFabxSWbWovY3uYSQ2pTgmZeNu2VS4cg",
				"version":         "1.0",
			},
		}, r, RequestContext{
			Method: "POST",
			URL:    "https://api.twitter.com/1.1/statuses/update.json?include_entities=true",
			Headers: []HeaderKV{
				{Key: "Content-Type", Value: "application/x-www-form-urlencoded"},
			},
			Body: []byte("status=Hello+Ladies+%2B+Gentlemen%2C+a+signed+OAuth+request%21"),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantEncodedSig := "hCtSmYh%2BiHYCEqBWrE7C7hYmtUk%3D"
		if applied == nil || !strings.Contains(applied.HeaderValue, `oauth_signature="`+wantEncodedSig+`"`) {
			t.Fatalf("unexpected oauth1 header: %+v", applied)
		}
		if strings.Contains(r.Mask(applied.HeaderValue), "hCtSmYh") {
			t.Fatalf("oauth1 signature not masked: %s", r.Mask(applied.HeaderValue))
		}
	})

	t.Run("HMAC-SHA256, PLAINTEXT, realm, and query mode", func(t *testing.T) {
		r := newAdvancedTestResolver()
		// PLAINTEXT in header with realm and encodeOAuthSign=false
		plainApplied, err := ApplyWithContext(&Config{
			Type: "oauth1",
			Params: map[string]string{
				"consumerKey":     "ck",
				"consumerSecret":  "cs+1",
				"token":           "tok",
				"tokenSecret":     "ts/2",
				"signatureMethod": "PLAINTEXT",
				"timestamp":       "1700000000",
				"nonce":           "n1",
				"realm":           "Example",
				"encodeOAuthSign": "false",
			},
		}, r, RequestContext{Method: "GET", URL: "https://example.com/res"})
		if err != nil {
			t.Fatalf("plaintext failed: %v", err)
		}
		if !strings.Contains(plainApplied.HeaderValue, `realm="Example"`) ||
			!strings.Contains(plainApplied.HeaderValue, `oauth_signature="cs%2B1&ts%2F2"`) {
			t.Fatalf("unexpected plaintext header: %s", plainApplied.HeaderValue)
		}

		// HMAC-SHA256 in query params
		sha256Applied, err := ApplyWithContext(&Config{
			Type: "oauth1",
			Params: map[string]string{
				"consumerKey":       "ck",
				"consumerSecret":    "cs",
				"signatureMethod":   "HMAC-SHA256",
				"timestamp":         "1700000000",
				"nonce":             "n2",
				"addParamsToHeader": "false",
			},
		}, r, RequestContext{Method: "GET", URL: "https://example.com/res"})
		if err != nil {
			t.Fatalf("hmac-sha256 query failed: %v", err)
		}
		if sha256Applied.HeaderKey != "" || len(sha256Applied.AllQueryParams()) == 0 {
			t.Fatalf("expected query params, got %+v", sha256Applied)
		}
	})
}

func TestApplyDigest(t *testing.T) {
	t.Run("RFC 2617 MD5 pre-configured nonce", func(t *testing.T) {
		r := newAdvancedTestResolver()
		applied, err := ApplyWithContext(&Config{
			Type: "digest",
			Params: map[string]string{
				"username":  "Mufasa",
				"password":  "{{sec_pass}}",
				"realm":     "testrealm@host.com",
				"nonce":     "dcd98b7102dd2f0e8b11d0f600bfb0c093",
				"algorithm": "MD5",
				"qop":       "auth",
				"nc":        "00000001",
				"cnonce":    "0a4f113b",
				"opaque":    "5ccc069c403ebaf9f0171e9517f40e41",
			},
		}, r, RequestContext{
			Method: "GET",
			URL:    "http://www.nowhere.org/dir/index.html",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantResp := "6629fae49393a05397450978507c4ef1"
		if applied == nil || !strings.Contains(applied.HeaderValue, `response="`+wantResp+`"`) {
			t.Fatalf("unexpected digest header: %+v", applied)
		}
		if strings.Contains(r.Mask(applied.HeaderValue), wantResp) {
			t.Fatalf("digest response not masked: %s", r.Mask(applied.HeaderValue))
		}
	})

	t.Run("SHA-256-sess and auth-int", func(t *testing.T) {
		hdr, respHex, err := BuildDigestAuthorization(DigestParams{
			Username:  "alice",
			Password:  "secret",
			Realm:     "api",
			Nonce:     "srvnonce",
			Algorithm: "SHA-256-sess",
			Qop:       "auth-int",
			NC:        "00000001",
			CNonce:    "cn1",
			Method:    "POST",
			URI:       "/submit",
			Body:      []byte(`{"ok":true}`),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// 手計算検算
		sum := func(s string) string {
			h := sha256.Sum256([]byte(s))
			return hex.EncodeToString(h[:])
		}
		ha1 := sum(sum("alice:api:secret") + ":srvnonce:cn1")
		ha2 := sum("POST:/submit:" + sum(`{"ok":true}`))
		want := sum(ha1 + ":srvnonce:00000001:cn1:auth-int:" + ha2)
		if respHex != want || !strings.Contains(hdr, "algorithm=SHA-256-sess") || !strings.Contains(hdr, "qop=auth-int") {
			t.Fatalf("mismatch: got %s (hdr=%s), want %s", respHex, hdr, want)
		}
	})

	t.Run("MD5-sess and empty qop", func(t *testing.T) {
		_, respHex, err := BuildDigestAuthorization(DigestParams{
			Username:  "u",
			Password:  "p",
			Realm:     "r",
			Nonce:     "n",
			Algorithm: "MD5-sess",
			CNonce:    "c",
			Method:    "GET",
			URI:       "/",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		sum := func(s string) string {
			h := md5.Sum([]byte(s))
			return hex.EncodeToString(h[:])
		}
		ha1 := sum(sum("u:r:p") + ":n:c")
		ha2 := sum("GET:/")
		want := sum(ha1 + ":n:" + ha2)
		if respHex != want {
			t.Fatalf("MD5-sess empty qop mismatch: got %s, want %s", respHex, want)
		}
	})
}

func TestMD4AndNTLM(t *testing.T) {
	t.Run("RFC 1320 MD4 test vectors", func(t *testing.T) {
		vectors := []struct {
			in   string
			want string
		}{
			{"", "31d6cfe0d16ae931b73c59d7e0c089c0"},
			{"a", "bde52cb31de33e46245e05fbdbd6fb24"},
			{"abc", "a448017aaf21d8525fc10ae87aa6729d"},
			{"message digest", "d9130a8164549fe818874806e1c7014b"},
			{"abcdefghijklmnopqrstuvwxyz", "d79e1c308aa5bbcdeea8ed63df412da9"},
		}
		for _, v := range vectors {
			s := md4Sum([]byte(v.in))
			if got := hex.EncodeToString(s[:]); got != v.want {
				t.Fatalf("md4Sum(%q) = %s, want %s", v.in, got, v.want)
			}
		}
	})

	t.Run("NTLM Type1 Type2 Type3 handshake construction", func(t *testing.T) {
		t1B64 := BuildNTLMType1Message()
		t1Raw, err := base64.StdEncoding.DecodeString(t1B64)
		if err != nil || len(t1Raw) < 32 || string(t1Raw[:8]) != "NTLMSSP\x00" {
			t.Fatalf("invalid Type1 message: err=%v len=%d", err, len(t1Raw))
		}

		// Type 2 メッセージを組み立て（TargetInfo に MsvAvTimestamp を含む）
		serverChal := [8]byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}
		ts := []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80}
		var av bytes.Buffer
		av.Write([]byte{0x07, 0x00, 0x08, 0x00}) // MsvAvTimestamp
		av.Write(ts)
		av.Write([]byte{0x00, 0x00, 0x00, 0x00}) // MsvAvEOL
		avBytes := av.Bytes()

		t2 := make([]byte, 48+len(avBytes))
		copy(t2[0:8], "NTLMSSP\x00")
		t2[8] = 2
		// NegotiateFlags: Unicode | TargetInfo | NTLM | ExtendedSec
		t2[20] = 0x01
		t2[21] = 0x02
		t2[22] = 0x88
		copy(t2[24:32], serverChal[:])
		t2[40] = byte(len(avBytes))
		t2[42] = byte(len(avBytes))
		t2[44] = 48
		copy(t2[48:], avBytes)

		ch, err := ParseNTLMType2(t2)
		if err != nil {
			t.Fatalf("ParseNTLMType2 failed: %v", err)
		}
		if !bytes.Equal(ch.ServerChallenge[:], serverChal[:]) || !bytes.Equal(ch.Timestamp, ts) {
			t.Fatalf("unexpected parsed Type2: %+v", ch)
		}

		t3B64, err := BuildNTLMType3Message(ch, `CORP\alice`, "SecPass!", "", "WS01", time.Now(), []byte{1, 2, 3, 4, 5, 6, 7, 8})
		if err != nil {
			t.Fatalf("BuildNTLMType3Message failed: %v", err)
		}
		t3Raw, err := base64.StdEncoding.DecodeString(t3B64)
		if err != nil || len(t3Raw) < 64 || string(t3Raw[:8]) != "NTLMSSP\x00" || t3Raw[8] != 3 {
			t.Fatalf("invalid Type3 message: err=%v len=%d", err, len(t3Raw))
		}
		if !bytes.Contains(t3Raw, encodeUTF16LE("CORP")) || !bytes.Contains(t3Raw, encodeUTF16LE("alice")) {
			t.Fatal("Type3 message missing domain or username")
		}
	})
}

func TestApplyHawk(t *testing.T) {
	r := newAdvancedTestResolver()
	applied, err := ApplyWithContext(&Config{
		Type: "hawk",
		Params: map[string]string{
			"authId":             "dh37fgj492je",
			"authKey":            "{{sec_hawk_key}}",
			"algorithm":          "sha256",
			"timestamp":          "1353832234",
			"nonce":              "j4h3g2",
			"extraData":          "some-app-ext-data",
			"app":                "my-app",
			"dlg":                "delegator",
			"includePayloadHash": "true",
		},
	}, r, RequestContext{
		Method: "POST",
		URL:    "http://example.com:8000/resource/1?b=1&a=2",
		Headers: []HeaderKV{
			{Key: "Content-Type", Value: "text/plain; charset=utf-8"},
		},
		Body: []byte("Thank you for flying Hawk"),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if applied == nil || !strings.HasPrefix(applied.HeaderValue, `Hawk id="dh37fgj492je", ts="1353832234", nonce="j4h3g2", hash="`) {
		t.Fatalf("unexpected hawk header: %+v", applied)
	}
	if !strings.Contains(applied.HeaderValue, `ext="some-app-ext-data"`) ||
		!strings.Contains(applied.HeaderValue, `app="my-app"`) ||
		!strings.Contains(applied.HeaderValue, `dlg="delegator"`) {
		t.Fatalf("missing hawk fields in header: %s", applied.HeaderValue)
	}
	// mac がマスクされていること
	masked := r.Mask(applied.HeaderValue)
	if !strings.Contains(masked, `mac="********"`) {
		t.Fatalf("expected mac masked in hawk header: %s", masked)
	}
}

func TestApplyEdgeGrid(t *testing.T) {
	r := newAdvancedTestResolver()
	applied, err := ApplyWithContext(&Config{
		Type: "edgegrid",
		Params: map[string]string{
			"accessToken":   "akaa-access-123",
			"clientToken":   "akaa-client-456",
			"clientSecret":  "{{sec_edge_secret}}",
			"baseUri":       "https://akaa-baseurl.luna.akamaiapis.net",
			"timestamp":     "20260101T12:00:00+0000",
			"nonce":         "nonce-uuid-1",
			"headersToSign": "X-Custom",
			"maxBody":       "10",
		},
	}, r, RequestContext{
		Method: "POST",
		URL:    "/diagnostic-tools/v2/ghost-locations/available?foo=bar",
		Headers: []HeaderKV{
			{Key: "X-Custom", Value: "  hello   world  "},
		},
		Body: []byte("0123456789EXTRA"),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantPrefix := "EG1-HMAC-SHA256 client_token=akaa-client-456;access_token=akaa-access-123;timestamp=20260101T12:00:00+0000;nonce=nonce-uuid-1;signature="
	if applied == nil || !strings.HasPrefix(applied.HeaderValue, wantPrefix) {
		t.Fatalf("unexpected edgegrid header: %+v", applied)
	}
	masked := r.Mask(applied.HeaderValue)
	if !strings.HasSuffix(masked, "signature=********") {
		t.Fatalf("expected signature masked in edgegrid header: %s", masked)
	}
}

func TestNeedsChallengeAndBoundedRetry(t *testing.T) {
	if !NeedsChallenge(&Config{Type: "ntlm"}) {
		t.Fatal("expected NeedsChallenge true for ntlm")
	}
	if !NeedsChallenge(&Config{Type: "digest", Params: map[string]string{"username": "u"}}) {
		t.Fatal("expected NeedsChallenge true for digest without nonce")
	}
	if NeedsChallenge(&Config{Type: "digest", Params: map[string]string{"nonce": "pre"}}) {
		t.Fatal("expected NeedsChallenge false for digest with pre-filled nonce")
	}
	if NeedsChallenge(&Config{Type: "awsv4"}) {
		t.Fatal("expected NeedsChallenge false for awsv4")
	}

	// サーバが常に 401 を返しても無限ループせず 1 回リトライで終了すること
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		if string(body) != "payload-body" {
			t.Errorf("expected body preserved across retry, got %q", string(body))
		}
		w.Header().Set("WWW-Authenticate", `Digest realm="r", nonce="n1", qop="auth"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	rt := NewChallengeRoundTripper(http.DefaultTransport, &Config{
		Type: "digest",
		Params: map[string]string{
			"username": "u",
			"password": "p",
		},
	}, vars.NewResolver(nil, nil, nil, nil))

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/test", strings.NewReader("payload-body"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected exactly 2 attempts (initial + 1 retry), got %d", hits.Load())
	}
}
