package script_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
	"github.com/kokardy/postoffice.nvim/cli/internal/script"
	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
	"pgregory.net/rapid"
)

var (
	scriptAllKeys = []string{
		"g_key",
		"c_key",
		"f_key",
		"e_key",
		"shared",
		"api_secret",
		"g_secret",
	}
	scriptStores = []struct {
		scope string
		jsObj string
	}{
		{scope: "global", jsObj: "pm.globals"},
		{scope: "collection", jsObj: "pm.collectionVariables"},
		{scope: "environment", jsObj: "pm.environment"},
		{scope: "local", jsObj: "pm.variables"},
	}
	clearableStores = []struct {
		scope string
		jsObj string
	}{
		{scope: "global", jsObj: "pm.globals"},
		{scope: "collection", jsObj: "pm.collectionVariables"},
		{scope: "environment", jsObj: "pm.environment"},
	}
)

type scriptVarsMachine struct {
	dir              string
	envPath          string
	globalsPath      string
	stateDir         string
	stateKey         string
	baseEnvBytes     []byte
	baseGlobalsBytes []byte
	initColVars      map[string]string
	initFolderVars   []map[string]string

	sut *vars.Resolver

	global         map[string]string
	collection     map[string]string
	folder         map[string]string
	env            map[string]string
	local          map[string]string
	secretKeys     map[string]map[string]bool
	sessionSecrets map[string]struct{}
	seq            int
}

func (m *scriptVarsMachine) Init(t *rapid.T) {
	dir, err := os.MkdirTemp("", "script-mbt-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
	})

	m.dir = dir
	m.envPath = filepath.Join(dir, "env.postman_environment.json")
	m.globalsPath = filepath.Join(dir, "globals.postman_globals.json")
	m.stateDir = filepath.Join(dir, "state")
	m.stateKey = postman.CollectionStateKey(filepath.Join(dir, "col.json"), dir, "script-mbt")

	m.baseEnvBytes = []byte(`{
  "id": "env-script-mbt",
  "name": "Script MBT Env",
  "_postman_variable_scope": "environment",
  "values": [
    { "key": "e_key", "value": "e-init", "type": "default", "enabled": true },
    { "key": "shared", "value": "e-shared", "type": "default", "enabled": true },
    { "key": "api_secret", "value": "env-secret-init", "type": "secret", "enabled": true }
  ]
}
`)
	m.baseGlobalsBytes = []byte(`{
  "id": "globals-script-mbt",
  "name": "Script MBT Globals",
  "_postman_variable_scope": "globals",
  "values": [
    { "key": "g_key", "value": "g-init", "type": "default", "enabled": true },
    { "key": "shared", "value": "g-shared", "type": "default", "enabled": true },
    { "key": "g_secret", "value": "global-secret-init", "type": "secret", "enabled": true }
  ]
}
`)
	if err := os.WriteFile(m.envPath, m.baseEnvBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.globalsPath, m.baseGlobalsBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	m.initColVars = map[string]string{
		"c_key":  "c-init",
		"shared": "c-shared",
	}
	m.initFolderVars = []map[string]string{
		{"f_key": "f-init", "shared": "f-shared"},
	}

	m.secretKeys = map[string]map[string]bool{
		"global":      {"g_secret": true},
		"environment": {"api_secret": true},
	}
	m.global = map[string]string{
		"g_key":    "g-init",
		"shared":   "g-shared",
		"g_secret": "global-secret-init",
	}
	m.collection = copyStringMap(m.initColVars)
	m.folder = copyStringMap(m.initFolderVars[0])
	m.env = map[string]string{
		"e_key":      "e-init",
		"shared":     "e-shared",
		"api_secret": "env-secret-init",
	}
	m.local = map[string]string{}
	m.sessionSecrets = map[string]struct{}{}
	m.registerActiveSecrets()

	m.reloadFromDisk(t)
}

