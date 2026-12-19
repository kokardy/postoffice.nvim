package curlgen

import (
	"fmt"
	"net/textproto"
	"net/url"
	"runtime"
	"sort"
	"strings"

	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

type curlMaskedError struct {
	msg string
	err error
}

func (e *curlMaskedError) Error() string { return e.msg }
func (e *curlMaskedError) Unwrap() error { return e.err }

// Generate は TOML テキストと指定インデックスからシェルエスケープ済みの curl コマンド文字列を生成する。
func Generate(tomlText string, opts httpexec.Options, maskSecrets bool) (out string, retErr error) {
	var resolver *vars.Resolver
	defer func() {
		if retErr != nil && resolver != nil {
			if masked := resolver.Mask(retErr.Error()); masked != retErr.Error() {
				retErr = &curlMaskedError{msg: masked, err: retErr}
			}
		}
	}()

	shellKind, err := resolveShell(opts.CurlShell)
	if err != nil {
		return "", err
	}

	opts.SkipBodyMaterialization = true
	if !opts.AllowCurlSideEffects {
		opts.DisableScripts = true
		opts.DisableNetworkAuth = true
	}
	resolved, err := httpexec.ResolveRequest(tomlText, opts)
	if err != nil {
		return "", err
	}
	resolver = resolved.Resolver

	alwaysMask := func(s string) string {
		if resolved.Resolver == nil {
			return s
		}
		return resolved.Resolver.Mask(s)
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

	quote := quotePOSIX
	bin := "curl"
	lineCont := " \\\n  "
	if shellKind == "powershell" {
		quote = quotePowerShell
		bin = "curl.exe"
		lineCont = " `\n  "
	}

	ppb := resolved.ProtocolProfileBehavior

	var parts []string
	parts = append(parts, bin+" -g")

	if skipVerify, _ := httpexec.EffectiveInsecureSkipVerify(opts, ppb); skipVerify {
		parts = append(parts, "-k")
	}

	if ppb != nil && ppb.FollowRedirects != nil && *ppb.FollowRedirects {
		parts = append(parts, "-L")
	}

	method := strings.ToUpper(strings.TrimSpace(resolved.Method))
	if method == "" {
		method = "GET"
	}
	if !isValidHTTPToken(method) {
		return "", fmt.Errorf("cannot generate curl command for invalid HTTP method: %q", alwaysMask(method))
	}
	if method != "GET" || resolved.BodyMode != "" {
		parts = append(parts, "-X "+quote(method))
	}

	dshDisabled := make(map[string]bool)
	if ppb != nil && len(ppb.DisabledSystemHeaders) > 0 {
		dshKeys := make([]string, 0, len(ppb.DisabledSystemHeaders))
		for k, disabled := range ppb.DisabledSystemHeaders {
			if !disabled {
				continue
			}
			canon := textproto.CanonicalMIMEHeaderKey(k)
			if !isValidHTTPToken(canon) {
				return "", fmt.Errorf("cannot generate curl command for invalid system header name: %q", alwaysMask(k))
			}
			dshDisabled[canon] = true
			if resolved.ExplicitHeaderKeys != nil && resolved.ExplicitHeaderKeys[canon] {
				continue
			}
			dshKeys = append(dshKeys, canon)
		}
		sort.Strings(dshKeys)
		for _, k := range dshKeys {
			parts = append(parts, "-H "+quote(k+":"))
		}
	}

	if resolved.EffectiveAuth != nil {
		switch strings.ToLower(strings.TrimSpace(resolved.EffectiveAuth.Type)) {
		case "digest":
			if resolved.AppliedAuth == nil {
				user := expand(resolved.EffectiveAuth.Params["username"])
				pass := expand(resolved.EffectiveAuth.Params["password"])
				if user != "" || pass != "" {
					if hasForbiddenControl(user, false, false) || hasForbiddenControl(pass, false, false) {
						return "", fmt.Errorf("authentication credentials contain invalid control characters")
					}
					passOut := pass
					if maskSecrets && passOut != "" {
						passOut = "********"
					}
					userOut := mask(user)
					if hasForbiddenControl(userOut, false, false) {
						return "", fmt.Errorf("authentication credentials contain invalid control characters")
					}
					parts = append(parts, "--digest", "-u "+quote(userOut+":"+passOut))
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
				if hasForbiddenControl(user, false, false) || hasForbiddenControl(pass, false, false) || hasForbiddenControl(domain, false, false) {
					return "", fmt.Errorf("authentication credentials contain invalid control characters")
				}
				userOut := mask(user)
				if domain != "" {
					userOut = mask(domain) + `\` + userOut
				}
				if hasForbiddenControl(userOut, false, false) {
					return "", fmt.Errorf("authentication credentials contain invalid control characters")
				}
				passOut := pass
				if maskSecrets && passOut != "" {
					passOut = "********"
				}
				parts = append(parts, "--ntlm", "-u "+quote(userOut+":"+passOut))
			}
		}
	}

	hasCT := false
	for _, h := range resolved.Headers {
		if !isValidHTTPToken(h.Key) {
			return "", fmt.Errorf("cannot generate curl command for invalid header name: %q", alwaysMask(h.Key))
		}
		if hasForbiddenControl(h.Value, true, false) {
			return "", fmt.Errorf("header value (%s) contains invalid control characters or newlines", alwaysMask(h.Key))
		}
		keyOut := mask(h.Key)
		valOut := mask(h.Value)
		if !isValidHTTPToken(keyOut) || hasForbiddenControl(valOut, true, false) {
			return "", fmt.Errorf("masked header (%s) is invalid", alwaysMask(h.Key))
		}
		if strings.EqualFold(h.Key, "Content-Type") {
			hasCT = true
		}
		parts = append(parts, "-H "+quote(keyOut+": "+valOut))
	}
	if resolved.SignedBody != nil && resolved.SignedContentType != "" && !hasCT && !dshDisabled["Content-Type"] {
		if hasForbiddenControl(resolved.SignedContentType, false, false) {
			return "", fmt.Errorf("Content-Type contains invalid control characters")
		}
		ctOut := mask(resolved.SignedContentType)
		if hasForbiddenControl(ctOut, false, false) {
			return "", fmt.Errorf("Content-Type contains invalid control characters")
		}
		parts = append(parts, "-H "+quote("Content-Type: "+ctOut))
	}

	switch resolved.BodyMode {
	case "raw", "graphql":
		if hasForbiddenControl(resolved.RawBody, true, true) {
			return "", fmt.Errorf("request body contains disallowed control characters")
		}
		parts = append(parts, "--data-raw "+quote(mask(resolved.RawBody)))
	case "urlencoded":
		if resolved.SignedBody != nil {
			rawSigned := string(resolved.SignedBody)
			if hasForbiddenControl(rawSigned, true, true) {
				return "", fmt.Errorf("signed request body contains disallowed control characters")
			}
			parts = append(parts, "--data-raw "+quote(mask(rawSigned)))
		} else {
			for _, kv := range resolved.URLEncoded {
				if hasForbiddenControl(kv.Key, false, false) || hasForbiddenControl(kv.Value, true, true) {
					return "", fmt.Errorf("urlencoded parameter contains disallowed control characters")
				}
				keyOut := mask(kv.Key)
				valOut := mask(kv.Value)
				if keyOut == "" {
					parts = append(parts, "--data-raw "+quote("="+escapeQueryPreservingMask(valOut, maskSecrets)))
					continue
				}
				if needsURLEncodeKeyEscape(keyOut, maskSecrets) {
					keyOut = escapeQueryPreservingMask(keyOut, maskSecrets)
				}
				parts = append(parts, "--data-urlencode "+quote(keyOut+"="+valOut))
			}
		}
	case "formdata":
		if resolved.SignedBody != nil {
			rawSigned := string(resolved.SignedBody)
			if hasForbiddenControl(rawSigned, true, true) {
				return "", fmt.Errorf("signed multipart body contains disallowed control characters")
			}
			parts = append(parts, "--data-raw "+quote(mask(rawSigned)))
		} else {
			for _, fd := range resolved.FormParts {
				if fd.Key == "" || strings.ContainsAny(fd.Key, "=;\"") || hasForbiddenControl(fd.Key, false, false) {
					return "", fmt.Errorf("invalid formdata key name: %q", alwaysMask(fd.Key))
				}
				keyOut := mask(fd.Key)
				if keyOut == "" || strings.ContainsAny(keyOut, "=;\"") || hasForbiddenControl(keyOut, false, false) {
					return "", fmt.Errorf("invalid formdata key name: %q", alwaysMask(fd.Key))
				}
				ctOut := ""
				if fd.ContentType != "" {
					if strings.ContainsAny(fd.ContentType, ";\",") || hasForbiddenControl(fd.ContentType, false, false) {
						return "", fmt.Errorf("invalid formdata Content-Type: %q", alwaysMask(fd.ContentType))
					}
					ctOut = mask(fd.ContentType)
					if strings.ContainsAny(ctOut, ";\",") || hasForbiddenControl(ctOut, false, false) {
						return "", fmt.Errorf("invalid formdata Content-Type: %q", alwaysMask(fd.ContentType))
					}
				}
				if fd.FilePath != "" {
					if hasForbiddenControl(fd.FilePath, false, false) || strings.ContainsAny(fd.FilePath, ";\",") {
						return "", fmt.Errorf("formdata file path contains disallowed characters: %q", alwaysMask(fd.FilePath))
					}
					fileOut := mask(fd.FilePath)
					if hasForbiddenControl(fileOut, false, false) || strings.ContainsAny(fileOut, ";\",") {
						return "", fmt.Errorf("formdata file path contains disallowed characters: %q", alwaysMask(fd.FilePath))
					}
					val := fmt.Sprintf("%s=@%s", keyOut, fileOut)
					if ctOut != "" {
						val += ";type=" + ctOut
					}
					parts = append(parts, "-F "+quote(val))
				} else {
					if hasForbiddenControl(fd.Value, true, true) {
						return "", fmt.Errorf("formdata value contains disallowed control characters")
					}
					valOut := mask(fd.Value)
					if ctOut != "" {
						val := fmt.Sprintf(`%s="%s";type=%s`, keyOut, escapeCurlFormQuoted(valOut), ctOut)
						parts = append(parts, "-F "+quote(val))
					} else {
						parts = append(parts, "--form-string "+quote(keyOut+"="+valOut))
					}
				}
			}
		}
	case "file":
		if strings.TrimSpace(resolved.FileSrc) == "" {
			return "", fmt.Errorf("src is not specified for body.mode = \"file\"")
		}
		if hasForbiddenControl(resolved.FileSrc, false, false) {
			return "", fmt.Errorf("file path contains invalid control characters")
		}
		fileOut := mask(resolved.FileSrc)
		if hasForbiddenControl(fileOut, false, false) {
			return "", fmt.Errorf("file path contains invalid control characters")
		}
		parts = append(parts, "--data-binary "+quote("@"+fileOut))
	}

	if err := validateURL(resolved.URL, alwaysMask); err != nil {
		return "", err
	}
	maskedURL := mask(resolved.URL)
	if hasForbiddenControl(maskedURL, false, false) {
		return "", fmt.Errorf("URL contains invalid control characters")
	}
	parts = append(parts, "-- "+quote(maskedURL))

	if len(parts) <= 2 {
		return strings.Join(parts, " "), nil
	}
	var b strings.Builder
	for i, p := range parts {
		if i == 0 {
			b.WriteString(p)
			continue
		}
		b.WriteString(lineCont)
		b.WriteString(p)
	}
	return b.String(), nil
}

func resolveShell(shell string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case "", "auto":
		if runtime.GOOS == "windows" {
			return "powershell", nil
		}
		return "posix", nil
	case "posix":
		return "posix", nil
	case "powershell":
		return "powershell", nil
	default:
		return "", fmt.Errorf("unsupported shell type (%q): specify auto, posix, or powershell (cmd.exe is unsupported due to unsafe escaping)", shell)
	}
}

func validateURL(rawURL string, mask func(string) string) error {
	if mask == nil {
		mask = func(s string) string { return s }
	}
	if rawURL == "" {
		return fmt.Errorf("URL is empty")
	}
	if strings.HasPrefix(rawURL, "-") {
		return fmt.Errorf("URL starting with '-' is rejected: %q", mask(rawURL))
	}
	if hasForbiddenControl(rawURL, false, false) || strings.ContainsAny(rawURL, " \t") {
		return fmt.Errorf("URL contains invalid whitespace, control characters, or newlines")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("failed to parse URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("unsupported URL scheme (only http/https supported): %q", mask(u.Scheme))
	}
	if u.Hostname() == "" {
		return fmt.Errorf("URL does not contain a host: %q", mask(rawURL))
	}
	return nil
}

func isValidHTTPToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		default:
			return false
		}
	}
	return true
}

func hasForbiddenControl(s string, allowTab bool, allowNewline bool) bool {
	for _, r := range s {
		if r == '\t' && allowTab {
			continue
		}
		if (r == '\n' || r == '\r') && allowNewline {
			continue
		}
		if (r >= 0 && r < 0x20) || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}

func escapeQueryPreservingMask(s string, maskSecrets bool) string {
	if maskSecrets && strings.Contains(s, "********") {
		segs := strings.Split(s, "********")
		for i, seg := range segs {
			segs[i] = url.QueryEscape(seg)
		}
		return strings.Join(segs, "********")
	}
	return url.QueryEscape(s)
}

func needsURLEncodeKeyEscape(key string, maskSecrets bool) bool {
	if strings.ContainsAny(key, "@=&+% ") {
		return true
	}
	return escapeQueryPreservingMask(key, maskSecrets) != key
}

func escapeCurlFormQuoted(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

// quotePOSIX は POSIX シェル向けに文字列をシングルクォートで安全にエスケープする。
func quotePOSIX(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// quotePowerShell は PowerShell 向けに文字列をシングルクォートで安全にエスケープする。
func quotePowerShell(s string) string {
	if !strings.ContainsAny(s, "\r\n\u2018\u2019\u201a\u201b") {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	var exprParts []string
	var chunk strings.Builder
	flushChunk := func() {
		if chunk.Len() == 0 {
			return
		}
		exprParts = append(exprParts, "'"+strings.ReplaceAll(chunk.String(), "'", "''")+"'")
		chunk.Reset()
	}
	for _, r := range s {
		switch r {
		case '\r':
			flushChunk()
			exprParts = append(exprParts, "[string][char]13")
		case '\n':
			flushChunk()
			exprParts = append(exprParts, "[string][char]10")
		case '\u2018', '\u2019', '\u201a', '\u201b':
			flushChunk()
			exprParts = append(exprParts, fmt.Sprintf("[string][char]0x%04x", r))
		default:
			chunk.WriteRune(r)
		}
	}
	flushChunk()
	if len(exprParts) == 0 {
		return "''"
	}
	return "(" + strings.Join(exprParts, " + ") + ")"
}
