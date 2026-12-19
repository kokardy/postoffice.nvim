package postman

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// StateEntry はコレクション変数のローカル永続化エントリを表す。
type StateEntry struct {
	Value string `json:"value,omitempty"`
	Unset bool   `json:"unset,omitempty"`
}

// CollectionStateKey はコレクションの識別情報から 16 文字のハッシュキーを生成する。
func CollectionStateKey(sourcePath, baseDir, collectionName string) string {
	var idStr string
	if sourcePath != "" {
		if abs, err := filepath.Abs(sourcePath); err == nil {
			idStr = abs
		} else {
			idStr = sourcePath
		}
		idStr = filepath.Clean(idStr)
	} else {
		bd := baseDir
		if bd != "" {
			if abs, err := filepath.Abs(bd); err == nil {
				bd = abs
			}
			bd = filepath.Clean(bd)
		}
		idStr = bd + "\x00" + collectionName
	}
	sum := sha256.Sum256([]byte(idStr))
	return hex.EncodeToString(sum[:])[:16]
}

func collectionStatePath(stateDir, key string) string {
	return filepath.Join(stateDir, "collection-"+key+".json")
}

// LoadCollectionState は stateDir からコレクション変数のローカル永続状態を読み込む。
func LoadCollectionState(stateDir, key string) (map[string]StateEntry, error) {
	if stateDir == "" || key == "" {
		return map[string]StateEntry{}, nil
	}
	path := collectionStatePath(stateDir, key)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]StateEntry{}, nil
		}
		return nil, fmt.Errorf("failed to read collection state file (%s): %w", path, err)
	}
	if len(data) == 0 {
		return map[string]StateEntry{}, nil
	}
	var state map[string]StateEntry
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("failed to parse collection state file JSON (%s): %w", path, err)
	}
	if state == nil {
		state = map[string]StateEntry{}
	}
	return state, nil
}

// SaveCollectionState はコレクション変数の変更を stateDir にアトミック保存する。
func SaveCollectionState(stateDir, key string, updates map[string]*string) error {
	if stateDir == "" || key == "" || len(updates) == 0 {
		return nil
	}
	targetPath := collectionStatePath(stateDir, key)
	return withFileLockWithDirPerm(targetPath, 0o700, func() error {
		state, err := LoadCollectionState(stateDir, key)
		if err != nil {
			return err
		}
		for k, valPtr := range updates {
			if valPtr == nil {
				state[k] = StateEntry{Unset: true}
			} else {
				state[k] = StateEntry{Value: *valPtr, Unset: false}
			}
		}
		payload, err := json.MarshalIndent(state, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to serialize collection state file JSON: %w", err)
		}
		payload = append(payload, '\n')
		return writeFileAtomicWithDirPerm(targetPath, payload, 0o600, 0o700)
	})
}