func (m *scriptVarsMachine) reloadFromDisk(t *rapid.T) {
	env, err := postman.LoadEnvironment(m.envPath)
	if err != nil {
		t.Fatalf("LoadEnvironment failed: %v", err)
	}
	globals, err := postman.LoadGlobals(m.globalsPath)
	if err != nil {
		t.Fatalf("LoadGlobals failed: %v", err)
	}
	colState, err := postman.LoadCollectionState(m.stateDir, m.stateKey)
	if err != nil {
		t.Fatalf("LoadCollectionState failed: %v", err)
	}
	r := vars.NewResolver(globals, copyStringMap(m.initColVars), []map[string]string{
		copyStringMap(m.initFolderVars[0]),
	}, env)
	r.ApplyCollectionState(colState)
	m.sut = r
}

func (m *scriptVarsMachine) registerActiveSecrets() {
	for k := range m.secretKeys["global"] {
		if v := m.global[k]; v != "" {
			m.sessionSecrets[v] = struct{}{}
		}
	}
	for k := range m.secretKeys["environment"] {
		if v := m.env[k]; v != "" {
			m.sessionSecrets[v] = struct{}{}
		}
	}
}

func (m *scriptVarsMachine) isSecretKey(scope, key string) bool {
	return m.secretKeys[scope] != nil && m.secretKeys[scope][key]
}

func (m *scriptVarsMachine) modelScope(scope string) map[string]string {
	switch scope {
	case "global":
		return m.global
	case "collection":
		return m.collection
	case "environment":
		return m.env
	case "local":
		return m.local
	default:
		panic("unknown scope: " + scope)
	}
}

func (m *scriptVarsMachine) resolvedAll() map[string]string {
	out := make(map[string]string)
	for _, layer := range []map[string]string{m.global, m.collection, m.folder, m.env, m.local} {
		for k, v := range layer {
			out[k] = v
		}
	}
	return out
}

func (m *scriptVarsMachine) newRunner(eventName string) *script.Runner {
	return script.NewRunner(script.RunOptions{
		EventName:   eventName,
		RequestName: "MBTReq",
		RequestID:   "mbt-req-1",
		Resolver:    m.sut,
	})
}

func (m *scriptVarsMachine) assertNoLeaks(t *rapid.T, runner *script.Runner) {
	for _, log := range runner.MaskedConsoleLogs() {
		for sec := range m.sessionSecrets {
			if sec != "" && strings.Contains(log.Message, sec) {
				t.Fatalf("console log leaked secret %q in %q", sec, log.Message)
			}
		}
	}
	for _, se := range runner.MaskedScriptErrors() {
		for sec := range m.sessionSecrets {
			if sec != "" && strings.Contains(se, sec) {
				t.Fatalf("script error leaked secret %q in %q", sec, se)
			}
		}
	}
}

func (m *scriptVarsMachine) drawPlainOrSecretValue(t *rapid.T, isSecret bool) string {
	m.seq++
	if isSecret {
		tok := rapid.StringMatching(`[a-z0-9]{6}`).Draw(t, "secTok")
		return fmt.Sprintf("ssec-%03d-%s", m.seq, tok)
	}
	if rapid.IntRange(0, 5).Draw(t, "emptyPick") == 0 {
		return ""
	}
	tok := rapid.StringMatching(`[a-z0-9]{4,8}`).Draw(t, "plainTok")
	return "sv-" + tok
}

