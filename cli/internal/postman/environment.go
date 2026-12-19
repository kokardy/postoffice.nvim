package postman

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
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
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Scope       string         `json:"_postman_variable_scope"`
	Values      []rawEnvEntry  `json:"values"`
	Environment *rawEnvWrapper `json:"environment"`
	Globals     *rawEnvWrapper `json:"globals"`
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
				return nil, fmt.Errorf("failed to read local environment file (%s): %w", localPath, err)
			}
			env = mergeEnvironmentOverride(env, localEnv)
		}
	}
	return env, nil
}

// LoadGlobals は globals.json を読み込み、対応する .local.json があれば key 単位で上書きマージする。
func LoadGlobals(path string) (*Environment, error) {
	globals, err := loadEnvSingle(path)
	if err != nil {
		return nil, err
	}
	localPath := LocalOverridePath(path)
	if localPath != "" {
		if _, statErr := os.Stat(localPath); statErr == nil {
			localGlobals, err := loadEnvSingle(localPath)
			if err != nil {
				return nil, fmt.Errorf("failed to read local globals file (%s): %w", localPath, err)
			}
			globals = mergeEnvironmentOverride(globals, localGlobals)
		}
	}
	return globals, nil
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
		return nil, fmt.Errorf("failed to read environment file (%s): %w", path, err)
	}
	var raw rawEnvFile
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("failed to parse environment file JSON (%s): %w", path, err)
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
	// ベース側・オーバーライド側の全エントリ（disabled 含む）から secret メタデータを収集する。
	secretKeys := make(map[string]bool)
	for _, v := range base.Values {
		if v.Key != "" && v.Type == "secret" {
			secretKeys[v.Key] = true
		}
	}
	for _, v := range override.Values {
		if v.Key != "" && v.Type == "secret" {
			secretKeys[v.Key] = true
		}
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
		// override 側で type が default のまま未指定相当ならベースの secret 属性を引き継ぐ
		if secretKeys[k] && v.Type != "secret" {
			v.Type = "secret"
		}
		resolved[k] = v
	}

	allKeys := make([]string, 0, len(resolved)+len(secretKeys))
	seen := make(map[string]bool, len(resolved)+len(secretKeys))
	for k := range resolved {
		allKeys = append(allKeys, k)
		seen[k] = true
	}
	for k := range secretKeys {
		if !seen[k] {
			allKeys = append(allKeys, k)
			seen[k] = true
		}
	}
	sort.Strings(allKeys)

	merged := &Environment{
		ID:     base.ID,
		Name:   base.Name,
		Scope:  base.Scope,
		Values: make([]EnvVar, 0, len(allKeys)),
	}
	for _, k := range allKeys {
		if v, ok := resolved[k]; ok {
			merged.Values = append(merged.Values, v)
			continue
		}
		// 無効化された secret キーも後続セッションの Resolver が markSecretKey できるよう保持する
		merged.Values = append(merged.Values, EnvVar{
			Key:     k,
			Value:   "",
			Type:    "secret",
			Enabled: false,
		})
	}
	return merged
}

// SaveLocalOverride は *.local.json に変数更新（nil は unset / 無効化）をメタデータ保持のままアトミック保存する。
func SaveLocalOverride(basePath string, updates map[string]*string) error {
	if basePath == "" || len(updates) == 0 {
		return nil
	}
	localPath := LocalOverridePath(basePath)
	if localPath == "" {
		return nil
	}

	return WithFileLock(localPath, func() error {
		var baseEnv *Environment
		if _, err := os.Stat(basePath); err == nil {
			baseEnv, err = loadEnvSingle(basePath)
			if err != nil {
				return err
			}
		}

		baseActive := make(map[string]EnvVar)
		baseTypes := make(map[string]string)
		if baseEnv != nil {
			baseActive = baseEnv.EffectiveVars()
			for _, v := range baseEnv.Values {
				if v.Type == "secret" {
					baseTypes[v.Key] = "secret"
				} else if _, exists := baseTypes[v.Key]; !exists {
					baseTypes[v.Key] = v.Type
				}
			}
		}

		var rootObj map[string]any
		if data, err := os.ReadFile(localPath); err == nil {
			if err := json.Unmarshal(data, &rootObj); err != nil {
				return fmt.Errorf("failed to parse local environment file JSON (%s): %w", localPath, err)
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("failed to read local environment file (%s): %w", localPath, err)
		}

		if rootObj == nil {
			rootObj = make(map[string]any)
			if baseEnv != nil {
				if baseEnv.ID != "" {
					rootObj["id"] = baseEnv.ID
				}
				if baseEnv.Name != "" {
					rootObj["name"] = baseEnv.Name
				}
				if baseEnv.Scope != "" {
					rootObj["_postman_variable_scope"] = baseEnv.Scope
				}
			}
		}

		targetObj := rootObj
		if envWrap, ok := AsMap(rootObj["environment"]); ok {
			targetObj = envWrap
		} else if globWrap, ok := AsMap(rootObj["globals"]); ok {
			targetObj = globWrap
		}

		var entries []map[string]any
		if rawVals, ok := AsSlice(targetObj["values"]); ok {
			for _, elem := range rawVals {
				if m, ok := AsMap(elem); ok {
					entries = append(entries, DeepCopyMap(m))
				}
			}
		}

		// 既存エントリをキーごとに末尾インデックスで参照（重複があれば最後のエントリを更新、その他は除去）
		findLastIdx := func(key string) int {
			for i := len(entries) - 1; i >= 0; i-- {
				if ExtractString(entries[i]["key"]) == key {
					return i
				}
			}
			return -1
		}

		keys := make([]string, 0, len(updates))
		for k := range updates {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, k := range keys {
			valPtr := updates[k]
			idx := findLastIdx(k)
			if valPtr == nil {
				// unset
				if _, inBase := baseActive[k]; inBase {
					var ent map[string]any
					if idx >= 0 {
						ent = entries[idx]
					} else {
						ent = map[string]any{"key": k}
						if t := baseTypes[k]; t != "" {
							ent["type"] = t
						} else {
							ent["type"] = "default"
						}
						entries = append(entries, ent)
					}
					ent["key"] = k
					ent["value"] = ""
					ent["enabled"] = false
				} else if idx >= 0 {
					// ベースに存在しないキーは local から削除
					filtered := entries[:0]
					for _, e := range entries {
						if ExtractString(e["key"]) != k {
							filtered = append(filtered, e)
						}
					}
					entries = filtered
				}
				continue
			}

			// set / update
			var ent map[string]any
			if idx >= 0 {
				ent = entries[idx]
			} else {
				ent = map[string]any{}
				entries = append(entries, ent)
			}
			varType := ExtractString(ent["type"])
			if varType != "secret" {
				if baseTypes[k] == "secret" {
					varType = "secret"
				} else if varType == "" {
					varType = "default"
				}
			}
			ent["key"] = k
			ent["value"] = *valPtr
			ent["type"] = varType
			ent["enabled"] = true
		}

		outVals := make([]any, 0, len(entries))
		for _, e := range entries {
			outVals = append(outVals, e)
		}
		targetObj["values"] = outVals

		payload, err := json.MarshalIndent(rootObj, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to serialize local environment file JSON: %w", err)
		}
		payload = append(payload, '\n')

		return writeFileAtomic(localPath, payload, 0o600)
	})
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	return writeFileAtomicWithDirPerm(path, data, perm, 0o755)
}

func writeFileAtomicWithDirPerm(path string, data []byte, perm, dirPerm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".postoffice-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
