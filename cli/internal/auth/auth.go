package auth

import (
	"encoding/base64"
	"strings"

	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

// Config は解決対象の認証設定を表す。
type Config struct {
	Type   string
	Params map[string]string
}

// ResolveEffective は request -> 最も近い親 folder -> 上位 folder -> collection の順で有効な認証を解決する。
// type == "noauth" が見つかった場合は継承を打ち切り nil を返す。
func ResolveEffective(reqAuth *Config, folderAuths []*Config, collectionAuth *Config) *Config {
	if reqAuth != nil && reqAuth.Type != "" {
		if reqAuth.Type == "noauth" {
			return nil
		}
		return reqAuth
	}
	// folderAuths は外側 -> 内側の順で渡される想定のため逆順に探索する
	for i := len(folderAuths) - 1; i >= 0; i-- {
		fa := folderAuths[i]
		if fa != nil && fa.Type != "" {
			if fa.Type == "noauth" {
				return nil
			}
			return fa
		}
	}
	if collectionAuth != nil && collectionAuth.Type != "" {
		if collectionAuth.Type == "noauth" {
			return nil
		}
		return collectionAuth
	}
	return nil
}

// Applied は展開・適用された認証ヘッダとクエリパラメータを表す。
type Applied struct {
	HeaderKey   string
	HeaderValue string
	QueryKey    string
	QueryValue  string
}

// Apply は認証設定の変数を展開し、ヘッダまたはクエリパラメータとして返す。
// 機密変数が含まれていた場合は派生値も resolver のマスク対象へ登録する。
func Apply(cfg *Config, r *vars.Resolver) (*Applied, error) {
	if cfg == nil || cfg.Type == "" || cfg.Type == "noauth" {
		return nil, nil
	}

	switch cfg.Type {
	case "bearer":
		token, usedSecret := r.Expand(cfg.Params["token"])
		if token == "" {
			return nil, nil
		}
		headerVal := "Bearer " + token
		if usedSecret {
			r.AddSecret(token)
		}
		return &Applied{
			HeaderKey:   "Authorization",
			HeaderValue: headerVal,
		}, nil

	case "basic":
		user, uSec := r.Expand(cfg.Params["username"])
		pass, pSec := r.Expand(cfg.Params["password"])
		if user == "" && pass == "" {
			return nil, nil
		}
		encoded := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
		headerVal := "Basic " + encoded
		if uSec || pSec {
			r.AddSecret(encoded)
		}
		return &Applied{
			HeaderKey:   "Authorization",
			HeaderValue: headerVal,
		}, nil

	case "apikey":
		k, kSec := r.Expand(cfg.Params["key"])
		v, vSec := r.Expand(cfg.Params["value"])
		if k == "" {
			return nil, nil
		}
		in := strings.ToLower(strings.TrimSpace(cfg.Params["in"]))
		if in == "" {
			in = "header"
		}
		if kSec || vSec {
			r.AddSecret(v)
		}
		if in == "query" {
			return &Applied{
				QueryKey:   k,
				QueryValue: v,
			}, nil
		}
		return &Applied{
			HeaderKey:   k,
			HeaderValue: v,
		}, nil

	default:
		// 初期フェーズ未対応の認証方式はエラーにせずスキップ（将来の拡張フェーズ向け）
		return nil, nil
	}
}
