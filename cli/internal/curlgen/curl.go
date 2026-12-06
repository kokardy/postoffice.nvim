package curlgen

import (
	"fmt"
	"strings"

	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
)

// Generate は TOML テキストと指定インデックスからシェルエスケープ済みの curl コマンド文字列を生成する。
func Generate(tomlText string, opts httpexec.Options, maskSecrets bool) (string, error) {
	opts.SkipBodyMaterialization = true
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
	expand := func(s string) string {
		if resolved.Resolver == nil {
			return s
		}
		v, _ := resolved.Resolver.Expand(s)
		return v
	}

	var parts []string
	parts = append(parts, "curl")

	if opts.Insecure {
		parts = append(parts, "-k")
	}

	method := strings.ToUpper(resolved.Method)
	if method == "" {
		method = "GET"
	}
	if method != "GET" || resolved.BodyMode != "" {
		parts = append(parts, "-X "+shellQuote(method))
	}

	if resolved.EffectiveAuth != nil {
		switch strings.ToLower(strings.TrimSpace(resolved.EffectiveAuth.Type)) {
		case "digest":
			if resolved.AppliedAuth == nil {
				user := expand(resolved.EffectiveAuth.Params["username"])
				pass := expand(resolved.EffectiveAuth.Params["password"])
				if user != "" || pass != "" {
					passOut := pass
					if maskSecrets && passOut != "" {
						passOut = "********"
					}
					parts = append(parts, "--digest", "-u "+shellQuote(mask(user)+":"+passOut))
				}
			}
		case "ntlm":
			user := expand(resolved.EffectiveAuth.Params["username"])
			pass := expand(resolved.EffectiveAuth.Params["password"])
			domain := expand(resolved.EffectiveAuth.Params["domain"])
			if domain == "" {
				if idx := strings.Index(user, `\`); idx > 0 {
					domain = user[:idx]
					user = user[idx+1:]
				}
			}
			if user != "" || pass != "" || domain != "" {
				userOut := mask(user)
				if domain != "" {
					userOut = mask(domain) + `\` + userOut
				}
				passOut := pass
				if maskSecrets && passOut != "" {
					passOut = "********"
				}
				parts = append(parts, "--ntlm", "-u "+shellQuote(userOut+":"+passOut))
			}
		}
	}

	hasCT := false
	for _, h := range resolved.Headers {
		if strings.EqualFold(h.Key, "Content-Type") {
			hasCT = true
		}
		parts = append(parts, "-H "+shellQuote(mask(h.Key)+": "+mask(h.Value)))
	}
	if resolved.SignedBody != nil && resolved.SignedContentType != "" && !hasCT {
		parts = append(parts, "-H "+shellQuote("Content-Type: "+mask(resolved.SignedContentType)))
	}

	switch resolved.BodyMode {
	case "raw", "graphql":
		parts = append(parts, "--data-raw "+shellQuote(mask(resolved.RawBody)))
	case "urlencoded":
		if resolved.SignedBody != nil {
			parts = append(parts, "--data-raw "+shellQuote(mask(string(resolved.SignedBody))))
		} else {
			for _, kv := range resolved.URLEncoded {
				parts = append(parts, "--data-urlencode "+shellQuote(mask(kv.Key)+"="+mask(kv.Value)))
			}
		}
	case "formdata":
		if resolved.SignedBody != nil {
			parts = append(parts, "--data-binary "+shellQuote(mask(string(resolved.SignedBody))))
		} else {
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