func (m *scriptVarsMachine) ScriptSet(t *rapid.T) {
	st := rapid.SampledFrom(scriptStores).Draw(t, "store")
	key := rapid.SampledFrom(scriptAllKeys).Draw(t, "key")
	isSec := m.isSecretKey(st.scope, key)
	val := m.drawPlainOrSecretValue(t, isSec)

	keyJS := mustJSON(key)
	valJS := mustJSON(val)
	code := fmt.Sprintf(`
%s.set(%s, %s);
pm.test("set check", function() {
  pm.expect(%s.has(%s)).to.be.true;
  pm.expect(%s.get(%s)).to.eql(%s);
});
`, st.jsObj, keyJS, valJS, st.jsObj, keyJS, st.jsObj, keyJS, valJS)

	runner := m.newRunner("prerequest")
	runner.Run(code)
	if len(runner.ScriptErrors) != 0 {
		t.Fatalf("ScriptSet unexpected script errors: %v", runner.ScriptErrors)
	}
	if len(runner.Tests) != 1 || !runner.Tests[0].Passed {
		t.Fatalf("ScriptSet test failed: %+v", runner.Tests)
	}
	m.assertNoLeaks(t, runner)

	m.modelScope(st.scope)[key] = val
	if isSec && val != "" {
		m.sessionSecrets[val] = struct{}{}
	}
}

func (m *scriptVarsMachine) ScriptUnset(t *rapid.T) {
	st := rapid.SampledFrom(scriptStores).Draw(t, "store")
	key := rapid.SampledFrom(scriptAllKeys).Draw(t, "key")

	m.modelScope(st.scope)
	delete(m.modelScope(st.scope), key)

	keyJS := mustJSON(key)
	var checkJS string
	if st.scope == "local" {
		// pm.variables.has/get は他スコープに同名キーが残っている場合は true を返す
		resolved := m.resolvedAll()
		if wantVal, exists := resolved[key]; exists {
			checkJS = fmt.Sprintf(`
pm.expect(pm.variables.has(%s)).to.be.true;
pm.expect(pm.variables.get(%s)).to.eql(%s);
`, keyJS, keyJS, mustJSON(wantVal))
		} else {
			checkJS = fmt.Sprintf(`
pm.expect(pm.variables.has(%s)).to.be.false;
pm.expect(pm.variables.get(%s)).to.be.undefined;
`, keyJS, keyJS)
		}
	} else {
		checkJS = fmt.Sprintf(`
pm.expect(%s.has(%s)).to.be.false;
pm.expect(%s.get(%s)).to.be.undefined;
`, st.jsObj, keyJS, st.jsObj, keyJS)
	}

	code := fmt.Sprintf(`
%s.unset(%s);
pm.test("unset check", function() {
%s
});
`, st.jsObj, keyJS, checkJS)

	runner := m.newRunner("test")
	runner.Run(code)
	if len(runner.ScriptErrors) != 0 {
		t.Fatalf("ScriptUnset unexpected script errors: %v", runner.ScriptErrors)
	}
	if len(runner.Tests) != 1 || !runner.Tests[0].Passed {
		t.Fatalf("ScriptUnset test failed: %+v", runner.Tests)
	}
	m.assertNoLeaks(t, runner)
}

func (m *scriptVarsMachine) ScriptClear(t *rapid.T) {
	st := rapid.SampledFrom(clearableStores).Draw(t, "store")

	sm := m.modelScope(st.scope)
	for k := range sm {
		delete(sm, k)
	}

	code := fmt.Sprintf(`
%s.clear();
pm.test("clear check", function() {
  pm.expect(%s.toObject()).to.eql({});
});
`, st.jsObj, st.jsObj)

	runner := m.newRunner("prerequest")
	runner.Run(code)
	if len(runner.ScriptErrors) != 0 {
		t.Fatalf("ScriptClear unexpected script errors: %v", runner.ScriptErrors)
	}
	if len(runner.Tests) != 1 || !runner.Tests[0].Passed {
		t.Fatalf("ScriptClear test failed: %+v", runner.Tests)
	}
	m.assertNoLeaks(t, runner)
}

