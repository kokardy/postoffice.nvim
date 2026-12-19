package auth

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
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
			qMap["X-Amz-Expires"] != "3600" ||
			qMap["X-Amz-SignedHeaders"] != "host" ||
			qMap["X-Amz-Security-Token"] != "session-tok-xyz" ||
			qMap["X-Amz-Signature"] == "" {
			t.Fatalf("unexpected presigned query params: %+v", qMap)
		}
		if r.Mask(qMap["X-Amz-Signature"]) != "********" || r.Mask(qMap["X-Amz-Security-Token"]) != "********" {
			t.Fatalf("expected presigned signature and session token masked")
		}
	})

	t.Run("explicit X-Amz-Date overrides ctx.now", func(t *testing.T) {
		r := newAdvancedTestResolver()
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
				{Key: "X-Amz-Date", Value: "20150830T123600Z"},
			},
			Now: func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantSig := "5d672d79c15b13162d9279b0855cfba6789a8edb4c82c400e06b5924a6f2b5d7"
		if !strings.Contains(applied.HeaderValue, "Credential=AKIDEXAMPLE/20150830/us-east-1/iam/aws4_request") ||
			!strings.Contains(applied.HeaderValue, "Signature="+wantSig) {
			t.Fatalf("explicit X-Amz-Date did not drive signature: %s", applied.HeaderValue)
		}
		if len(applied.AllHeaders()) != 1 {
			t.Fatalf("expected only Authorization generated when X-Amz-Date was explicit, got %+v", applied.AllHeaders())
		}
	})

	t.Run("service-aware URI canonicalization, S3 headers, and query expires/UNSIGNED-PAYLOAD", func(t *testing.T) {
		fixedNow := time.Date(2026, 2, 1, 10, 20, 30, 0, time.UTC)
		r := newAdvancedTestResolver()

		// 1) non-s3: dot segment normalization + trailing slash + double-encoding
		apiApplied, err := ApplyWithContext(&Config{
			Type: "awsv4",
			Params: map[string]string{
				"accessKey": "AKIDTEST",
				"secretKey": "secret123",
				"region":    "us-east-1",
				"service":   "execute-api",
			},
		}, r, RequestContext{
			Method: "GET",
			URL:    "https://api.example.com/v1/a/../b%20c/",
			Now:    func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("non-s3 apply failed: %v", err)
		}
		emptySum := sha256.Sum256(nil)
		emptyHash := hex.EncodeToString(emptySum[:])
		canonReq := strings.Join([]string{
			"GET",
			"/v1/b%2520c/",
			"",
			"host:api.example.com\nx-amz-date:20260201T102030Z\n",
			"host;x-amz-date",
			emptyHash,
		}, "\n")
		crSum := sha256.Sum256([]byte(canonReq))
		sts := "AWS4-HMAC-SHA256\n20260201T102030Z\n20260201/us-east-1/execute-api/aws4_request\n" + hex.EncodeToString(crSum[:])
		kDate := hmacSHA256Bytes([]byte("AWS4secret123"), "20260201")
		kReg := hmacSHA256Bytes(kDate, "us-east-1")
		kSvc := hmacSHA256Bytes(kReg, "execute-api")
		kSign := hmacSHA256Bytes(kSvc, "aws4_request")
		wantAPISig := hex.EncodeToString(hmacSHA256Bytes(kSign, sts))
		if !strings.Contains(apiApplied.HeaderValue, "Signature="+wantAPISig) {
			t.Fatalf("non-s3 URI canonicalization signature mismatch:\ngot=%s\nwantSig=%s", apiApplied.HeaderValue, wantAPISig)
		}

		// 2) s3 header mode: emits X-Amz-Content-Sha256 and includes it in SignedHeaders
		s3HdrApplied, err := ApplyWithContext(&Config{
			Type: "awsv4",
			Params: map[string]string{
				"accessKey": "AKIDTEST",
				"secretKey": "secret123",
				"region":    "us-east-1",
				"service":   "s3",
			},
		}, r, RequestContext{
			Method: "PUT",
			URL:    "https://my-bucket.s3.amazonaws.com/dir/my%20file.txt",
			Body:   []byte("s3-payload"),
			Now:    func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("s3 header apply failed: %v", err)
		}
		bodySum := sha256.Sum256([]byte("s3-payload"))
		wantBodyHash := hex.EncodeToString(bodySum[:])
		var gotSHA256Hdr string
		for _, h := range s3HdrApplied.AllHeaders() {
			if strings.EqualFold(h.Key, "X-Amz-Content-Sha256") {
				gotSHA256Hdr = h.Value
			}
		}
		if gotSHA256Hdr != wantBodyHash {
			t.Fatalf("expected X-Amz-Content-Sha256=%s, got %q", wantBodyHash, gotSHA256Hdr)
		}
		if !strings.Contains(s3HdrApplied.HeaderValue, "SignedHeaders=host;x-amz-content-sha256;x-amz-date") {
			t.Fatalf("expected x-amz-content-sha256 in SignedHeaders: %s", s3HdrApplied.HeaderValue)
		}

		// 3) s3 header mode with explicit X-Amz-Content-Sha256: UNSIGNED-PAYLOAD
		s3ExplicitApplied, err := ApplyWithContext(&Config{
			Type: "awsv4",
			Params: map[string]string{
				"accessKey": "AKIDTEST",
				"secretKey": "secret123",
				"region":    "us-east-1",
				"service":   "s3",
			},
		}, r, RequestContext{
			Method: "PUT",
			URL:    "https://my-bucket.s3.amazonaws.com/dir/my%20file.txt",
			Headers: []HeaderKV{
				{Key: "X-Amz-Content-Sha256", Value: "UNSIGNED-PAYLOAD"},
			},
			Body: []byte("s3-payload"),
			Now:  func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("s3 explicit sha256 apply failed: %v", err)
		}
		for _, h := range s3ExplicitApplied.AllHeaders() {
			if strings.EqualFold(h.Key, "X-Amz-Content-Sha256") {
				t.Fatalf("did not expect duplicate X-Amz-Content-Sha256 header emitted: %+v", s3ExplicitApplied.AllHeaders())
			}
		}
		s3Canon := strings.Join([]string{
			"PUT",
			"/dir/my%20file.txt",
			"",
			"host:my-bucket.s3.amazonaws.com\nx-amz-content-sha256:UNSIGNED-PAYLOAD\nx-amz-date:20260201T102030Z\n",
			"host;x-amz-content-sha256;x-amz-date",
			"UNSIGNED-PAYLOAD",
		}, "\n")
		s3Sum := sha256.Sum256([]byte(s3Canon))
		s3STS := "AWS4-HMAC-SHA256\n20260201T102030Z\n20260201/us-east-1/s3/aws4_request\n" + hex.EncodeToString(s3Sum[:])
		kS3Svc := hmacSHA256Bytes(kReg, "s3")
		kS3Sign := hmacSHA256Bytes(kS3Svc, "aws4_request")
		wantS3Sig := hex.EncodeToString(hmacSHA256Bytes(kS3Sign, s3STS))
		if !strings.Contains(s3ExplicitApplied.HeaderValue, "Signature="+wantS3Sig) {
			t.Fatalf("s3 explicit UNSIGNED-PAYLOAD signature mismatch: %s", s3ExplicitApplied.HeaderValue)
		}

		// 4) s3 presigned query mode: uses UNSIGNED-PAYLOAD and configured X-Amz-Expires
		s3QueryApplied, err := ApplyWithContext(&Config{
			Type: "awsv4",
			Params: map[string]string{
				"accessKey":          "AKIDTEST",
				"secretKey":          "secret123",
				"region":             "us-east-1",
				"service":            "s3",
				"addAuthDataToQuery": "true",
				"X-Amz-Expires":      "900",
			},
		}, r, RequestContext{
			Method: "PUT",
			URL:    "https://my-bucket.s3.amazonaws.com/dir/my%20file.txt",
			Body:   []byte("ignored-for-presigned-s3"),
			Now:    func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("s3 query apply failed: %v", err)
		}
		s3QCanon := strings.Join([]string{
			"PUT",
			"/dir/my%20file.txt",
			"X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKIDTEST%2F20260201%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-Date=20260201T102030Z&X-Amz-Expires=900&X-Amz-SignedHeaders=host",
			"host:my-bucket.s3.amazonaws.com\n",
			"host",
			"UNSIGNED-PAYLOAD",
		}, "\n")
		s3QSum := sha256.Sum256([]byte(s3QCanon))
		s3QSTS := "AWS4-HMAC-SHA256\n20260201T102030Z\n20260201/us-east-1/s3/aws4_request\n" + hex.EncodeToString(s3QSum[:])
		wantS3QSig := hex.EncodeToString(hmacSHA256Bytes(kS3Sign, s3QSTS))
		var gotS3QSig, gotExp string
		for _, q := range s3QueryApplied.AllQueryParams() {
			if q.Key == "X-Amz-Signature" {
				gotS3QSig = q.Value
			}
			if q.Key == "X-Amz-Expires" {
				gotExp = q.Value
			}
		}
		if gotExp != "900" || gotS3QSig != wantS3QSig {
			t.Fatalf("s3 presigned query mismatch: expires=%s sig=%s wantSig=%s", gotExp, gotS3QSig, wantS3QSig)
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

	t.Run("MD5-sess and empty qop emits cnonce", func(t *testing.T) {
		hdr, respHex, err := BuildDigestAuthorization(DigestParams{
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
		if !strings.Contains(hdr, `cnonce="c"`) || strings.Contains(hdr, "qop=") {
			t.Fatalf("expected cnonce emitted without qop for MD5-sess: %s", hdr)
		}
	})

	t.Run("challenge without qop ignores configured qop", func(t *testing.T) {
		got, err := chooseDigestQop("", "auth")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "" {
			t.Fatalf("expected empty qop when challenge omits qop, got %q", got)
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
	if applied.ResolvedURL != "https://akaa-baseurl.luna.akamaiapis.net/diagnostic-tools/v2/ghost-locations/available?foo=bar" {
		t.Fatalf("unexpected ResolvedURL: %q", applied.ResolvedURL)
	}
	// 手計算で double-tab 修正後の署名を検算
	bodySum := sha256.Sum256([]byte("0123456789"))
	contentHash := base64.StdEncoding.EncodeToString(bodySum[:])
	authData := "EG1-HMAC-SHA256 client_token=akaa-client-456;access_token=akaa-access-123;timestamp=20260101T12:00:00+0000;nonce=nonce-uuid-1;"
	dataToSign := strings.Join([]string{
		"POST",
		"https",
		"akaa-baseurl.luna.akamaiapis.net",
		"/diagnostic-tools/v2/ghost-locations/available?foo=bar",
		"x-custom:hello world",
		contentHash,
		authData,
	}, "\t")
	signingKey := base64.StdEncoding.EncodeToString(hmacSHA256Bytes([]byte("edge-secret-key-999"), "20260101T12:00:00+0000"))
	wantSig := base64.StdEncoding.EncodeToString(hmacSHA256Bytes([]byte(signingKey), dataToSign))
	if applied.HeaderValue != authData+"signature="+wantSig {
		t.Fatalf("edgegrid signature mismatch:\ngot=%s\nwant=%s", applied.HeaderValue, authData+"signature="+wantSig)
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

func TestOAuth1HostHeaderIPv6AndEncodedSecrets(t *testing.T) {
	u1, _ := url.Parse("https://127.0.0.1:9443/v1/items")
	if got := oauth1BaseStringURI(u1, []HeaderKV{{Key: "Host", Value: "api.example.com:8443"}}); got != "https://api.example.com:8443/v1/items" {
		t.Fatalf("expected Host header override in baseURI, got %q", got)
	}
	if got := oauth1BaseStringURI(u1, []HeaderKV{{Key: "Host", Value: "api.example.com:443"}}); got != "https://api.example.com/v1/items" {
		t.Fatalf("expected default 443 stripped from Host header, got %q", got)
	}

	uIPv6, _ := url.Parse("https://[::1]/")
	if got := oauth1BaseStringURI(uIPv6, nil); got != "https://[::1]/" {
		t.Fatalf("expected bracketed IPv6 baseURI, got %q", got)
	}
	uIPv6Port, _ := url.Parse("https://[::1]:8443/a")
	if got := oauth1BaseStringURI(uIPv6Port, nil); got != "https://[::1]:8443/a" {
		t.Fatalf("expected bracketed IPv6+port baseURI, got %q", got)
	}

	env := &postman.Environment{
		Values: []postman.EnvVar{
			{Key: "ck_sec", Value: "ck+1/2", Type: "secret", Enabled: true},
			{Key: "tok_sec", Value: "tok+3/4", Type: "secret", Enabled: true},
			{Key: "nonce_sec", Value: "n+5/6", Type: "secret", Enabled: true},
		},
	}
	r := vars.NewResolver(nil, nil, nil, env)
	applied, err := ApplyWithContext(&Config{
		Type: "oauth1",
		Params: map[string]string{
			"consumerKey":    "{{ck_sec}}",
			"consumerSecret": "cs",
			"token":          "{{tok_sec}}",
			"tokenSecret":    "ts",
			"nonce":          "{{nonce_sec}}",
			"timestamp":      "1700000000",
		},
	}, r, RequestContext{
		Method: "GET",
		URL:    "https://[::1]:8443/res",
	})
	if err != nil {
		t.Fatalf("oauth1 apply failed: %v", err)
	}
	masked := r.Mask(applied.HeaderValue)
	for _, leaked := range []string{"ck%2B1%2F2", "tok%2B3%2F4", "n%2B5%2F6"} {
		if strings.Contains(masked, leaked) {
			t.Fatalf("percent-encoded secret %q leaked in %s", leaked, masked)
		}
	}
}

func TestOAuth2RFC6749BasicEncodingContextInsecureAndMaskedErrors(t *testing.T) {
	t.Run("RFC 6749 Basic credentials form encoding and TLS Insecure", func(t *testing.T) {
		var gotAuth string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "tls-tok-123",
				"token_type":   "Bearer",
				"expires_in":   60,
			})
		}))
		defer srv.Close()

		r := newAdvancedTestResolver()
		cfg := &Config{
			Type: "oauth2",
			Params: map[string]string{
				"grant_type":     "client_credentials",
				"accessTokenUrl": srv.URL,
				"clientId":       "client+id/1",
				"clientSecret":   "sec:ret+1/2=",
			},
		}
		// Insecure=false では自己署名証明書でエラーになる
		if _, err := ApplyWithContext(cfg, r, RequestContext{Insecure: false}); err == nil {
			t.Fatal("expected TLS verification error when Insecure=false")
		}
		// Insecure=true で成功し、RFC 6749 §2.3.1 形式で Basic ヘッダが送られる
		applied, err := ApplyWithContext(cfg, r, RequestContext{Insecure: true})
		if err != nil {
			t.Fatalf("expected success with Insecure=true: %v", err)
		}
		if applied.HeaderValue != "Bearer tls-tok-123" {
			t.Fatalf("unexpected token: %+v", applied)
		}
		wantRaw := url.QueryEscape("client+id/1") + ":" + url.QueryEscape("sec:ret+1/2=")
		wantHdr := "Basic " + base64.StdEncoding.EncodeToString([]byte(wantRaw))
		if gotAuth != wantHdr {
			t.Fatalf("Basic auth mismatch: got %q, want %q", gotAuth, wantHdr)
		}
	})

	t.Run("Context cancellation and masked error response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":             "invalid_client",
				"error_description": "rejected cs-secret-456",
			})
		}))
		defer srv.Close()

		r := newAdvancedTestResolver()
		cfg := &Config{
			Type: "oauth2",
			Params: map[string]string{
				"grant_type":     "client_credentials",
				"accessTokenUrl": srv.URL,
				"clientId":       "c1",
				"clientSecret":   "{{sec_client_secret}}",
			},
		}
		_, err := ApplyWithContext(cfg, r, RequestContext{})
		if err == nil {
			t.Fatal("expected error from 400 token endpoint")
		}
		if strings.Contains(err.Error(), "cs-secret-456") {
			t.Fatalf("secret leaked in oauth2 error: %v", err)
		}
		if !strings.Contains(err.Error(), "********") {
			t.Fatalf("expected masked secret in oauth2 error: %v", err)
		}

		// Context キャンセル伝播確認
		cancelCtx, cancel := context.WithCancel(context.Background())
		cancel()
		_, cErr := ApplyWithContext(cfg, r, RequestContext{Context: cancelCtx})
		if cErr == nil {
			t.Fatal("expected error for cancelled context")
		}
	})
}

func TestChallengeCrossOriginAndLarge401Drain(t *testing.T) {
	t.Run("ChallengeRoundTripper restricts to initial origin", func(t *testing.T) {
		var srv2Hits atomic.Int32
		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			srv2Hits.Add(1)
			if r.Header.Get("Authorization") != "" {
				t.Errorf("unexpected Authorization sent to cross-origin server: %s", r.Header.Get("Authorization"))
			}
			w.Header().Set("WWW-Authenticate", `Digest realm="evil", nonce="n2", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv2.Close()

		srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, srv2.URL+"/target", http.StatusFound)
		}))
		defer srv1.Close()

		rt := NewChallengeRoundTripper(http.DefaultTransport, &Config{
			Type:   "digest",
			Params: map[string]string{"username": "u", "password": "p"},
		}, vars.NewResolver(nil, nil, nil, nil))

		req, _ := http.NewRequest(http.MethodGet, srv1.URL+"/start", nil)
		resp, err := (&http.Client{Transport: rt}).Do(req)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		_ = resp.Body.Close()
		if srv2Hits.Load() != 1 {
			t.Fatalf("expected exactly 1 hit on cross-origin srv2 (no Digest retry), got %d", srv2Hits.Load())
		}
	})

	t.Run("NTLM drains >64KiB 401 body for connection reuse", func(t *testing.T) {
		serverChal := [8]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88}
		t2 := make([]byte, 48)
		copy(t2[0:8], "NTLMSSP\x00")
		t2[8] = 2
		t2[20] = 0x01
		t2[21] = 0x02
		copy(t2[24:32], serverChal[:])
		t2B64 := base64.StdEncoding.EncodeToString(t2)

		var addr1, addr3 string
		var step atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := step.Add(1)
			if n == 1 {
				addr1 = r.RemoteAddr
				w.Header().Set("WWW-Authenticate", "NTLM "+t2B64)
				w.WriteHeader(http.StatusUnauthorized)
				// 64KiB 超の 401 ボディを返却しても接続再利用されること
				_, _ = w.Write(bytes.Repeat([]byte("X"), 128*1024))
				return
			}
			addr3 = r.RemoteAddr
			_, _ = w.Write([]byte("reused-ok"))
		}))
		defer srv.Close()

		rt := NewChallengeRoundTripper(&http.Transport{}, &Config{
			Type:   "ntlm",
			Params: map[string]string{"username": "u", "password": "p"},
		}, vars.NewResolver(nil, nil, nil, nil))

		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/ntlm", nil)
		resp, err := (&http.Client{Transport: rt}).Do(req)
		if err != nil {
			t.Fatalf("ntlm request failed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
		if addr1 == "" || addr1 != addr3 {
			t.Fatalf("expected NTLM Type 1 and Type 3 on same TCP connection, got %q vs %q", addr1, addr3)
		}
	})
}

func TestRequiresBodyAndIsRequestBound(t *testing.T) {
	if !RequiresBody(&Config{Type: "awsv4"}, "file") {
		t.Fatal("expected RequiresBody true for awsv4")
	}
	if !RequiresBody(&Config{Type: "hawk"}, "raw") {
		t.Fatal("expected RequiresBody true for hawk")
	}
	if !RequiresBody(&Config{Type: "edgegrid"}, "formdata") {
		t.Fatal("expected RequiresBody true for edgegrid")
	}
	if !RequiresBody(&Config{Type: "oauth1"}, "urlencoded") || RequiresBody(&Config{Type: "oauth1"}, "file") {
		t.Fatal("expected RequiresBody true only for urlencoded in oauth1")
	}
	if !RequiresBody(&Config{Type: "digest", Params: map[string]string{"qop": "auth-int"}}, "file") ||
		RequiresBody(&Config{Type: "digest", Params: map[string]string{"qop": "auth"}}, "file") {
		t.Fatal("expected RequiresBody true only for auth-int in digest")
	}
	if RequiresBody(&Config{Type: "bearer"}, "file") {
		t.Fatal("expected RequiresBody false for bearer")
	}

	for _, typ := range []string{"awsv4", "oauth1", "hawk", "edgegrid"} {
		if !IsRequestBound(&Config{Type: typ}) {
			t.Fatalf("expected IsRequestBound true for %s", typ)
		}
	}
	if !IsRequestBound(&Config{Type: "digest", Params: map[string]string{"nonce": "n1"}}) {
		t.Fatal("expected IsRequestBound true for pre-configured digest")
	}
	if IsRequestBound(&Config{Type: "digest"}) || IsRequestBound(&Config{Type: "bearer"}) {
		t.Fatal("expected IsRequestBound false for challenge digest / bearer")
	}
}

func TestOAuth2ClientCredentialsRedirectAndSchemeSecurity(t *testing.T) {
	t.Run("rejects redirects and never forwards client credentials", func(t *testing.T) {
		var redirectTargetHits atomic.Int32
		redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			redirectTargetHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "leaked-tok"})
		}))
		defer redirectTarget.Close()

		for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
			for _, clientAuth := range []string{"header", "body"} {
				redirectTargetHits.Store(0)
				tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, redirectTarget.URL+"/steal?secret=leak_marker", status)
				}))

				r := newAdvancedTestResolver()
				cfg := &Config{
					Type: "oauth2",
					Params: map[string]string{
						"grant_type":            "client_credentials",
						"accessTokenUrl":        tokenSrv.URL + "/token",
						"clientId":              "cid",
						"clientSecret":          "{{sec_client_secret}}",
						"client_authentication": clientAuth,
					},
				}
				_, err := ApplyWithContext(cfg, r, RequestContext{})
				tokenSrv.Close()
				if err == nil {
					t.Fatalf("status=%d clientAuth=%s: expected redirect error, got nil", status, clientAuth)
				}
				if !strings.Contains(err.Error(), "redirect") {
					t.Fatalf("status=%d clientAuth=%s: expected redirect error message, got %v", status, clientAuth, err)
				}
				if strings.Contains(err.Error(), "leak_marker") {
					t.Fatalf("redirect Location leaked in error: %v", err)
				}
				if redirectTargetHits.Load() != 0 {
					t.Fatalf("status=%d clientAuth=%s: credentials sent to redirect target (%d hits)", status, clientAuth, redirectTargetHits.Load())
				}
			}
		}

		// Location ヘッダなしの 3xx 応答でもステータスコード判定で拒否されること
		for _, status := range []int{http.StatusFound, http.StatusNotModified} {
			noLocSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			cfg := &Config{
				Type: "oauth2",
				Params: map[string]string{
					"grant_type":     "client_credentials",
					"accessTokenUrl": noLocSrv.URL + "/token",
					"clientId":       "cid",
					"clientSecret":   "csec",
				},
			}
			_, err := ApplyWithContext(cfg, vars.NewResolver(nil, nil, nil, nil), RequestContext{})
			noLocSrv.Close()
			if err == nil || !strings.Contains(err.Error(), "redirect") {
				t.Fatalf("status=%d without Location: expected redirect error, got %v", status, err)
			}
		}
	})

	t.Run("warns on plaintext HTTP accessTokenUrl including cache hits, silent on HTTPS", func(t *testing.T) {
		var httpHits atomic.Int32
		httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "http-tok-1",
				"token_type":   "Bearer",
				"expires_in":   60,
			})
		}))
		defer httpSrv.Close()

		cfgHTTP := &Config{
			Type: "oauth2",
			Params: map[string]string{
				"grant_type":     "client_credentials",
				"accessTokenUrl": httpSrv.URL + "/oauth/token",
				"clientId":       "cid-http",
				"clientSecret":   "csec-http",
			},
		}
		applied1, err := ApplyWithContext(cfgHTTP, vars.NewResolver(nil, nil, nil, nil), RequestContext{})
		if err != nil {
			t.Fatalf("HTTP token request failed: %v", err)
		}
		if len(applied1.Warnings) == 0 || !strings.Contains(applied1.Warnings[0], "HTTPS") {
			t.Fatalf("expected plaintext HTTP warning on first fetch, got %v", applied1.Warnings)
		}
		applied2, err := ApplyWithContext(cfgHTTP, vars.NewResolver(nil, nil, nil, nil), RequestContext{})
		if err != nil {
			t.Fatalf("cached HTTP token lookup failed: %v", err)
		}
		if httpHits.Load() != 1 {
			t.Fatalf("expected cached token on 2nd call, got %d hits", httpHits.Load())
		}
		if len(applied2.Warnings) == 0 || !strings.Contains(applied2.Warnings[0], "HTTPS") {
			t.Fatalf("expected plaintext HTTP warning preserved on cache hit, got %v", applied2.Warnings)
		}

		httpsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "https-tok-1",
				"token_type":   "Bearer",
				"expires_in":   60,
			})
		}))
		defer httpsSrv.Close()

		cfgHTTPS := &Config{
			Type: "oauth2",
			Params: map[string]string{
				"grant_type":     "client_credentials",
				"accessTokenUrl": httpsSrv.URL + "/oauth/token",
				"clientId":       "cid-https",
				"clientSecret":   "csec-https",
			},
		}
		appliedHTTPS, err := ApplyWithContext(cfgHTTPS, vars.NewResolver(nil, nil, nil, nil), RequestContext{Insecure: true})
		if err != nil {
			t.Fatalf("HTTPS token request failed: %v", err)
		}
		if len(appliedHTTPS.Warnings) != 0 {
			t.Fatalf("expected no plaintext HTTP warning on HTTPS, got %v", appliedHTTPS.Warnings)
		}
	})

	t.Run("rejects unsupported accessTokenUrl schemes and masks secrets on errors", func(t *testing.T) {
		r := vars.NewResolver(nil, nil, nil, &postman.Environment{
			Values: []postman.EnvVar{
				{Key: "sec_path", Value: "super-secret-path-token", Type: "secret", Enabled: true},
			},
		})
		cases := []struct {
			name     string
			tokenURL string
		}{
			{name: "file scheme", tokenURL: "file:///etc/{{sec_path}}"},
			{name: "missing host path", tokenURL: "http:///{{sec_path}}"},
			{name: "missing host root", tokenURL: "https://"},
			{name: "opaque URL", tokenURL: "https:example.com/{{sec_path}}"},
			{name: "parse failure with secret", tokenURL: "https://example.com/{{sec_path}}%zz"},
		}
		for _, tc := range cases {
			cfg := &Config{
				Type: "oauth2",
				Params: map[string]string{
					"grant_type":     "client_credentials",
					"accessTokenUrl": tc.tokenURL,
					"clientId":       "cid",
					"clientSecret":   "csec",
				},
			}
			_, err := ApplyWithContext(cfg, r, RequestContext{})
			if err == nil {
				t.Fatalf("%s: expected error for invalid accessTokenUrl %q", tc.name, tc.tokenURL)
			}
			if strings.Contains(err.Error(), "super-secret-path-token") {
				t.Fatalf("%s: secret leaked in error: %v", tc.name, err)
			}
		}
	})
}

func TestDigestAlgorithmDowngradeAndQopValidation(t *testing.T) {
	doChallenge := func(t *testing.T, cfgAlg string, headers []string) (hits int32, gotAuth string, status int, err error) {
		t.Helper()
		var hitCount atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := hitCount.Add(1)
			if n == 1 {
				for _, h := range headers {
					w.Header().Add("WWW-Authenticate", h)
				}
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			gotAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		rt := NewChallengeRoundTripper(http.DefaultTransport, &Config{
			Type: "digest",
			Params: map[string]string{
				"username":  "alice",
				"password":  "secret",
				"algorithm": cfgAlg,
			},
		}, vars.NewResolver(nil, nil, nil, nil))

		req, err := http.NewRequest(http.MethodGet, srv.URL+"/protected", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := (&http.Client{Transport: rt}).Do(req)
		if resp != nil {
			status = resp.StatusCode
			_ = resp.Body.Close()
		}
		return hitCount.Load(), gotAuth, status, err
	}

	t.Run("rejects downgrade from SHA-256 variants to MD5 variants", func(t *testing.T) {
		for _, cfgAlg := range []string{"SHA-256", "SHA-256-SESS"} {
			for _, srvAlg := range []string{"MD5", "MD5-sess"} {
				hits, _, _, err := doChallenge(t, cfgAlg, []string{
					fmt.Sprintf(`Digest realm="r", nonce="n1", qop="auth", algorithm=%s`, srvAlg),
				})
				if err == nil {
					t.Fatalf("cfgAlg=%s srvAlg=%s: expected downgrade error, got nil", cfgAlg, srvAlg)
				}
				if hits != 1 {
					t.Fatalf("cfgAlg=%s srvAlg=%s: expected 1 hit (no retry), got %d", cfgAlg, srvAlg, hits)
				}
			}
		}
	})

	t.Run("allows SHA-256 and SHA-256-sess when SHA-256 is configured", func(t *testing.T) {
		for _, srvAlg := range []string{"SHA-256", "SHA-256-sess"} {
			hits, gotAuth, status, err := doChallenge(t, "SHA-256", []string{
				fmt.Sprintf(`Digest realm="r", nonce="n1", qop="auth", algorithm=%s`, srvAlg),
			})
			if err != nil || status != http.StatusOK || hits != 2 {
				t.Fatalf("srvAlg=%s: expected success on retry, got hits=%d status=%d err=%v", srvAlg, hits, status, err)
			}
			if !strings.Contains(gotAuth, "algorithm="+srvAlg) {
				t.Fatalf("srvAlg=%s: expected algorithm=%s in Authorization header, got %s", srvAlg, srvAlg, gotAuth)
			}
		}
	})

	t.Run("allows MD5 and SHA-256 when configured algorithm is empty or MD5", func(t *testing.T) {
		for _, cfgAlg := range []string{"", "MD5"} {
			for _, srvAlg := range []string{"MD5", "SHA-256"} {
				hits, _, status, err := doChallenge(t, cfgAlg, []string{
					fmt.Sprintf(`Digest realm="r", nonce="n1", qop="auth", algorithm=%s`, srvAlg),
				})
				if err != nil || status != http.StatusOK || hits != 2 {
					t.Fatalf("cfgAlg=%q srvAlg=%s: expected success, got hits=%d status=%d err=%v", cfgAlg, srvAlg, hits, status, err)
				}
			}
		}
	})

	t.Run("prefers SHA-256 across multiple WWW-Authenticate Digest headers regardless of order", func(t *testing.T) {
		headerOrders := [][]string{
			{
				`Digest realm="r", nonce="n-md5", qop="auth", algorithm=MD5`,
				`Digest realm="r", nonce="n-sha", qop="auth", algorithm=SHA-256`,
			},
			{
				`Digest realm="r", nonce="n-sha", qop="auth", algorithm=SHA-256`,
				`Digest realm="r", nonce="n-md5", qop="auth", algorithm=MD5`,
			},
		}
		for _, cfgAlg := range []string{"SHA-256", ""} {
			for idx, hdrs := range headerOrders {
				hits, gotAuth, status, err := doChallenge(t, cfgAlg, hdrs)
				if err != nil || status != http.StatusOK || hits != 2 {
					t.Fatalf("cfgAlg=%q order=%d: expected success, got hits=%d status=%d err=%v", cfgAlg, idx, hits, status, err)
				}
				if !strings.Contains(gotAuth, "algorithm=SHA-256") || !strings.Contains(gotAuth, `nonce="n-sha"`) {
					t.Fatalf("cfgAlg=%q order=%d: expected SHA-256 challenge selected, got %s", cfgAlg, idx, gotAuth)
				}
			}
		}
	})

	t.Run("rejects unsupported server algorithm", func(t *testing.T) {
		hits, _, _, err := doChallenge(t, "", []string{
			`Digest realm="r", nonce="n1", qop="auth", algorithm=SHA-512`,
		})
		if err == nil {
			t.Fatal("expected unsupported algorithm error, got nil")
		}
		if hits != 1 {
			t.Fatalf("expected 1 hit (no retry), got %d", hits)
		}
	})

	t.Run("chooseDigestQop enforces auth/auth-int allowlist", func(t *testing.T) {
		validCases := []struct {
			serverQop string
			prefQop   string
			want      string
		}{
			{"", "", ""},
			{"auth, auth-int", "", "auth"},
			{"auth, auth-int", "auth-int", "auth-int"},
			{"evil, auth-int", "", "auth-int"},
			{"auth, auth-int", "evil", "auth"},
		}
		for _, tc := range validCases {
			got, err := chooseDigestQop(tc.serverQop, tc.prefQop)
			if err != nil || got != tc.want {
				t.Fatalf("chooseDigestQop(%q, %q) = (%q, %v), want (%q, nil)", tc.serverQop, tc.prefQop, got, err, tc.want)
			}
		}

		for _, invalidQop := range []string{"evil", "auth-conf", "auth\r\nX-Injected: 1", ", ,"} {
			if got, err := chooseDigestQop(invalidQop, ""); err == nil {
				t.Fatalf("chooseDigestQop(%q) succeeded with %q, expected error", invalidQop, got)
			}
		}
	})

	t.Run("rejects invalid server qop in roundTripDigest and BuildDigestAuthorization", func(t *testing.T) {
		for _, badQop := range []string{"evil\r\nX-Injected: 1", "auth-conf"} {
			hits, _, _, err := doChallenge(t, "SHA-256", []string{
				fmt.Sprintf(`Digest realm="r", nonce="n1", qop="%s", algorithm=SHA-256`, badQop),
			})
			if err == nil {
				t.Fatalf("server qop=%q: expected error, got nil", badQop)
			}
			if hits != 1 {
				t.Fatalf("server qop=%q: expected 1 hit (no retry), got %d", badQop, hits)
			}
		}

		if _, _, err := BuildDigestAuthorization(DigestParams{
			Username: "u",
			Password: "p",
			Realm:    "r",
			Nonce:    "n",
			Qop:      "evil\r\nX-Injected: 1",
		}); err == nil {
			t.Fatal("expected BuildDigestAuthorization to reject invalid Qop")
		}
	})

	t.Run("splits multiple Digest challenges in a single combined WWW-Authenticate header", func(t *testing.T) {
		combined := []string{
			`Basic realm="b", Digest realm="r1", nonce="n-sha", qop="auth, auth-int", algorithm=SHA-256, Digest realm="r2", nonce="n-md5", qop="auth", algorithm=MD5`,
			`Digest realm="r2", nonce="n-md5", qop="auth", algorithm=MD5, Digest realm="r1", nonce="n-sha", qop="auth, auth-int", algorithm=SHA-256`,
		}
		for _, cfgAlg := range []string{"SHA-256", ""} {
			for idx, hdr := range combined {
				hits, gotAuth, status, err := doChallenge(t, cfgAlg, []string{hdr})
				if err != nil || status != http.StatusOK || hits != 2 {
					t.Fatalf("cfgAlg=%q combined[%d]: expected success, got hits=%d status=%d err=%v", cfgAlg, idx, hits, status, err)
				}
				if !strings.Contains(gotAuth, `realm="r1"`) || !strings.Contains(gotAuth, `nonce="n-sha"`) || !strings.Contains(gotAuth, "algorithm=SHA-256") {
					t.Fatalf("cfgAlg=%q combined[%d]: expected r1/SHA-256 challenge without parameter mixing, got %s", cfgAlg, idx, gotAuth)
				}
			}
		}
	})

	t.Run("rejects implicit MD5 omitted algorithm under SHA-256 and prefers explicit SHA-256", func(t *testing.T) {
		hits, _, _, err := doChallenge(t, "SHA-256", []string{
			`Digest realm="r", nonce="n-implicit", qop="auth"`,
		})
		if err == nil || hits != 1 {
			t.Fatalf("expected omitted algorithm rejected under SHA-256 with 1 hit, got hits=%d err=%v", hits, err)
		}

		hits, gotAuth, status, err := doChallenge(t, "SHA-256", []string{
			`Digest realm="r-imp", nonce="n-imp", qop="auth"`,
			`Digest realm="r-sha", nonce="n-sha", qop="auth", algorithm=SHA-256`,
		})
		if err != nil || status != http.StatusOK || hits != 2 {
			t.Fatalf("expected fallback to explicit SHA-256 challenge, got hits=%d status=%d err=%v", hits, status, err)
		}
		if !strings.Contains(gotAuth, `nonce="n-sha"`) || !strings.Contains(gotAuth, "algorithm=SHA-256") {
			t.Fatalf("expected explicit SHA-256 challenge selected, got %s", gotAuth)
		}
	})

	t.Run("rejects stripping -SESS when -SESS is explicitly configured", func(t *testing.T) {
		for _, tc := range []struct {
			cfgAlg string
			hdr    string
		}{
			{"SHA-256-SESS", `Digest realm="r", nonce="n1", qop="auth", algorithm=SHA-256`},
			{"SHA-256-SESS", `Digest realm="r", nonce="n1", qop="auth"`},
			{"MD5-SESS", `Digest realm="r", nonce="n1", qop="auth", algorithm=MD5`},
			{"MD5-SESS", `Digest realm="r", nonce="n1", qop="auth"`},
		} {
			hits, _, _, err := doChallenge(t, tc.cfgAlg, []string{tc.hdr})
			if err == nil || hits != 1 {
				t.Fatalf("cfgAlg=%s hdr=%q: expected -SESS downgrade rejection with 1 hit, got hits=%d err=%v", tc.cfgAlg, tc.hdr, hits, err)
			}
		}
	})

	t.Run("handles mixed-case cfgAlg, unsupported cfgAlg, direct applyDigest, and auth-int retry", func(t *testing.T) {
		// 小文字混在 sha-256 -> md5 ダウングレード拒否
		if hits, _, _, err := doChallenge(t, "sha-256", []string{
			`Digest realm="r", nonce="n1", qop="auth", algorithm=md5`,
		}); err == nil || hits != 1 {
			t.Fatalf("expected lowercase sha-256 -> md5 rejected with 1 hit, got hits=%d err=%v", hits, err)
		}

		// ユーザー指定が未対応アルゴリズムの場合も拒否
		if hits, _, _, err := doChallenge(t, "SHA-512", []string{
			`Digest realm="r", nonce="n1", qop="auth", algorithm=SHA-256`,
		}); err == nil || hits != 1 {
			t.Fatalf("expected unsupported cfgAlg SHA-512 rejected with 1 hit, got hits=%d err=%v", hits, err)
		}

		// nonce 事前設定の直接 applyDigest パスでも不正 qop / algorithm を拒否
		for _, params := range []map[string]string{
			{"username": "u", "password": "p", "nonce": "pre", "qop": "auth-conf"},
			{"username": "u", "password": "p", "nonce": "pre", "algorithm": "SHA-512"},
		} {
			if _, err := ApplyWithContext(&Config{Type: "digest", Params: params}, nil, RequestContext{Method: "GET", URL: "https://example.com/"}); err == nil {
				t.Fatalf("expected direct applyDigest to reject %+v", params)
			}
		}

		// qop="auth-int" のみのサーバーに対してボディハッシュ付きリトライが成功すること
		var hits atomic.Int32
		var gotAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := hits.Add(1)
			if n == 1 {
				w.Header().Set("WWW-Authenticate", `Digest realm="api", nonce="nonce-int", qop="auth-int", algorithm=SHA-256`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			gotAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		rt := NewChallengeRoundTripper(http.DefaultTransport, &Config{
			Type: "digest",
			Params: map[string]string{
				"username":  "alice",
				"password":  "secret",
				"algorithm": "SHA-256",
				"cnonce":    "fixedcnonce",
			},
		}, vars.NewResolver(nil, nil, nil, nil))
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/upload", strings.NewReader(`{"hello":"world"}`))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := (&http.Client{Transport: rt}).Do(req)
		if err != nil {
			t.Fatalf("auth-int challenge retry failed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || hits.Load() != 2 || !strings.Contains(gotAuth, "qop=auth-int") {
			t.Fatalf("unexpected auth-int retry result: status=%d hits=%d auth=%s", resp.StatusCode, hits.Load(), gotAuth)
		}
		_, wantResp, err := BuildDigestAuthorization(DigestParams{
			Username:  "alice",
			Password:  "secret",
			Realm:     "api",
			Nonce:     "nonce-int",
			Algorithm: "SHA-256",
			Qop:       "auth-int",
			NC:        "00000001",
			CNonce:    "fixedcnonce",
			Method:    http.MethodPost,
			URI:       "/upload",
			Body:      []byte(`{"hello":"world"}`),
		})
		if err != nil || !strings.Contains(gotAuth, `response="`+wantResp+`"`) {
			t.Fatalf("expected auth-int body digest match %s, got %s (err=%v)", wantResp, gotAuth, err)
		}
	})
}

func TestCryptoRandFailClosedAndFormat(t *testing.T) {
	// NOTE: パッケージグローバル変数 randRead を差し替えるため t.Parallel() とは併用しないこと
	uuidRe := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	hexRe := regexp.MustCompile(`^[0-9a-f]{32}$`)

	// 正常系: フォーマット・一意性の確認
	h1, err := randomHex(16)
	if err != nil {
		t.Fatalf("randomHex 1 failed: %v", err)
	}
	h2, err := randomHex(16)
	if err != nil {
		t.Fatalf("randomHex 2 failed: %v", err)
	}
	if !hexRe.MatchString(h1) || !hexRe.MatchString(h2) || h1 == h2 {
		t.Fatalf("unexpected randomHex outputs: h1=%q h2=%q", h1, h2)
	}

	u1, err := newEdgeGridUUIDv4()
	if err != nil {
		t.Fatalf("newEdgeGridUUIDv4 1 failed: %v", err)
	}
	u2, err := newEdgeGridUUIDv4()
	if err != nil {
		t.Fatalf("newEdgeGridUUIDv4 2 failed: %v", err)
	}
	if !uuidRe.MatchString(u1) || !uuidRe.MatchString(u2) || u1 == u2 {
		t.Fatalf("unexpected newEdgeGridUUIDv4 outputs: u1=%q u2=%q", u1, u2)
	}

	ch := &NTLMChallenge{ServerChallenge: [8]byte{1, 2, 3, 4, 5, 6, 7, 8}}
	msg1, err := BuildNTLMType3Message(ch, "alice", "pass", "", "WS", time.Now(), nil)
	if err != nil || msg1 == "" {
		t.Fatalf("BuildNTLMType3Message 1 failed: err=%v msg=%q", err, msg1)
	}
	msg2, err := BuildNTLMType3Message(ch, "alice", "pass", "", "WS", time.Now(), []byte{1, 2, 3}) // len != 8 は乱数生成へフォールバックせず乱数生成を行う
	if err != nil || msg2 == "" || msg1 == msg2 {
		t.Fatalf("expected distinct NTLM Type3 messages, got msg1=%q msg2=%q err=%v", msg1, msg2, err)
	}

	// 異常系: randRead のエラー返却および部分読み取り (n < len(b)) の双方でタイムスタンプ等へフォールバックせず error 返却すること
	orig := randRead
	defer func() { randRead = orig }()

	failureModes := []struct {
		name string
		fn   func([]byte) (int, error)
	}{
		{
			name: "error",
			fn: func([]byte) (int, error) {
				return 0, errors.New("mock entropy failure")
			},
		},
		{
			name: "short_read",
			fn: func(b []byte) (int, error) {
				if len(b) > 1 {
					return len(b) - 1, nil
				}
				return 0, nil
			},
		},
	}

	for _, fm := range failureModes {
		randRead = fm.fn

		if got, err := randomHex(16); err == nil || got != "" {
			t.Fatalf("%s randomHex: expected error, got got=%q err=%v", fm.name, got, err)
		}
		if got, err := newEdgeGridUUIDv4(); err == nil || got != "" {
			t.Fatalf("%s newEdgeGridUUIDv4: expected error, got got=%q err=%v", fm.name, got, err)
		}

		for _, cc := range [][]byte{nil, {1, 2, 3}} {
			if msgErr, err := BuildNTLMType3Message(ch, "alice", "pass", "", "WS", time.Now(), cc); err == nil || msgErr != "" {
				t.Fatalf("%s BuildNTLMType3Message(len=%d): expected error, got msg=%q err=%v", fm.name, len(cc), msgErr, err)
			}
		}

		if _, _, err := BuildDigestAuthorization(DigestParams{
			Username:  "alice",
			Password:  "secret",
			Realm:     "api",
			Nonce:     "srvnonce",
			Algorithm: "SHA-256",
			Qop:       "auth",
			Method:    "GET",
			URI:       "/v1",
		}); err == nil {
			t.Fatalf("%s BuildDigestAuthorization: expected error when randRead fails", fm.name)
		}

		publicConfigs := []struct {
			name string
			cfg  *Config
		}{
			{
				name: "hawk",
				cfg: &Config{
					Type: "hawk",
					Params: map[string]string{
						"authId":    "id",
						"authKey":   "key",
						"algorithm": "sha256",
						"timestamp": "1700000000",
					},
				},
			},
			{
				name: "oauth1",
				cfg: &Config{
					Type: "oauth1",
					Params: map[string]string{
						"consumerKey":    "ck",
						"consumerSecret": "cs",
						"timestamp":      "1700000000",
					},
				},
			},
			{
				name: "edgegrid",
				cfg: &Config{
					Type: "edgegrid",
					Params: map[string]string{
						"accessToken":  "at",
						"clientToken":  "ct",
						"clientSecret": "cs",
						"baseUri":      "https://api.example.com",
						"timestamp":    "20260101T12:00:00+0000",
					},
				},
			},
		}
		for _, tc := range publicConfigs {
			if _, err := ApplyWithContext(tc.cfg, nil, RequestContext{Method: "GET", URL: "https://api.example.com/res"}); err == nil {
				t.Fatalf("%s ApplyWithContext(%s): expected error when randRead fails", fm.name, tc.name)
			}
		}
	}
}
