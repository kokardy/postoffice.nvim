package curlgen

import (
	"fmt"
	"net/textproto"
	"sort"
	"strings"

	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
)

// Generate は TOML テキストと指定インデックスからシェルエスケープ済みの curl コマンド文字列を生成する。
func Generate(tomlText string, opts httpexec.Options, maskSecrets bool) (string, error) {
	resolved, err := httpexec.ResolveRequest(tomlText, opts)
	if err != nil {
		return "", err
	}

	mask := func(s string) string {
		if !maskSecrets || resolved.Resolver == nil {
			return s
		}
		return resolved.Resolver.Mask(s)
	}

	ppb := resolved.ProtocolProfileBehavior

	var parts []string
	parts = append(parts, "curl")

	if opts.Insecure || (ppb != nil && ppb.StrictSSL != nil && !*ppb.StrictSSL) {
		parts = append(parts, "-k")
	}

	if ppb != nil && ppb.FollowRedirects != nil && *ppb.FollowRedirects {
		parts = append(parts, "-L")
	}

	method := strings.ToUpper(resolved.Method)
	if method == "" {
		method = "GET"
	}
	if method != "GET" || resolved.BodyMode != "" {
		parts = append(parts, "-X "+shellQuote(method))
	}

	if ppb != nil && len(ppb.DisabledSystemHeaders) > 0 {
		dshKeys := make([]string, 0, len(ppb.DisabledSystemHeaders))
		for k, disabled := range ppb.DisabledSystemHeaders {
			if !disabled {
				continue
			}
			canon := textproto.CanonicalMIMEHeaderKey(k)
			if resolved.ExplicitHeaderKeys != nil && resolved.ExplicitHeaderKeys[canon] {
				continue
			}
			dshKeys = append(dshKeys, canon)
		}
		sort.Strings(dshKeys)
		for _, k := range dshKeys {
			parts = append(parts, "-H "+shellQuote(k+":"))
		}
	}

	for _, h := range resolved.Headers {
		parts = append(parts, "-H "+shellQuote(mask(h.Key)+": "+mask(h.Value)))
	}

	switch resolved.BodyMode {
	case "raw", "graphql":
		parts = append(parts, "--data-raw "+shellQuote(mask(resolved.RawBody)))
	case "urlencoded":
		for _, kv := range resolved.URLEncoded {
			parts = append(parts, "--data-urlencode "+shellQuote(mask(kv.Key)+"="+mask(kv.Value)))
		}
	case "formdata":
		for _, fd := range resolved.FormParts {
			if fd.FilePath != "" {
				val := fmt.Sprintf("%s=@%s", mask(fd.Key), mask(fd.FilePath))
				if fd.ContentType != "" {
					val += ";type=" + mask(fd.ContentType)
				}
				parts = append(parts, "-F "+shellQuote(val))
			} else {
				val := fmt.Sprintf("%s=%s", mask(fd.Key), mask(fd.Value))
				if fd.ContentType != "" {
					val += ";type=" + mask(fd.ContentType)
				}
				parts = append(parts, "-F "+shellQuote(val))
			}
		}
	case "file":
		parts = append(parts, "--data-binary "+shellQuote("@"+mask(resolved.FileSrc)))
	}

	parts = append(parts, shellQuote(mask(resolved.URL)))

	if len(parts) <= 2 {
		return strings.Join(parts, " "), nil
	}
	var b strings.Builder
	for i, p := range parts {
		if i == 0 {
			b.WriteString(p)
			continue
		}
		b.WriteString(" \\\n  ")
		b.WriteString(p)
	}
	return b.String(), nil
}

// shellQuote は POSIX シェル向けに文字列をシングルクォートで安全にエスケープする。
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