func (m *scriptVarsMachine) ScriptReplaceIn(t *rapid.T) {
	// 解決後の非機密キーまたは未定義キーを組み合わせて replaceIn を検証する
	resolved := m.resolvedAll()
	k1 := rapid.SampledFrom(append(append([]string(nil), scriptAllKeys...), "missing_var")).Draw(t, "k1")
	k2 := rapid.SampledFrom(append(append([]string(nil), scriptAllKeys...), "missing_var")).Draw(t, "k2")

	tmpl := fmt.Sprintf("pre-{{%s}}-{{%s}}-post", k1, k2)
	expandOne := func(k string) string {
		if v, ok := resolved[k]; ok {
			return v
		}
		return "{{" + k + "}}"
	}
	want := fmt.Sprintf("pre-%s-%s-post", expandOne(k1), expandOne(k2))

	code := fmt.Sprintf(`
var actual = pm.variables.replaceIn(%s);
pm.test("replaceIn check", function() {
  pm.expect(actual).to.eql(%s);
});
`, mustJSON(tmpl), mustJSON(want))

	runner := m.newRunner("prerequest")
	runner.Run(code)
	if len(runner.ScriptErrors) != 0 {
		t.Fatalf("ScriptReplaceIn unexpected script errors: %v", runner.ScriptErrors)
	}
	if len(runner.Tests) != 1 || !runner.Tests[0].Passed {
		t.Fatalf("ScriptReplaceIn test failed: %+v", runner.Tests)
	}
	m.assertNoLeaks(t, runner)
}

func (m *scriptVarsMachine) ScriptLogAndThrowSecret(t *rapid.T) {
	useEnv := rapid.Bool().Draw(t, "useEnvSecret")
	var getterJS string
	var currentSecret string
	if useEnv {
		getterJS = `pm.environment.get("api_secret")`
		currentSecret = m.env["api_secret"]
	} else {
		getterJS = `pm.globals.get("g_secret")`
		currentSecret = m.global["g_secret"]
	}

	shouldThrow := rapid.Bool().Draw(t, "throwErr")
	var code string
	if shouldThrow {
		code = fmt.Sprintf(`
var sec = %s;
console.log("log_prefix", sec);
throw new Error("err_prefix:" + sec);
`, getterJS)
	} else {
		code = fmt.Sprintf(`
var sec = %s;
console.log("log_prefix", sec);
`, getterJS)
	}

	runner := m.newRunner("test")
	runner.Run(code)

	logs := runner.MaskedConsoleLogs()
	if len(logs) != 1 {
		t.Fatalf("expected 1 console log, got %d", len(logs))
	}
	if currentSecret != "" && !strings.Contains(logs[0].Message, "********") {
		t.Fatalf("expected secret masked in console log, got %q (secret=%q)", logs[0].Message, currentSecret)
	}

	if shouldThrow {
		errs := runner.MaskedScriptErrors()
		if len(errs) != 1 {
			t.Fatalf("expected 1 script error, got %d", len(errs))
		}
		if currentSecret != "" && !strings.Contains(errs[0], "********") {
			t.Fatalf("expected secret masked in script error, got %q (secret=%q)", errs[0], currentSecret)
		}
	} else if len(runner.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", runner.ScriptErrors)
	}

	m.assertNoLeaks(t, runner)
}

func (m *scriptVarsMachine) SaveAndReload(t *rapid.T) {
	if err := postman.SaveLocalOverride(m.envPath, m.sut.DirtyEnv()); err != nil {
		t.Fatalf("SaveLocalOverride(env) failed: %v", err)
	}
	if err := postman.SaveLocalOverride(m.globalsPath, m.sut.DirtyGlobals()); err != nil {
		t.Fatalf("SaveLocalOverride(globals) failed: %v", err)
	}
	if err := postman.SaveCollectionState(m.stateDir, m.stateKey, m.sut.DirtyCollection()); err != nil {
		t.Fatalf("SaveCollectionState failed: %v", err)
	}

	m.local = map[string]string{}
	m.sessionSecrets = map[string]struct{}{}
	m.registerActiveSecrets()

	m.reloadFromDisk(t)
}

