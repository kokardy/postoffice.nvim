package auth

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

func TestResolveEffective(t *testing.T) {
	reqBearer := &Config{Type: "bearer", Params: map[string]string{"token": "req-tok"}}
	nearFolderBasic := &Config{Type: "basic", Params: map[string]string{"username": "u", "password": "p"}}
	outerFolderAPIKey := &Config{Type: "apikey", Params: map[string]string{"key": "X-API-Key", "value": "k"}}
	colBearer := &Config{Type: "bearer", Params: map[string]string{"token": "col-tok"}}
	noauth := &Config{Type: "noauth"}
	emptyType := &Config{Type: ""}

	tests := []struct {
		name           string
		reqAuth        *Config
		folderAuths    []*Config
		collectionAuth *Config
		want           *Config
	}{
		{
			name:           "request auth wins over folder and collection",
			reqAuth:        reqBearer,
			folderAuths:    []*Config{outerFolderAPIKey, nearFolderBasic},
			collectionAuth: colBearer,
			want:           reqBearer,
		},
		{
			name:           "nearest parent folder auth wins over outer folder and collection",
			reqAuth:        nil,
			folderAuths:    []*Config{outerFolderAPIKey, nearFolderBasic},
			collectionAuth: colBearer,
			want:           nearFolderBasic,
		},
		{
			name:           "outer folder auth used when nearest folder and request are empty",
			reqAuth:        emptyType,
			folderAuths:    []*Config{outerFolderAPIKey, nil, emptyType},
			collectionAuth: colBearer,
			want:           outerFolderAPIKey,
		},
		{
			name:           "collection auth used as fallback skipping nil and empty folders",
			reqAuth:        nil,
			folderAuths:    []*Config{nil, emptyType},
			collectionAuth: colBearer,
			want:           colBearer,
		},
		{
			name:           "returns nil when all auth configs are nil or empty",
			reqAuth:        emptyType,
			folderAuths:    []*Config{nil, emptyType},
			collectionAuth: emptyType,
			want:           nil,
		},
		{
			name:           "request noauth stops inheritance",
			reqAuth:        noauth,
			folderAuths:    []*Config{outerFolderAPIKey, nearFolderBasic},
			collectionAuth: colBearer,
			want:           nil,
		},
		{
			name:           "nearest folder noauth stops inheritance from outer folder and collection",
			reqAuth:        nil,
			folderAuths:    []*Config{outerFolderAPIKey, noauth},
			collectionAuth: colBearer,
			want:           nil,
		},
		{
			name:           "outer folder noauth stops inheritance from collection when inner is empty",
			reqAuth:        emptyType,
			folderAuths:    []*Config{noauth, nil, emptyType},
			collectionAuth: colBearer,
			want:           nil,
		},
		{
			name:           "collection noauth returns nil",
			reqAuth:        nil,
			folderAuths:    nil,
			collectionAuth: noauth,
			want:           nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveEffective(tc.reqAuth, tc.folderAuths, tc.collectionAuth)
			if got != tc.want {
				t.Fatalf("ResolveEffective() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func newTestResolver() *vars.Resolver {
	env := &postman.Environment{
		Values: []postman.EnvVar{
			{Key: "plain_token", Value: "plain-abc", Type: "default", Enabled: true},
			{Key: "sec_token", Value: "secret-xyz", Type: "secret", Enabled: true},
			{Key: "sec_user", Value: "alice", Type: "secret", Enabled: true},
			{Key: "sec_pass", Value: "s3cr3t!", Type: "secret", Enabled: true},
			{Key: "plain_user", Value: "bob", Type: "default", Enabled: true},
			{Key: "plain_pass", Value: "pw123", Type: "default", Enabled: true},
			{Key: "sec_apikey", Value: "key-999", Type: "secret", Enabled: true},
			{Key: "sec_keyname", Value: "X-Secret-Key", Type: "secret", Enabled: true},
			{Key: "empty_val", Value: "", Type: "default", Enabled: true},
		},
	}
	return vars.NewResolver(nil, nil, nil, env)
}

func TestApplyNilNoauthAndUnknown(t *testing.T) {
	r := newTestResolver()

	for _, cfg := range []*Config{
		nil,
		{Type: ""},
		{Type: "noauth"},
		{Type: "unknown_scheme", Params: map[string]string{"token": "tok"}},
		{Type: "digest", Params: map[string]string{"username": "u"}},
		{Type: "ntlm", Params: map[string]string{"username": "u"}},
	} {
		applied, err := Apply(cfg, r)
		if err != nil {
			t.Fatalf("Apply(%+v) returned unexpected error: %v", cfg, err)
		}
		if applied != nil {
			t.Fatalf("Apply(%+v) = %+v, want nil", cfg, applied)
		}
	}
}

func TestApplyBearer(t *testing.T) {
	t.Run("plain token", func(t *testing.T) {
		r := newTestResolver()
		applied, err := Apply(&Config{
			Type:   "bearer",
			Params: map[string]string{"token": "{{plain_token}}"},
		}, r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if applied == nil || applied.HeaderKey != "Authorization" || applied.HeaderValue != "Bearer plain-abc" {
			t.Fatalf("unexpected applied result: %+v", applied)
		}
		if got := r.Mask(applied.HeaderValue); got != "Bearer ********" {
			t.Fatalf("plain bearer token should be masked unconditionally, got %q", got)
		}
	})

	t.Run("secret token registers derived secret", func(t *testing.T) {
		r := newTestResolver()
		applied, err := Apply(&Config{
			Type:   "bearer",
			Params: map[string]string{"token": "prefix-{{sec_token}}"},
		}, r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if applied == nil || applied.HeaderKey != "Authorization" || applied.HeaderValue != "Bearer prefix-secret-xyz" {
			t.Fatalf("unexpected applied result: %+v", applied)
		}
		if got := r.Mask(applied.HeaderValue); got != "Bearer ********" {
			t.Fatalf("expected full expanded token masked, got %q", got)
		}
	})

	t.Run("empty token returns nil", func(t *testing.T) {
		r := newTestResolver()
		for _, raw := range []string{"", "{{empty_val}}"} {
			applied, err := Apply(&Config{
				Type:   "bearer",
				Params: map[string]string{"token": raw},
			}, r)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if applied != nil {
				t.Fatalf("expected nil for empty token %q, got %+v", raw, applied)
			}
		}
	})
}

func TestApplyBasic(t *testing.T) {
	t.Run("plain credentials", func(t *testing.T) {
		r := newTestResolver()
		applied, err := Apply(&Config{
			Type: "basic",
			Params: map[string]string{
				"username": "{{plain_user}}",
				"password": "{{plain_pass}}",
			},
		}, r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantEncoded := base64.StdEncoding.EncodeToString([]byte("bob:pw123"))
		if applied == nil || applied.HeaderKey != "Authorization" || applied.HeaderValue != "Basic "+wantEncoded {
			t.Fatalf("unexpected applied result: %+v", applied)
		}
		if got := r.Mask(applied.HeaderValue); got != "Basic ********" {
			t.Fatalf("plain basic auth should be masked unconditionally, got %q", got)
		}
		if got := r.Mask("user=bob pass=pw123"); got != "user=bob pass=********" {
			t.Fatalf("expected non-secret username preserved and password masked, got %q", got)
		}
	})

	t.Run("secret password registers base64 secret", func(t *testing.T) {
		r := newTestResolver()
		applied, err := Apply(&Config{
			Type: "basic",
			Params: map[string]string{
				"username": "{{plain_user}}",
				"password": "{{sec_pass}}",
			},
		}, r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantEncoded := base64.StdEncoding.EncodeToString([]byte("bob:s3cr3t!"))
		if applied == nil || applied.HeaderValue != "Basic "+wantEncoded {
			t.Fatalf("unexpected applied result: %+v", applied)
		}
		if got := r.Mask(applied.HeaderValue); got != "Basic ********" {
			t.Fatalf("expected base64 secret masked, got %q", got)
		}
	})

	t.Run("secret username only registers base64 secret", func(t *testing.T) {
		r := newTestResolver()
		applied, err := Apply(&Config{
			Type: "basic",
			Params: map[string]string{
				"username": "{{sec_user}}",
				"password": "",
			},
		}, r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantEncoded := base64.StdEncoding.EncodeToString([]byte("alice:"))
		if applied == nil || applied.HeaderValue != "Basic "+wantEncoded {
			t.Fatalf("unexpected applied result: %+v", applied)
		}
		if got := r.Mask(applied.HeaderValue); got != "Basic ********" {
			t.Fatalf("expected base64 secret masked, got %q", got)
		}
	})

	t.Run("both empty returns nil", func(t *testing.T) {
		r := newTestResolver()
		applied, err := Apply(&Config{
			Type: "basic",
			Params: map[string]string{
				"username": "{{empty_val}}",
				"password": "",
			},
		}, r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if applied != nil {
			t.Fatalf("expected nil when both username and password are empty, got %+v", applied)
		}
	})
}

func TestApplyAPIKey(t *testing.T) {
	t.Run("in header explicit and default", func(t *testing.T) {
		for _, inVal := range []string{"", "header", "  HEADER "} {
			r := newTestResolver()
			applied, err := Apply(&Config{
				Type: "apikey",
				Params: map[string]string{
					"key":   "X-Api-Key",
					"value": "val-123",
					"in":    inVal,
				},
			}, r)
			if err != nil {
				t.Fatalf("unexpected error for in=%q: %v", inVal, err)
			}
			if applied == nil || applied.HeaderKey != "X-Api-Key" || applied.HeaderValue != "val-123" {
				t.Fatalf("unexpected header applied for in=%q: %+v", inVal, applied)
			}
			if got := r.Mask(applied.HeaderValue); got != "********" {
				t.Fatalf("expected literal apikey value masked unconditionally, got %q", got)
			}
			if applied.QueryKey != "" || applied.QueryValue != "" {
				t.Fatalf("unexpected query fields for in=%q: %+v", inVal, applied)
			}
		}
	})

	t.Run("in query", func(t *testing.T) {
		r := newTestResolver()
		applied, err := Apply(&Config{
			Type: "apikey",
			Params: map[string]string{
				"key":   "api_key",
				"value": "token-{{sec_apikey}}",
				"in":    " Query ",
			},
		}, r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if applied == nil || applied.QueryKey != "api_key" || applied.QueryValue != "token-key-999" {
			t.Fatalf("unexpected query applied: %+v", applied)
		}
		if applied.HeaderKey != "" || applied.HeaderValue != "" {
			t.Fatalf("unexpected header fields: %+v", applied)
		}
		if got := r.Mask(applied.QueryValue); got != "********" {
			t.Fatalf("expected expanded apikey value masked, got %q", got)
		}
	})

	t.Run("secret key registers value as secret", func(t *testing.T) {
		r := newTestResolver()
		applied, err := Apply(&Config{
			Type: "apikey",
			Params: map[string]string{
				"key":   "{{sec_keyname}}",
				"value": "derived-val",
				"in":    "header",
			},
		}, r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if applied == nil || applied.HeaderKey != "X-Secret-Key" || applied.HeaderValue != "derived-val" {
			t.Fatalf("unexpected applied: %+v", applied)
		}
		masked := r.Mask(applied.HeaderKey + ": " + applied.HeaderValue)
		if strings.Contains(masked, "X-Secret-Key") || strings.Contains(masked, "derived-val") {
			t.Fatalf("expected both key and derived value masked, got %q", masked)
		}
	})

	t.Run("empty key returns nil", func(t *testing.T) {
		r := newTestResolver()
		applied, err := Apply(&Config{
			Type: "apikey",
			Params: map[string]string{
				"key":   "{{empty_val}}",
				"value": "some-val",
			},
		}, r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if applied != nil {
			t.Fatalf("expected nil for empty apikey key, got %+v", applied)
		}
	})

	t.Run("static oauth2 accessToken masked unconditionally", func(t *testing.T) {
		r := newTestResolver()
		applied, err := Apply(&Config{
			Type: "oauth2",
			Params: map[string]string{
				"accessToken": "literal-oauth-tok",
			},
		}, r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := r.Mask(applied.HeaderValue); got != "Bearer ********" {
			t.Fatalf("expected static oauth2 accessToken masked unconditionally, got %q", got)
		}
	})
}
