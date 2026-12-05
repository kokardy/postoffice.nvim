package postman

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// EnvVar は環境変数またはグローバル変数の 1 エントリを表す。
type EnvVar struct {
	Key     string
	Value   string
	Type    string // "default" or "secret"
	Enabled bool
}

// Environment は Postman Environment JSON / Globals JSON を表す。
type Environment struct {
	ID     string
	Name   string
	Scope  string
	Values []EnvVar
}

type rawEnvFile struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Scope       string          `json:"_postman_variable_scope"`
	Values      []rawEnvEntry   `json:"values"`
	Environment *rawEnvWrapper  `json:"environment"`
	Globals     *rawEnvWrapper  `json:"globals"`
}

type rawEnvWrapper struct {
	ID     string        `json:"id"`
	Name   string        `json:"name"`
	Scope  string        `json:"_postman_variable_scope"`
	Values []rawEnvEntry `json:"values"`
}

type rawEnvEntry struct {
	Key     string `json:"key"`
	Value   any    `json:"value"`
	Type    string `json:"type"`
	Enabled *bool  `json:"enabled"`
}

// LoadEnvironment は environment.json を読み込み、対応する .local.json があれば key 単位で上書きマージする。
func LoadEnvironment(path string) (*Environment, error) {
	env, err := loadEnvSingle(path)
	if err != nil {
		return nil, err
	}
	localPath := LocalOverridePath(path)
	if localPath != "" {
		if _, statErr := os.Stat(localPath); statErr == nil {
			localEnv, err := loadEnvSingle(localPath)
			if err != nil {
				return nil, fmt.Errorf("ローカル環境ファイル (%s) の読み込みに失敗しました: %w", localPath, err)
			}
			env = mergeEnvironmentOverride(env, localEnv)
		}
	}
	return env, nil
}

// LoadGlobals は globals.json を読み込む。
func LoadGlobals(path string) (*Environment, error) {
	return loadEnvSingle(path)
}

// LocalOverridePath は *.postman_environment.json に対応する *.postman_environment.local.json のパスを返す。
func LocalOverridePath(envPath string) string {
	const suffix = ".postman_environment.json"
	if strings.HasSuffix(envPath, suffix) {
		return strings.TrimSuffix(envPath, ".json") + ".local.json"
	}
	if strings.HasSuffix(envPath, ".json") && !strings.HasSuffix(envPath, ".local.json") {
		return strings.TrimSuffix(envPath, ".json") + ".local.json"
	}
	return ""
}

func loadEnvSingle(path string) (*Environment, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("環境ファイルの読み込みに失敗しました (%s): %w", path, err)
	}
	var raw rawEnvFile
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("環境ファイルの JSON パースに失敗しました (%s): %w", path, err)
	}

	id := raw.ID
	name := raw.Name
	scope := raw.Scope
	entries := raw.Values

	if raw.Environment != nil {
		id = raw.Environment.ID
		name = raw.Environment.Name
		scope = raw.Environment.Scope
		entries = raw.Environment.Values
	} else if raw.Globals != nil {
		id = raw.Globals.ID
		name = raw.Globals.Name
		scope = raw.Globals.Scope
		entries = raw.Globals.Values
	}

	out := &Environment{
		ID:     id,
		Name:   name,
		Scope:  scope,
		Values: make([]EnvVar, 0, len(entries)),
	}
	for _, e := range entries {
		if e.Key == "" {
			continue
		}
		enabled := true
		if e.Enabled != nil {
			enabled = *e.Enabled
		}
		varType := "default"
		if e.Type == "secret" {
			varType = "secret"
		}
		out.Values = append(out.Values, EnvVar{
			Key:     e.Key,
			Value:   ExtractString(e.Value),
			Type:    varType,
			Enabled: enabled,
		})
	}
	return out, nil
}

// EffectiveVars は同一キーの重複を解決し（有効なエントリの後勝ち）、キー順または出現順で有効変数を返す。
func (e *Environment) EffectiveVars() map[string]EnvVar {
	res := make(map[string]EnvVar)
	if e == nil {
		return res
	}
	for _, v := range e.Values {
		if !v.Enabled {
			continue
		}
		res[v.Key] = v
	}
	return res
}

func mergeEnvironmentOverride(base, override *Environment) *Environment {
	if base == nil {
		return override
	}
	if override == nil {
		return base
	}
	// ベース側の有効値をまず解決し、override 側（同一キー内の後勝ち含む）で key 単位に上書きする。
	// override で enabled: false が明示された場合はベース側の同キーを無効化する。
	resolved := base.EffectiveVars()

	overrideLast := make(map[string]EnvVar)
	for _, v := range override.Values {
		overrideLast[v.Key] = v
	}
	for k, v := range overrideLast {
		if !v.Enabled {
			delete(resolved, k)
			continue
		}
		// override 側で type が default のまま未指定相当ならベースの secret 属性を引き継げるよう配慮
		if baseVar, ok := resolved[k]; ok && baseVar.Type == "secret" && v.Type != "secret" {
			v.Type = "secret"
		}
		resolved[k] = v
	}

	merged := &Environment{
		ID:     base.ID,
		Name:   base.Name,
		Scope:  base.Scope,
		Values: make([]EnvVar, 0, len(resolved)),
	}
	for _, v := range resolved {
		merged.Values = append(merged.Values, v)
	}
	return merged
}
