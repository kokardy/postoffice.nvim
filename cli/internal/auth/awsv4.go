package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

func applyAWSv4(cfg *Config, r *vars.Resolver, ctx RequestContext) (*Applied, error) {
	akRaw := cfg.Params["accessKey"]
	if akRaw == "" {
		akRaw = cfg.Params["accessKeyId"]
	}
	skRaw := cfg.Params["secretKey"]
	if skRaw == "" {
		skRaw = cfg.Params["secretAccessKey"]
	}

	accessKey, akSec := expandParam(r, akRaw)
	secretKey, _ := expandParam(r, skRaw)
	region, _ := expandParam(r, cfg.Params["region"])
	service, _ := expandParam(r, cfg.Params["service"])
	sessionToken, _ := expandParam(r, cfg.Params["sessionToken"])
	addToQueryRaw, _ := expandParam(r, cfg.Params["addAuthDataToQuery"])
	expires, _ := expandParam(r, cfg.Params["expires"])

	if accessKey == "" && secretKey == "" {
		return nil, nil
	}
	if accessKey == "" || secretKey == "" {
		return nil, fmt.Errorf("awsv4: accessKey と secretKey は両方指定してください")
	}
	if strings.TrimSpace(region) == "" {
		region = "us-east-1"
	}
	if strings.TrimSpace(service) == "" {
		service = "execute-api"
	}

	addSecret(r, secretKey)
	addSecret(r, sessionToken)
	if akSec {
		addSecret(r, accessKey)
	}

	addToQuery := parseBoolParam(addToQueryRaw, false)

	u, err := url.Parse(ctx.URL)
	if err != nil {
		return nil, fmt.Errorf("awsv4: URL のパースに失敗しました: %w", err)
	}

	method := strings.ToUpper(strings.TrimSpace(ctx.Method))
	if method == "" {
		method = "GET"
	}

	now := ctx.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	credentialScope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, region, service)

	host := u.Host
	if hv, ok := findHeader(ctx.Headers, "Host"); ok && strings.TrimSpace(hv) != "" {
		host = strings.TrimSpace(hv)
	}

	// ヘッダ正規化
	headerMap := make(map[string][]string)
	if host != "" {
		headerMap["host"] = []string{collapseSpaces(host)}
	}
	for _, h := range ctx.Headers {
		lk := strings.ToLower(strings.TrimSpace(h.Key))
		if lk == "" || lk == "authorization" || lk == "host" {
			continue
		}
		headerMap[lk] = append(headerMap[lk], collapseSpaces(h.Value))
	}
	if !addToQuery {
		if _, exists := headerMap["x-amz-date"]; !exists {
			headerMap["x-amz-date"] = []string{amzDate}
		}
		if sessionToken != "" {
			if _, exists := headerMap["x-amz-security-token"]; !exists {
				headerMap["x-amz-security-token"] = []string{collapseSpaces(sessionToken)}
			}
		}
	}

	headerNames := make([]string, 0, len(headerMap))
	for k := range headerMap {
		headerNames = append(headerNames, k)
	}
	sort.Strings(headerNames)

	var canonicalHeadersBuilder strings.Builder
	for _, k := range headerNames {
		canonicalHeadersBuilder.WriteString(k)
		canonicalHeadersBuilder.WriteByte(':')
		canonicalHeadersBuilder.WriteString(strings.Join(headerMap[k], ","))
		canonicalHeadersBuilder.WriteByte('\n')
	}
	signedHeaders := strings.Join(headerNames, ";")

	// クエリ文字列正規化
	type qPair struct {
		ek string
		ev string
	}
	var qPairs []qPair
	if u.RawQuery != "" {
		parsedQ, qErr := url.ParseQuery(u.RawQuery)
		if qErr == nil {
			for k, vals := range parsedQ {
				ek := awsPercentEncode(k)
				for _, v := range vals {
					qPairs = append(qPairs, qPair{ek: ek, ev: awsPercentEncode(v)})
				}
			}
		}
	}

	var presignParams []QueryKV
	if addToQuery {
		presignParams = []QueryKV{
			{Key: "X-Amz-Algorithm", Value: "AWS4-HMAC-SHA256"},
			{Key: "X-Amz-Credential", Value: accessKey + "/" + credentialScope},
			{Key: "X-Amz-Date", Value: amzDate},
		}
		if strings.TrimSpace(expires) != "" {
			presignParams = append(presignParams, QueryKV{Key: "X-Amz-Expires", Value: strings.TrimSpace(expires)})
		}
		presignParams = append(presignParams, QueryKV{Key: "X-Amz-SignedHeaders", Value: signedHeaders})
		if sessionToken != "" {
			presignParams = append(presignParams, QueryKV{Key: "X-Amz-Security-Token", Value: sessionToken})
		}
		for _, qp := range presignParams {
			qPairs = append(qPairs, qPair{
				ek: awsPercentEncode(qp.Key),
				ev: awsPercentEncode(qp.Value),
			})
		}
	}

	sort.Slice(qPairs, func(i, j int) bool {
		if qPairs[i].ek != qPairs[j].ek {
			return qPairs[i].ek < qPairs[j].ek
		}
		return qPairs[i].ev < qPairs[j].ev
	})
	qStrParts := make([]string, 0, len(qPairs))
	for _, p := range qPairs {
		qStrParts = append(qStrParts, p.ek+"="+p.ev)
	}
	canonicalQuery := strings.Join(qStrParts, "&")

	canonicalURI := awsCanonicalURI(u)

	payloadSum := sha256.Sum256(ctx.Body)
	payloadHash := hex.EncodeToString(payloadSum[:])

	canonicalRequest := strings.Join([]string{
		method,
		canonicalURI,
		canonicalQuery,
		canonicalHeadersBuilder.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	crSum := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		hex.EncodeToString(crSum[:]),
	}, "\n")

	kDate := hmacSHA256Bytes([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256Bytes(kDate, region)
	kService := hmacSHA256Bytes(kRegion, service)
	kSigning := hmacSHA256Bytes(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256Bytes(kSigning, stringToSign))

	addSecret(r, signature)

	if addToQuery {
		presignParams = append(presignParams, QueryKV{Key: "X-Amz-Signature", Value: signature})
		return &Applied{
			QueryParams: presignParams,
		}, nil
	}

	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKey, credentialScope, signedHeaders, signature)

	headers := []HeaderKV{
		{Key: "X-Amz-Date", Value: amzDate},
	}
	if sessionToken != "" {
		headers = append(headers, HeaderKV{Key: "X-Amz-Security-Token", Value: sessionToken})
	}
	headers = append(headers, HeaderKV{Key: "Authorization", Value: authHeader})

	return &Applied{
		HeaderKey:   "Authorization",
		HeaderValue: authHeader,
		Headers:     headers,
	}, nil
}

func awsCanonicalURI(u *url.URL) string {
	if u == nil {
		return "/"
	}
	rawPath := u.RawPath
	if rawPath == "" {
		rawPath = u.Path
	}
	if rawPath == "" {
		return "/"
	}
	segs := strings.Split(rawPath, "/")
	encoded := make([]string, len(segs))
	for i, seg := range segs {
		if u.RawPath != "" {
			if unescaped, err := url.PathUnescape(seg); err == nil {
				seg = unescaped
			}
		}
		encoded[i] = awsPercentEncode(seg)
	}
	res := strings.Join(encoded, "/")
	if !strings.HasPrefix(res, "/") {
		res = "/" + res
	}
	return res
}

// awsPercentEncode は RFC 3986 準拠で unreserved 文字以外を大文字 %XX へエンコードする。
func awsPercentEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func hmacSHA256Bytes(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}
