package vars_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
	"pgregory.net/rapid"
)

const modelMaxExpandDepth = 10

var (
	modelTemplateRe = regexp.MustCompile(`\{\{([^{}]+)\}\}`)
	modelPathVarRe  = regexp.MustCompile(`(^|/):([A-Za-z0-9_-]+)`)
)

var (
	mbtAllKeys = []string{
		"k_g",
		"k_c",
		"k_f",
		"k_e",
		"k_shared",
		"k_env_secret",
		"k_global_secret",
		"k_env_disabled_secret",
		"k_env_disabled",
	}
	mbtActionKeys = []string{
		"k_g",
		"k_c",
		"k_f",
		"k_e",
		"k_shared",
		"k_env_secret",
		"k_global_secret",
		"k_env_disabled_secret",
	}
	mbtScopes = []string{"global", "collection", "environment", "local"}
)

type resolverMachine struct {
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

	global          map[string]string
	collection      map[string]string
	folder0         map[string]string
	folder1         map[string]string
	env             map[string]string
	local           map[string]string
	dirtyGlobal     map[string]*string
	dirtyCollection map[string]*string
	dirtyEnv        map[string]*string
	secretKeys      map[string]map[string]bool
	sessionSecrets  map[string]struct{}
	seq             int
}

func (m *resolverMachine) Init(t *rapid.T) {
	dir, err := os.MkdirTemp("", "vars-mbt-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
	})
	m.dir = dir
	m.envPath = filepath.Join(m.dir, "dev.postman_environment.json")
	m.globalsPath = filepath.Join(m.dir, "team.postman_globals.json")
	m.stateDir = filepath.Join(m.dir, "state")
	m.stateKey = postman.CollectionStateKey(filepath.Join(m.dir, "col.json"), m.dir, "mbt")

	m.baseEnvBytes = []byte(`{
  "id": "env-mbt",
  "name": "MBT Env",
  "_postman_variable_scope": "environment",
  "values": [
    { "key": "k_e", "value": "env-init", "type": "default", "enabled": true },
    { "key": "k_shared", "value": "env-shared", "type": "default", "enabled": true },
    { "key": "k_env_secret", "value": "env-secret-init", "type": "secret", "enabled": true },
    { "key": "k_env_disabled_secret", "value": "env-disabled-secret-init", "type": "secret", "enabled": false },
    { "key": "k_env_disabled", "value": "env-disabled-init", "type": "default", "enabled": false }
  ]
}
`)
	m.baseGlobalsBytes = []byte(`{
  "id": "globals-mbt",
  "name": "MBT Globals",
  "_postman_variable_scope": "globals",
  "values": [
    { "key": "k_g", "value": "global-init", "type": "default", "enabled": true },
    { "key": "k_shared", "value": "global-shared", "type": "default", "enabled": true },
    { "key": "k_global_secret", "value": "global-secret-init", "type": "secret", "enabled": true }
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
		"k_c":      "col-init",
		"k_shared": "col-shared",
	}
	m.initFolderVars = []map[string]string{
		{"k_f": "folder-outer", "k_shared": "folder-outer-shared"},
		{"k_f": "folder-inner"},
	}

	m.folder0 = copyStringMap(m.initFolderVars[0])
	m.folder1 = copyStringMap(m.initFolderVars[1])
	m.secretKeys = map[string]map[string]bool{
		"global": {"k_global_secret": true},
		"environment": {
			"k_env_secret":          true,
			"k_env_disabled_secret": true,
		},
	}

	m.global = map[string]string{
		"k_g":             "global-init",
		"k_shared":        "global-shared",
		"k_global_secret": "global-secret-init",
	}
	m.collection = copyStringMap(m.initColVars)
	m.env = map[string]string{
		"k_e":          "env-init",
		"k_shared":     "env-shared",
		"k_env_secret": "env-secret-init",
	}
	m.local = map[string]string{}
	m.dirtyGlobal = map[string]*string{}
	m.dirtyCollection = map[string]*string{}
	m.dirtyEnv = map[string]*string{}
	m.sessionSecrets = map[string]struct{}{}
	m.registerActiveSecrets()

	m.reloadFromDisk(t)
}

func (m *resolverMachine) reloadFromDisk(t *rapid.T) {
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
		copyStringMap(m.initFolderVars[1]),
	}, env)
	r.ApplyCollectionState(colState)
	m.sut = r
}

func (m *resolverMachine) registerActiveSecrets() {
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

func (m *resolverMachine) isSecretKey(scope, key string) bool {
	return m.secretKeys[scope] != nil && m.secretKeys[scope][key]
}

func (m *resolverMachine) drawValue(t *rapid.T, isSecret bool) string {
	m.seq++
	kind := rapid.IntRange(0, 9).Draw(t, "valKind")
	switch {
	case kind == 0:
		return ""
	case kind <= 2:
		refKey := rapid.SampledFrom(mbtActionKeys).Draw(t, "refKey")
		return fmt.Sprintf("ref-{{%s}}", refKey)
	case isSecret:
		tok := rapid.StringMatching(`[a-z0-9]{6}`).Draw(t, "secretTok")
		return fmt.Sprintf("sec-%03d-%s", m.seq, tok)
	default:
		tok := rapid.StringMatching(`[a-z0-9]{4,8}`).Draw(t, "plainTok")
		return "v-" + tok
	}
}

func (m *resolverMachine) modelScope(scope string) (map[string]string, map[string]*string) {
	switch scope {
	case "global":
		return m.global, m.dirtyGlobal
	case "collection":
		return m.collection, m.dirtyCollection
	case "environment":
		return m.env, m.dirtyEnv
	case "local":
		return m.local, nil
	default:
		panic("unknown scope: " + scope)
	}
}

func (m *resolverMachine) SetScope(t *rapid.T) {
	scope := rapid.SampledFrom(mbtScopes).Draw(t, "scope")
	key := rapid.SampledFrom(mbtActionKeys).Draw(t, "key")
	isSec := m.isSecretKey(scope, key)
	val := m.drawValue(t, isSec)

	m.sut.SetScope(scope, key, val)

	sm, dm := m.modelScope(scope)
	sm[key] = val
	if dm != nil {
		cp := val
		dm[key] = &cp
	}
	if isSec && val != "" {
		m.sessionSecrets[val] = struct{}{}
	}
}

func (m *resolverMachine) UnsetScope(t *rapid.T) {
	scope := rapid.SampledFrom(mbtScopes).Draw(t, "scope")
	key := rapid.SampledFrom(mbtActionKeys).Draw(t, "key")

	m.sut.UnsetScope(scope, key)

	sm, dm := m.modelScope(scope)
	delete(sm, key)
	if dm != nil {
		dm[key] = nil
	}
}

func (m *resolverMachine) ClearScope(t *rapid.T) {
	scope := rapid.SampledFrom(mbtScopes).Draw(t, "scope")

	m.sut.ClearScope(scope)

	sm, dm := m.modelScope(scope)
	for k := range sm {
		if dm != nil {
			dm[k] = nil
		}
		delete(sm, k)
	}
}

func (m *resolverMachine) SaveAndReload(t *rapid.T) {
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
	m.dirtyGlobal = map[string]*string{}
	m.dirtyCollection = map[string]*string{}
	m.dirtyEnv = map[string]*string{}
	m.sessionSecrets = map[string]struct{}{}
	m.registerActiveSecrets()

	m.reloadFromDisk(t)

	if len(m.sut.DirtyEnv()) != 0 || len(m.sut.DirtyGlobals()) != 0 || len(m.sut.DirtyCollection()) != 0 {
		t.Fatalf("dirty maps should be empty after reload: env=%v globals=%v col=%v",
			m.sut.DirtyEnv(), m.sut.DirtyGlobals(), m.sut.DirtyCollection())
	}
}

func (m *resolverMachine) ExpandAndMask(t *rapid.T) {
	choices := append(append([]string(nil), mbtActionKeys...), "k_missing")
	k1 := rapid.SampledFrom(choices).Draw(t, "k1")
	tmpl := "{{" + k1 + "}}"
	if rapid.Bool().Draw(t, "twoKeys") {
		k2 := rapid.SampledFrom(choices).Draw(t, "k2")
		tmpl = "{{" + k1 + "}}/{{" + k2 + "}}"
	}

	got, usedSecret := m.sut.Expand(tmpl)
	want, wantSecret, wantWarnings := m.expandModel(tmpl)

	if got != want || usedSecret != wantSecret {
		t.Fatalf("Expand(%q): got=(%q, %v), want=(%q, %v)", tmpl, got, usedSecret, want, wantSecret)
	}

	gotWarnings := m.sut.Warnings()
	for _, w := range wantWarnings {
		if !slices.Contains(gotWarnings, w) {
			t.Fatalf("Expand(%q): missing expected warning %q in %v", tmpl, w, gotWarnings)
		}
	}

	masked := m.sut.Mask("PLAIN_SAFE_MARKER " + got)
	if !strings.HasPrefix(masked, "PLAIN_SAFE_MARKER ") {
		t.Fatalf("Mask corrupted safe marker: %q", masked)
	}
	for sec := range m.sessionSecrets {
		if sec != "" && strings.Contains(masked, sec) {
			t.Fatalf("Mask leaked secret %q in %q", sec, masked)
		}
	}
}

func (m *resolverMachine) ExpandURLPathVars(t *rapid.T) {
	k1 := rapid.SampledFrom(mbtActionKeys).Draw(t, "urlKey")
	idKey := rapid.SampledFrom(mbtActionKeys).Draw(t, "idKey")
	subVal := rapid.SampledFrom([]string{"leaf", "{{" + k1 + "}}"}).Draw(t, "subVal")

	pathVars := map[string]string{
		"id":  "{{" + idKey + "}}",
		"sub": subVal,
	}
	rawURL := "https://example.com:8443/items/:id/sub/:sub?q={{" + k1 + "}}&lit=:keep"

	got := m.sut.ExpandURLPathVars(rawURL, pathVars)
	want := m.expandURLPathVarsModel(rawURL, pathVars)
	if got != want {
		t.Fatalf("ExpandURLPathVars(%q, %v): got %q, want %q", rawURL, pathVars, got, want)
	}
}

type modelEntry struct {
	value  string
	secret bool
}

func (m *resolverMachine) resolvedEntries() map[string]modelEntry {
	out := make(map[string]modelEntry)
	apply := func(scope string, src map[string]string) {
		for k, v := range src {
			out[k] = modelEntry{
				value:  v,
				secret: m.isSecretKey(scope, k),
			}
		}
	}
	apply("global", m.global)
	apply("collection", m.collection)
	apply("folder0", m.folder0)
	apply("folder1", m.folder1)
	apply("environment", m.env)
	apply("local", m.local)
	return out
}

func (m *resolverMachine) expandModel(input string) (string, bool, []string) {
	if input == "" || !strings.Contains(input, "{{") {
		return input, false, nil
	}
	entries := m.resolvedEntries()
	var warnings []string
	out, usedSecret := m.expandRecursiveModel(input, 0, make(map[string]bool), entries, &warnings)
	return out, usedSecret, warnings
}

func (m *resolverMachine) expandRecursiveModel(input string, depth int, stack map[string]bool, entries map[string]modelEntry, warnings *[]string) (string, bool) {
	if depth >= modelMaxExpandDepth || !strings.Contains(input, "{{") {
		return input, false
	}
	usedSecret := false
	out := modelTemplateRe.ReplaceAllStringFunc(input, func(match string) string {
		name := strings.TrimSpace(match[2 : len(match)-2])
		if name == "" {
			return match
		}
		if entry, ok := entries[name]; ok {
			if stack[name] {
				*warnings = append(*warnings, fmt.Sprintf("Circular variable reference detected: {{%s}}", name))
				return match
			}
			if entry.secret {
				usedSecret = true
				if entry.value != "" {
					m.sessionSecrets[entry.value] = struct{}{}
				}
			}
			stack[name] = true
			expanded, innerSecret := m.expandRecursiveModel(entry.value, depth+1, stack, entries, warnings)
			delete(stack, name)
			if innerSecret || entry.secret {
				usedSecret = true
				if expanded != "" {
					m.sessionSecrets[expanded] = struct{}{}
				}
			}
			return expanded
		}
		*warnings = append(*warnings, fmt.Sprintf("Undefined variable: {{%s}}", name))
		return match
	})
	return out, usedSecret
}

func (m *resolverMachine) expandURLPathVarsModel(rawURL string, pathVars map[string]string) string {
	expandedURL, _, _ := m.expandModel(rawURL)
	if len(pathVars) == 0 {
		return expandedURL
	}
	base := expandedURL
	suffix := ""
	if qIdx := strings.Index(expandedURL, "?"); qIdx >= 0 {
		base = expandedURL[:qIdx]
		suffix = expandedURL[qIdx:]
	}
	prefix := ""
	pathTarget := base
	if schemeIdx := strings.Index(base, "://"); schemeIdx >= 0 {
		rest := base[schemeIdx+3:]
		if slashIdx := strings.Index(rest, "/"); slashIdx >= 0 {
			prefix = base[:schemeIdx+3+slashIdx]
			pathTarget = rest[slashIdx:]
		} else {
			return expandedURL
		}
	}
	replacedPath := modelPathVarRe.ReplaceAllStringFunc(pathTarget, func(seg string) string {
		lead := ""
		key := seg
		if strings.HasPrefix(seg, "/") {
			lead = "/"
			key = seg[1:]
		}
		key = strings.TrimPrefix(key, ":")
		val, ok := pathVars[key]
		if !ok {
			return seg
		}
		expandedVal, _, _ := m.expandModel(val)
		return lead + expandedVal
	})
	return prefix + replacedPath + suffix
}

func (m *resolverMachine) Check(t *rapid.T) {
	for _, scope := range mbtScopes {
		sm, _ := m.modelScope(scope)
		gotMap := m.sut.ToMap(scope)
		if !equalStringMaps(gotMap, sm) {
			t.Fatalf("ToMap(%q) mismatch: got=%v want=%v", scope, gotMap, sm)
		}
		for _, k := range mbtAllKeys {
			gotVal, gotOK := m.sut.GetScope(scope, k)
			wantVal, wantOK := sm[k]
			if gotOK != wantOK || gotVal != wantVal {
				t.Fatalf("GetScope(%q, %q): got=(%q,%v) want=(%q,%v)", scope, k, gotVal, gotOK, wantVal, wantOK)
			}
		}
	}

	resolved := m.resolvedEntries()
	wantAll := make(map[string]string, len(resolved))
	for k, e := range resolved {
		wantAll[k] = e.value
	}
	if gotAll := m.sut.ToMap("all"); !equalStringMaps(gotAll, wantAll) {
		t.Fatalf("ToMap(all) mismatch: got=%v want=%v", gotAll, wantAll)
	}
	for _, k := range mbtAllKeys {
		gotVal, gotOK := m.sut.Get(k)
		ent, wantOK := resolved[k]
		if gotOK != wantOK || gotVal != ent.value || m.sut.Has(k) != wantOK {
			t.Fatalf("Get/Has(%q): got=(%q,%v,%v) want=(%q,%v)", k, gotVal, gotOK, m.sut.Has(k), ent.value, wantOK)
		}
	}

	assertDirtyEqual(t, "DirtyGlobals", m.sut.DirtyGlobals(), m.dirtyGlobal)
	assertDirtyEqual(t, "DirtyCollection", m.sut.DirtyCollection(), m.dirtyCollection)
	assertDirtyEqual(t, "DirtyEnv", m.sut.DirtyEnv(), m.dirtyEnv)

	for sec := range m.sessionSecrets {
		if sec == "" {
			continue
		}
		masked := m.sut.Mask("HDR:" + sec + ":END")
		if strings.Contains(masked, sec) || !strings.Contains(masked, "********") {
			t.Fatalf("Mask failed for secret %q: got %q", sec, masked)
		}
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

func assertDirtyEqual(t *rapid.T, label string, got, want map[string]*string) {
	if len(got) != len(want) {
		t.Fatalf("%s length mismatch: got=%v want=%v", label, formatDirty(got), formatDirty(want))
	}
	for k, wv := range want {
		gv, ok := got[k]
		if !ok {
			t.Fatalf("%s missing key %q: got=%v want=%v", label, k, formatDirty(got), formatDirty(want))
		}
		if (gv == nil) != (wv == nil) {
			t.Fatalf("%s nil mismatch for %q: got=%v want=%v", label, k, formatDirty(got), formatDirty(want))
		}
		if gv != nil && *gv != *wv {
			t.Fatalf("%s value mismatch for %q: got=%q want=%q", label, k, *gv, *wv)
		}
	}
}

func formatDirty(m map[string]*string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		if v == nil {
			out[k] = "<nil>"
		} else {
			out[k] = *v
		}
	}
	return out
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

func TestResolverPersistence_MBT(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := &resolverMachine{}
		m.Init(t)
		t.Repeat(rapid.StateMachineActions(m))
	})
}