func (m *scriptVarsMachine) VerifyToObject(t *rapid.T) {
	wantAll := m.resolvedAll()
	code := fmt.Sprintf(`
pm.test("globals toObject", function() { pm.expect(pm.globals.toObject()).to.eql(%s); });
pm.test("collection toObject", function() { pm.expect(pm.collectionVariables.toObject()).to.eql(%s); });
pm.test("environment toObject", function() { pm.expect(pm.environment.toObject()).to.eql(%s); });
pm.test("variables toObject", function() { pm.expect(pm.variables.toObject()).to.eql(%s); });
`, mustJSON(m.global), mustJSON(m.collection), mustJSON(m.env), mustJSON(wantAll))

	runner := m.newRunner("test")
	runner.Run(code)
	if len(runner.ScriptErrors) != 0 {
		t.Fatalf("VerifyToObject script errors: %v", runner.ScriptErrors)
	}
	if len(runner.Tests) != 4 {
		t.Fatalf("VerifyToObject expected 4 tests, got %d", len(runner.Tests))
	}
	for _, tr := range runner.Tests {
		if !tr.Passed {
			t.Fatalf("VerifyToObject test %q failed: %s", tr.Name, tr.Error)
		}
	}
	m.assertNoLeaks(t, runner)
}

func (m *scriptVarsMachine) Check(t *rapid.T) {
	wantAll := m.resolvedAll()
	if !equalStringMaps(m.sut.ToMap("global"), m.global) {
		t.Fatalf("Resolver global mismatch: got=%v want=%v", m.sut.ToMap("global"), m.global)
	}
	if !equalStringMaps(m.sut.ToMap("collection"), m.collection) {
		t.Fatalf("Resolver collection mismatch: got=%v want=%v", m.sut.ToMap("collection"), m.collection)
	}
	if !equalStringMaps(m.sut.ToMap("environment"), m.env) {
		t.Fatalf("Resolver environment mismatch: got=%v want=%v", m.sut.ToMap("environment"), m.env)
	}
	if !equalStringMaps(m.sut.ToMap("local"), m.local) {
		t.Fatalf("Resolver local mismatch: got=%v want=%v", m.sut.ToMap("local"), m.local)
	}
	if !equalStringMaps(m.sut.ToMap("all"), wantAll) {
		t.Fatalf("Resolver all mismatch: got=%v want=%v", m.sut.ToMap("all"), wantAll)
	}

	curEnvBytes, err := os.ReadFile(m.envPath)
	if err != nil {
		t.Fatalf("failed reading base env: %v", err)
	}
	if !bytes.Equal(curEnvBytes, m.baseEnvBytes) {
		t.Fatalf("base environment file was modified")
	}
	curGlobalsBytes, err := os.ReadFile(m.globalsPath)
	if err != nil {
		t.Fatalf("failed reading base globals: %v", err)
	}
	if !bytes.Equal(curGlobalsBytes, m.baseGlobalsBytes) {
		t.Fatalf("base globals file was modified")
	}
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func copyStringMap(src map[string]string) map[string]string {
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func equalStringMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		bv, ok := b[k]
		if !ok || bv != v {
			return false
		}
	}
	return true
}

func TestScriptVariablesAndPersistence_MBT(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := &scriptVarsMachine{}
		m.Init(t)
		actions := map[string]func(*rapid.T){
			"ScriptSet":               m.ScriptSet,
			"ScriptUnset":             m.ScriptUnset,
			"ScriptClear":             m.ScriptClear,
			"ScriptReplaceIn":         m.ScriptReplaceIn,
			"ScriptLogAndThrowSecret": m.ScriptLogAndThrowSecret,
			"SaveAndReload":           m.SaveAndReload,
			"VerifyToObject":          m.VerifyToObject,
		}
		actionNames := []string{
			"ScriptSet",
			"ScriptUnset",
			"ScriptClear",
			"ScriptReplaceIn",
			"ScriptLogAndThrowSecret",
			"SaveAndReload",
			"VerifyToObject",
		}
		steps := rapid.IntRange(1, 16).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			act := rapid.SampledFrom(actionNames).Draw(t, fmt.Sprintf("action_%d", i))
			actions[act](t)
			m.Check(t)
		}
		m.VerifyToObject(t)
	})
}
