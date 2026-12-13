package script

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dop251/goja"
)

const (
	maxFormatDepth = 6
	maxFormatItems = 50
	maxFormatNodes = 200
	maxFormatBytes = 4096
)

type formatState struct {
	runner   *Runner
	visited  map[*goja.Object]bool
	nodes    int
	written  int
	exceeded bool
}

func (st *formatState) remainingBytes() int {
	rem := maxFormatBytes - st.written
	if rem < 0 {
		return 0
	}
	return rem
}

func truncateUTF8Bytes(s string, maxBytes int, suffix string) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	if maxBytes <= 0 {
		return "", true
	}
	if maxBytes == len(suffix) {
		return suffix, true
	}
	if maxBytes < len(suffix) {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(suffix[cut]) {
			cut--
		}
		return suffix[:cut], true
	}
	cut := maxBytes - len(suffix)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + suffix, true
}

type expectation struct {
	vm          *goja.Runtime
	runner      *Runner
	actual      goja.Value
	negate      bool
	deep        bool
	includeMode bool
}

func newExpectation(vm *goja.Runtime, actual goja.Value, r *Runner) *goja.Object {
	exp := &expectation{
		vm:     vm,
		runner: r,
		actual: actual,
	}
	return exp.toJSObject()
}

func (e *expectation) clone() *expectation {
	return &expectation{
		vm:          e.vm,
		runner:      e.runner,
		actual:      e.actual,
		negate:      e.negate,
		deep:        e.deep,
		includeMode: e.includeMode,
	}
}

func (e *expectation) formatValue(v goja.Value) string {
	return safeFormatValueWithRunner(e.vm, v, e.runner)
}

func (e *expectation) assert(cond bool, posMsgFn, negMsgFn func() string) {
	if e.negate {
		if cond {
			throwAssertionError(e.vm, negMsgFn())
		}
		return
	}
	if !cond {
		throwAssertionError(e.vm, posMsgFn())
	}
}

func (e *expectation) toJSObject() *goja.Object {
	vm := e.vm
	obj := vm.NewObject()

	chainGetter := func(fn func(*expectation) *expectation) goja.Value {
		return vm.ToValue(func(call goja.FunctionCall) goja.Value {
			next := fn(e.clone())
			return next.toJSObject()
		})
	}

	passThrough := func(c *expectation) *expectation { return c }
	for _, name := range []string{
		"to", "be", "been", "is", "that", "which", "and",
		"has", "have", "with", "at", "of", "same", "but", "does",
	} {
		_ = obj.DefineAccessorProperty(name, chainGetter(passThrough), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
	}

	_ = obj.DefineAccessorProperty("not", chainGetter(func(c *expectation) *expectation {
		c.negate = !c.negate
		return c
	}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)

	_ = obj.DefineAccessorProperty("deep", chainGetter(func(c *expectation) *expectation {
		c.deep = true
		return c
	}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)

	// Property assertions
	definePropAssert := func(name string, eval func() bool, posMsgFn, negMsgFn func() string) {
		getter := vm.ToValue(func(call goja.FunctionCall) goja.Value {
			ok := eval()
			e.assert(ok, posMsgFn, negMsgFn)
			return e.clone().toJSObject()
		})
		_ = obj.DefineAccessorProperty(name, getter, nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
	}

	definePropAssert("true",
		func() bool { return isBoolValue(e.actual, true) },
		func() string { return fmt.Sprintf("expected %s to be true", e.formatValue(e.actual)) },
		func() string { return fmt.Sprintf("expected %s not to be true", e.formatValue(e.actual)) },
	)
	definePropAssert("false",
		func() bool { return isBoolValue(e.actual, false) },
		func() string { return fmt.Sprintf("expected %s to be false", e.formatValue(e.actual)) },
		func() string { return fmt.Sprintf("expected %s not to be false", e.formatValue(e.actual)) },
	)
	definePropAssert("null",
		func() bool { return goja.IsNull(e.actual) },
		func() string { return fmt.Sprintf("expected %s to be null", e.formatValue(e.actual)) },
		func() string { return fmt.Sprintf("expected %s not to be null", e.formatValue(e.actual)) },
	)
	definePropAssert("undefined",
		func() bool { return goja.IsUndefined(e.actual) },
		func() string { return fmt.Sprintf("expected %s to be undefined", e.formatValue(e.actual)) },
		func() string { return fmt.Sprintf("expected %s not to be undefined", e.formatValue(e.actual)) },
	)
	definePropAssert("ok",
		func() bool {
			return e.actual != nil && !goja.IsUndefined(e.actual) && !goja.IsNull(e.actual) && e.actual.ToBoolean()
		},
		func() string { return fmt.Sprintf("expected %s to be truthy", e.formatValue(e.actual)) },
		func() string { return fmt.Sprintf("expected %s to be falsy", e.formatValue(e.actual)) },
	)
	definePropAssert("exist",
		func() bool {
			return e.actual != nil && !goja.IsUndefined(e.actual) && !goja.IsNull(e.actual)
		},
		func() string { return fmt.Sprintf("expected %s to exist", e.formatValue(e.actual)) },
		func() string { return fmt.Sprintf("expected %s not to exist", e.formatValue(e.actual)) },
	)
	definePropAssert("empty",
		func() bool { return isEmptyValue(vm, e.actual) },
		func() string { return fmt.Sprintf("expected %s to be empty", e.formatValue(e.actual)) },
		func() string { return fmt.Sprintf("expected %s not to be empty", e.formatValue(e.actual)) },
	)

	// Equality assertions
	equalFn := func(call goja.FunctionCall) goja.Value {
		expected := call.Argument(0)
		var ok bool
		if e.deep {
			ok = deepEqual(vm, e.actual, expected, 0, e.runner)
		} else {
			ok = strictEqual(e.actual, expected)
		}
		e.assert(ok,
			func() string {
				return fmt.Sprintf("expected %s to equal %s", e.formatValue(e.actual), e.formatValue(expected))
			},
			func() string {
				return fmt.Sprintf("expected %s not to equal %s", e.formatValue(e.actual), e.formatValue(expected))
			},
		)
		return e.clone().toJSObject()
	}
	_ = obj.Set("equal", equalFn)
	_ = obj.Set("equals", equalFn)

	_ = obj.Set("eql", func(call goja.FunctionCall) goja.Value {
		expected := call.Argument(0)
		ok := deepEqual(vm, e.actual, expected, 0, e.runner)
		e.assert(ok,
			func() string {
				return fmt.Sprintf("expected %s to deeply equal %s", e.formatValue(e.actual), e.formatValue(expected))
			},
			func() string {
				return fmt.Sprintf("expected %s not to deeply equal %s", e.formatValue(e.actual), e.formatValue(expected))
			},
		)
		return e.clone().toJSObject()
	})

	// Numeric comparisons
	numCmp := func(op string, cmp func(a, b float64) bool) func(goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			target := call.Argument(0)
			a, aOK := toFiniteFloat(e.actual)
			b, bOK := toFiniteFloat(target)
			ok := aOK && bOK && cmp(a, b)
			e.assert(ok,
				func() string {
					return fmt.Sprintf("expected %s to be %s %s", e.formatValue(e.actual), op, e.formatValue(target))
				},
				func() string {
					return fmt.Sprintf("expected %s not to be %s %s", e.formatValue(e.actual), op, e.formatValue(target))
				},
			)
			return e.clone().toJSObject()
		}
	}
	aboveFn := numCmp("above", func(a, b float64) bool { return a > b })
	belowFn := numCmp("below", func(a, b float64) bool { return a < b })
	leastFn := numCmp("at least", func(a, b float64) bool { return a >= b })
	mostFn := numCmp("at most", func(a, b float64) bool { return a <= b })
	_ = obj.Set("above", aboveFn)
	_ = obj.Set("gt", aboveFn)
	_ = obj.Set("below", belowFn)
	_ = obj.Set("lt", belowFn)
	_ = obj.Set("least", leastFn)
	_ = obj.Set("gte", leastFn)
	_ = obj.Set("most", mostFn)
	_ = obj.Set("lte", mostFn)

	// Type assertions (.a / .an)
	typeFn := func(call goja.FunctionCall) goja.Value {
		wantType := strings.ToLower(strings.TrimSpace(call.Argument(0).String()))
		gotType := chaiTypeOf(vm, e.actual)
		ok := gotType == wantType
		e.assert(ok,
			func() string {
				return fmt.Sprintf("expected %s (type %s) to be a %s", e.formatValue(e.actual), gotType, wantType)
			},
			func() string {
				return fmt.Sprintf("expected %s not to be a %s", e.formatValue(e.actual), wantType)
			},
		)
		return e.clone().toJSObject()
	}
	_ = obj.Set("a", typeFn)
	_ = obj.Set("an", typeFn)

	// keys assertion
	keysFn := func(call goja.FunctionCall) goja.Value {
		e.assertKeys(call)
		return e.clone().toJSObject()
	}
	_ = obj.Set("keys", keysFn)

	// include / includes / contain / contains (can be called as fn OR chained like .include.keys(...))
	includeFn := func(call goja.FunctionCall) goja.Value {
		needle := call.Argument(0)
		ok := checkInclude(vm, e.actual, needle, e.deep, e.runner)
		e.assert(ok,
			func() string {
				return fmt.Sprintf("expected %s to include %s", e.formatValue(e.actual), e.formatValue(needle))
			},
			func() string {
				return fmt.Sprintf("expected %s not to include %s", e.formatValue(e.actual), e.formatValue(needle))
			},
		)
		return e.clone().toJSObject()
	}
	for _, name := range []string{"include", "includes", "contain", "contains"} {
		fnObj := vm.ToValue(includeFn).ToObject(vm)
		incCopy := e.clone()
		incCopy.includeMode = true
		_ = fnObj.Set("keys", func(call goja.FunctionCall) goja.Value {
			incCopy.assertKeys(call)
			return incCopy.clone().toJSObject()
		})
		_ = obj.Set(name, fnObj)
	}

	// property(name, val?)
	_ = obj.Set("property", func(call goja.FunctionCall) goja.Value {
		propName := call.Argument(0).String()
		hasProp := false
		var propVal goja.Value = goja.Undefined()
		if e.actual != nil && !goja.IsNull(e.actual) && !goja.IsUndefined(e.actual) {
			targetObj := e.actual.ToObject(vm)
			if targetObj != nil && objectHasProperty(targetObj, propName) {
				hasProp = true
				propVal = safeGetProp(vm, targetObj, propName)
			}
		}

		if len(call.Arguments) >= 2 {
			expectedVal := call.Argument(1)
			valMatch := false
			if hasProp {
				if e.deep {
					valMatch = deepEqual(vm, propVal, expectedVal, 0, e.runner)
				} else {
					valMatch = strictEqual(propVal, expectedVal)
				}
			}
			e.assert(hasProp && valMatch,
				func() string {
					return fmt.Sprintf("expected %s to have property %q equal to %s (got %s)",
						e.formatValue(e.actual), propName, e.formatValue(expectedVal), e.formatValue(propVal))
				},
				func() string {
					return fmt.Sprintf("expected %s not to have property %q equal to %s",
						e.formatValue(e.actual), propName, e.formatValue(expectedVal))
				},
			)
		} else {
			e.assert(hasProp,
				func() string {
					return fmt.Sprintf("expected %s to have property %q", e.formatValue(e.actual), propName)
				},
				func() string {
					return fmt.Sprintf("expected %s not to have property %q", e.formatValue(e.actual), propName)
				},
			)
		}

		next := e.clone()
		if !e.negate && hasProp {
			next.actual = propVal
		}
		return next.toJSObject()
	})

	// lengthOf(n) / length(n)
	lengthFn := func(call goja.FunctionCall) goja.Value {
		wantLen, wantOK := toFiniteFloat(call.Argument(0))
		gotLen, gotOK := valueLength(vm, e.actual)
		ok := wantOK && gotOK && float64(gotLen) == wantLen
		e.assert(ok,
			func() string {
				return fmt.Sprintf("expected %s to have length %s (got %d)", e.formatValue(e.actual), e.formatValue(call.Argument(0)), gotLen)
			},
			func() string {
				return fmt.Sprintf("expected %s not to have length %s", e.formatValue(e.actual), e.formatValue(call.Argument(0)))
			},
		)
		return e.clone().toJSObject()
	}
	_ = obj.Set("lengthOf", lengthFn)
	_ = obj.Set("length", lengthFn)

	// match(regex)
	_ = obj.Set("match", func(call goja.FunctionCall) goja.Value {
		pattern := call.Argument(0)
		ok := matchRegex(vm, e.actual, pattern)
		e.assert(ok,
			func() string {
				return fmt.Sprintf("expected %s to match %s", e.formatValue(e.actual), e.formatValue(pattern))
			},
			func() string {
				return fmt.Sprintf("expected %s not to match %s", e.formatValue(e.actual), e.formatValue(pattern))
			},
		)
		return e.clone().toJSObject()
	})

	// oneOf(list)
	_ = obj.Set("oneOf", func(call goja.FunctionCall) goja.Value {
		listVal := call.Argument(0)
		ok := false
		if isArrayValue(vm, listVal) {
			arrObj := listVal.ToObject(vm)
			n, _ := safeArrayLength(vm, arrObj)
			if n > 0 {
				matchItem := func(item goja.Value) bool {
					if e.deep {
						return deepEqual(vm, e.actual, item, 0, e.runner)
					}
					return strictEqual(e.actual, item)
				}
				keys := arrObj.Keys()
				var indexKeys []string
				for _, k := range keys {
					e.runner.checkBudget(vm)
					if isArrayIndexKey(k, n) {
						indexKeys = append(indexKeys, k)
					}
				}
				if int64(len(indexKeys)) < n && matchItem(goja.Undefined()) {
					ok = true
				} else {
					for _, k := range indexKeys {
						e.runner.checkBudget(vm)
						item := safeGetProp(vm, arrObj, k)
						if matchItem(item) {
							ok = true
							break
						}
					}
				}
			}
		}
		e.assert(ok,
			func() string {
				return fmt.Sprintf("expected %s to be one of %s", e.formatValue(e.actual), e.formatValue(listVal))
			},
			func() string {
				return fmt.Sprintf("expected %s not to be one of %s", e.formatValue(e.actual), e.formatValue(listVal))
			},
		)
		return e.clone().toJSObject()
	})

	return obj
}

func (e *expectation) assertKeys(call goja.FunctionCall) {
	vm := e.vm
	var wantKeys []string
	if len(call.Arguments) == 1 && isArrayValue(vm, call.Argument(0)) {
		arrObj := call.Argument(0).ToObject(vm)
		n, _ := safeArrayLength(vm, arrObj)
		if n > maxHostIterations {
			e.runner.checkBudget(vm)
		}
		for i := int64(0); i < n; i++ {
			e.runner.checkBudget(vm)
			wantKeys = append(wantKeys, safeValueToString(vm, safeGetProp(vm, arrObj, strconv.FormatInt(i, 10)), ""))
		}
	} else {
		for _, arg := range call.Arguments {
			e.runner.checkBudget(vm)
			wantKeys = append(wantKeys, safeValueToString(vm, arg, ""))
		}
	}

	if e.actual == nil || goja.IsNull(e.actual) || goja.IsUndefined(e.actual) {
		e.assert(false,
			func() string {
				return fmt.Sprintf("expected %s to have keys %v", e.formatValue(e.actual), truncateStrings(wantKeys, maxFormatItems))
			},
			func() string { return "expected not to have keys" },
		)
		return
	}
	actualObj := e.actual.ToObject(vm)
	actualKeys := actualObj.Keys()
	actualSet := make(map[string]bool, len(actualKeys))
	for _, k := range actualKeys {
		e.runner.checkBudget(vm)
		actualSet[k] = true
	}

	ok := true
	if e.includeMode {
		for _, wk := range wantKeys {
			e.runner.checkBudget(vm)
			if !actualSet[wk] {
				ok = false
				break
			}
		}
	} else {
		wantSet := make(map[string]bool, len(wantKeys))
		for _, wk := range wantKeys {
			e.runner.checkBudget(vm)
			wantSet[wk] = true
		}
		if len(wantSet) != len(actualSet) {
			ok = false
		} else {
			for wk := range wantSet {
				e.runner.checkBudget(vm)
				if !actualSet[wk] {
					ok = false
					break
				}
			}
		}
	}

	e.assert(ok,
		func() string {
			return fmt.Sprintf("expected %s to have keys %v (got %v)",
				e.formatValue(e.actual), truncateStrings(wantKeys, maxFormatItems), truncateStrings(actualKeys, maxFormatItems))
		},
		func() string {
			return fmt.Sprintf("expected %s not to have keys %v",
				e.formatValue(e.actual), truncateStrings(wantKeys, maxFormatItems))
		},
	)
}

func throwAssertionError(vm *goja.Runtime, msg string) {
	if ctorVal := vm.Get("Error"); ctorVal != nil && !goja.IsUndefined(ctorVal) {
		if errObj, err := vm.New(ctorVal, vm.ToValue(msg)); err == nil && errObj != nil {
			_ = errObj.Set("name", "AssertionError")
			panic(errObj)
		}
	}
	panic(vm.NewTypeError(msg))
}

func safeFormatValue(vm *goja.Runtime, v goja.Value) string {
	return safeFormatValueWithRunner(vm, v, nil)
}

func safeFormatValueWithRunner(vm *goja.Runtime, v goja.Value, r *Runner) string {
	st := &formatState{
		runner:  r,
		visited: make(map[*goja.Object]bool),
	}
	out := formatGojaValue(vm, v, 0, st)
	if len(out) > maxFormatBytes {
		out, _ = truncateUTF8Bytes(out, maxFormatBytes, "... (truncated)")
	}
	return out
}

func formatGojaValue(vm *goja.Runtime, v goja.Value, depth int, st *formatState) string {
	st.runner.checkBudget(vm)
	if st.exceeded || st.nodes >= maxFormatNodes || st.written >= maxFormatBytes {
		st.exceeded = true
		return "[Truncated]"
	}
	st.nodes++

	recordScalar := func(s string) string {
		rem := st.remainingBytes()
		if rem == 0 {
			st.exceeded = true
			return "[Truncated]"
		}
		if len(s) > rem {
			s, _ = truncateUTF8Bytes(s, rem, "... (truncated)")
			st.exceeded = true
		}
		st.written += len(s)
		return s
	}

	if v == nil || goja.IsUndefined(v) {
		return recordScalar("undefined")
	}
	if goja.IsNull(v) {
		return recordScalar("null")
	}
	obj, ok := v.(*goja.Object)
	if !ok {
		if s, isStr := v.Export().(string); isStr {
			rem := st.remainingBytes()
			maxRaw := rem - 2
			if maxRaw < 32 {
				maxRaw = 32
			}
			truncatedStr, wasTrunc := truncateUTF8Bytes(s, maxRaw, "... (truncated)")
			quoted := fmt.Sprintf("%q", truncatedStr)
			if wasTrunc {
				st.exceeded = true
			}
			return recordScalar(quoted)
		}
		return recordScalar(safeValueToString(vm, v, ""))
	}

	if st.visited[obj] {
		return recordScalar("[Circular]")
	}
	if depth >= maxFormatDepth {
		return recordScalar("[MaxDepth]")
	}

	className := obj.ClassName()
	switch className {
	case "Function":
		return recordScalar("[Function]")
	case "RegExp":
		return recordScalar(safeValueToString(vm, obj, "[RegExp]"))
	case "Date":
		if t, ok := getDateTime(vm, obj); ok {
			if math.IsNaN(t) {
				return recordScalar("Invalid Date")
			}
			return recordScalar("Date(" + safeValueToString(vm, obj, fmt.Sprintf("%v", t)) + ")")
		}
		return recordScalar("[Date]")
	case "Array":
		st.visited[obj] = true
		defer delete(st.visited, obj)

		st.written += 2 // "[" + "]"
		n, _ := safeArrayLength(vm, obj)
		limit := n
		if limit > maxFormatItems {
			limit = maxFormatItems
		}
		parts := make([]string, 0, limit+1)
		hitTruncated := false
		for i := int64(0); i < limit; i++ {
			st.runner.checkBudget(vm)
			if st.exceeded || st.nodes >= maxFormatNodes || st.written >= maxFormatBytes {
				st.exceeded = true
				hitTruncated = true
				parts = append(parts, "... [Truncated]")
				break
			}
			if i > 0 {
				st.written += 2 // ", "
			}
			elem, throws := safeGetPropChecked(vm, obj, strconv.FormatInt(i, 10))
			if throws {
				st.written += len("[Throws]")
				parts = append(parts, "[Throws]")
			} else {
				parts = append(parts, formatGojaValue(vm, elem, depth+1, st))
			}
		}
		if !hitTruncated && !st.exceeded && n > maxFormatItems {
			more := fmt.Sprintf("... (%d more)", n-maxFormatItems)
			st.written += len(more)
			parts = append(parts, more)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		st.visited[obj] = true
		defer delete(st.visited, obj)

		st.written += 2 // "{" + "}"
		keys := obj.Keys()
		limit := len(keys)
		if limit > maxFormatItems {
			limit = maxFormatItems
		}
		parts := make([]string, 0, limit+1)
		hitTruncated := false
		for i := 0; i < limit; i++ {
			st.runner.checkBudget(vm)
			if st.exceeded || st.nodes >= maxFormatNodes || st.written >= maxFormatBytes {
				st.exceeded = true
				hitTruncated = true
				parts = append(parts, "... [Truncated]")
				break
			}
			if i > 0 {
				st.written += 2 // ", "
			}
			k, _ := truncateUTF8Bytes(keys[i], 128, "...")
			st.written += len(k) + 2 // k + ": "
			val, throws := safeGetPropChecked(vm, obj, keys[i])
			if throws {
				st.written += len("[Throws]")
				parts = append(parts, k+": [Throws]")
			} else {
				parts = append(parts, k+": "+formatGojaValue(vm, val, depth+1, st))
			}
		}
		if !hitTruncated && !st.exceeded && len(keys) > maxFormatItems {
			more := fmt.Sprintf("... (%d more)", len(keys)-maxFormatItems)
			st.written += len(more)
			parts = append(parts, more)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
}

func safeValueToString(vm *goja.Runtime, v goja.Value, fallback string) string {
	if v == nil || goja.IsUndefined(v) {
		return "undefined"
	}
	if goja.IsNull(v) {
		return "null"
	}
	if vm == nil {
		return v.String()
	}
	var out string
	if err := vm.Try(func() {
		out = v.String()
	}); err != nil {
		return fallback
	}
	return out
}

func safeGetProp(vm *goja.Runtime, obj *goja.Object, key string) goja.Value {
	val, throws := safeGetPropChecked(vm, obj, key)
	if throws {
		return goja.Undefined()
	}
	return val
}

func safeGetPropChecked(vm *goja.Runtime, obj *goja.Object, key string) (goja.Value, bool) {
	if obj == nil {
		return goja.Undefined(), false
	}
	if vm == nil {
		return obj.Get(key), false
	}
	var val goja.Value
	if err := vm.Try(func() {
		val = obj.Get(key)
	}); err != nil {
		return goja.Undefined(), true
	}
	return val, false
}

func safeArrayLength(vm *goja.Runtime, obj *goja.Object) (int64, bool) {
	if obj == nil {
		return 0, false
	}
	lenVal, throws := safeGetPropChecked(vm, obj, "length")
	if throws || lenVal == nil || goja.IsUndefined(lenVal) || goja.IsNull(lenVal) {
		return 0, false
	}
	var n int64
	if vm != nil {
		if err := vm.Try(func() {
			n = lenVal.ToInteger()
		}); err != nil {
			return 0, false
		}
	} else {
		n = lenVal.ToInteger()
	}
	if n < 0 {
		n = 0
	}
	return n, true
}

func isArrayIndexKey(k string, length int64) bool {
	if k == "" || (len(k) > 1 && k[0] == '0') {
		return false
	}
	idx, err := strconv.ParseInt(k, 10, 64)
	if err != nil || idx < 0 || idx >= length {
		return false
	}
	return true
}

func truncateStrings(ss []string, max int) []string {
	if len(ss) <= max {
		return ss
	}
	out := make([]string, 0, max+1)
	out = append(out, ss[:max]...)
	out = append(out, fmt.Sprintf("... (%d more)", len(ss)-max))
	return out
}

func isBoolValue(v goja.Value, want bool) bool {
	if v == nil || goja.IsNull(v) || goja.IsUndefined(v) {
		return false
	}
	if _, isObj := v.(*goja.Object); isObj {
		return false
	}
	b, ok := v.Export().(bool)
	return ok && b == want
}

func toFloatIncludingNaN(v goja.Value) (float64, bool) {
	if v == nil || goja.IsNull(v) || goja.IsUndefined(v) {
		return 0, false
	}
	if _, isObj := v.(*goja.Object); isObj {
		return 0, false
	}
	switch n := v.Export().(type) {
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	case float64:
		return n, true
	default:
		return 0, false
	}
}

func toFiniteFloat(v goja.Value) (float64, bool) {
	n, ok := toFloatIncludingNaN(v)
	if !ok || math.IsNaN(n) {
		return 0, false
	}
	return n, true
}

func strictEqual(a, b goja.Value) bool {
	if a == nil {
		a = goja.Undefined()
	}
	if b == nil {
		b = goja.Undefined()
	}
	return a.StrictEquals(b)
}

func isArrayValue(vm *goja.Runtime, v goja.Value) bool {
	if v == nil || goja.IsNull(v) || goja.IsUndefined(v) {
		return false
	}
	obj, ok := v.(*goja.Object)
	if !ok {
		return false
	}
	return obj.ClassName() == "Array"
}

func chaiTypeOf(vm *goja.Runtime, v goja.Value) string {
	if v == nil || goja.IsUndefined(v) {
		return "undefined"
	}
	if goja.IsNull(v) {
		return "null"
	}
	if isArrayValue(vm, v) {
		return "array"
	}
	if _, ok := goja.AssertFunction(v); ok {
		return "function"
	}
	if _, isObj := v.(*goja.Object); isObj {
		return "object"
	}
	switch v.Export().(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case int64, int, float64:
		return "number"
	default:
		return "object"
	}
}

func valueLength(vm *goja.Runtime, v goja.Value) (int, bool) {
	if v == nil || goja.IsNull(v) || goja.IsUndefined(v) {
		return 0, false
	}
	if isArrayValue(vm, v) {
		n, _ := safeArrayLength(vm, v.ToObject(vm))
		return int(n), true
	}
	if obj, ok := v.(*goja.Object); ok {
		if objectHasProperty(obj, "length") {
			if n, nOK := toFiniteFloat(safeGetProp(vm, obj, "length")); nOK {
				return int(n), true
			}
		}
		return 0, false
	}
	if s, ok := v.Export().(string); ok {
		return len([]rune(s)), true
	}
	return 0, false
}

func isEmptyValue(vm *goja.Runtime, v goja.Value) bool {
	if v == nil || goja.IsNull(v) || goja.IsUndefined(v) {
		return false
	}
	if isArrayValue(vm, v) {
		n, ok := safeArrayLength(vm, v.ToObject(vm))
		return ok && n == 0
	}
	if obj, ok := v.(*goja.Object); ok {
		return len(obj.Keys()) == 0
	}
	if s, ok := v.Export().(string); ok {
		return len(s) == 0
	}
	return false
}

type objPair struct {
	a *goja.Object
	b *goja.Object
}

func getDateTime(vm *goja.Runtime, obj *goja.Object) (float64, bool) {
	if obj == nil {
		return 0, false
	}
	var res goja.Value
	callGetTime := func() {
		if fn, ok := goja.AssertFunction(obj.Get("getTime")); ok {
			if v, err := fn(obj); err == nil {
				res = v
			}
		}
	}
	if vm != nil {
		if err := vm.Try(callGetTime); err != nil {
			return 0, false
		}
	} else {
		callGetTime()
	}
	return toFloatIncludingNaN(res)
}

func datesEqual(vm *goja.Runtime, aObj, bObj *goja.Object) bool {
	ta, okA := getDateTime(vm, aObj)
	tb, okB := getDateTime(vm, bObj)
	if !okA || !okB {
		return false
	}
	if math.IsNaN(ta) && math.IsNaN(tb) {
		return true
	}
	return ta == tb
}

func getRegExpParts(vm *goja.Runtime, obj *goja.Object) (string, string, bool) {
	if obj == nil {
		return "", "", false
	}
	var src, flags string
	read := func() {
		src = obj.Get("source").String()
		flags = obj.Get("flags").String()
	}
	if vm != nil {
		if err := vm.Try(read); err != nil {
			return "", "", false
		}
	} else {
		read()
	}
	return src, flags, true
}

func regExpsEqual(vm *goja.Runtime, aObj, bObj *goja.Object) bool {
	sa, fa, okA := getRegExpParts(vm, aObj)
	sb, fb, okB := getRegExpParts(vm, bObj)
	if !okA || !okB {
		return false
	}
	return sa == sb && fa == fb
}

func deepEqual(vm *goja.Runtime, a, b goja.Value, depth int, r *Runner) bool {
	return deepEqualWithVisited(vm, a, b, depth, make(map[objPair]bool), r)
}

func deepEqualWithVisited(vm *goja.Runtime, a, b goja.Value, depth int, visited map[objPair]bool, r *Runner) bool {
	r.checkBudget(vm)
	if depth > 64 {
		return false
	}
	if strictEqual(a, b) {
		return true
	}
	if a == nil || b == nil || goja.IsNull(a) || goja.IsNull(b) || goja.IsUndefined(a) || goja.IsUndefined(b) {
		return false
	}
	aObj, aIsObj := a.(*goja.Object)
	bObj, bIsObj := b.(*goja.Object)
	if !aIsObj || !bIsObj {
		fa, okA := toFloatIncludingNaN(a)
		fb, okB := toFloatIncludingNaN(b)
		if okA && okB && math.IsNaN(fa) && math.IsNaN(fb) {
			return true
		}
		return false
	}

	pair := objPair{a: aObj, b: bObj}
	if visited[pair] {
		return true
	}
	visited[pair] = true
	defer delete(visited, pair)

	aClass := aObj.ClassName()
	bClass := bObj.ClassName()
	if aClass == "Date" || bClass == "Date" {
		if aClass != bClass {
			return false
		}
		return datesEqual(vm, aObj, bObj)
	}
	if aClass == "RegExp" || bClass == "RegExp" {
		if aClass != bClass {
			return false
		}
		return regExpsEqual(vm, aObj, bObj)
	}

	aArr := aClass == "Array"
	bArr := bClass == "Array"
	if aArr != bArr {
		return false
	}
	if aArr {
		la, okA := safeArrayLength(vm, aObj)
		lb, okB := safeArrayLength(vm, bObj)
		if !okA || !okB || la != lb {
			return false
		}
		if la <= 1024 {
			for i := int64(0); i < la; i++ {
				r.checkBudget(vm)
				idx := strconv.FormatInt(i, 10)
				if !deepEqualWithVisited(vm, safeGetProp(vm, aObj, idx), safeGetProp(vm, bObj, idx), depth+1, visited, r) {
					return false
				}
			}
			return true
		}
		keysA := aObj.Keys()
		keysB := bObj.Keys()
		seen := make(map[string]struct{}, len(keysA)+len(keysB))
		var union []string
		for _, k := range keysA {
			r.checkBudget(vm)
			if isArrayIndexKey(k, la) {
				if _, exists := seen[k]; !exists {
					seen[k] = struct{}{}
					union = append(union, k)
				}
			}
		}
		for _, k := range keysB {
			r.checkBudget(vm)
			if isArrayIndexKey(k, lb) {
				if _, exists := seen[k]; !exists {
					seen[k] = struct{}{}
					union = append(union, k)
				}
			}
		}
		for _, k := range union {
			r.checkBudget(vm)
			if !deepEqualWithVisited(vm, safeGetProp(vm, aObj, k), safeGetProp(vm, bObj, k), depth+1, visited, r) {
				return false
			}
		}
		return true
	}

	keysA := aObj.Keys()
	keysB := bObj.Keys()
	if len(keysA) != len(keysB) {
		return false
	}
	sort.Strings(keysA)
	sort.Strings(keysB)
	for i := range keysA {
		r.checkBudget(vm)
		if keysA[i] != keysB[i] {
			return false
		}
	}
	for _, k := range keysA {
		r.checkBudget(vm)
		if !deepEqualWithVisited(vm, safeGetProp(vm, aObj, k), safeGetProp(vm, bObj, k), depth+1, visited, r) {
			return false
		}
	}
	return true
}

func checkInclude(vm *goja.Runtime, haystack, needle goja.Value, deep bool, r *Runner) bool {
	if haystack == nil || goja.IsNull(haystack) || goja.IsUndefined(haystack) {
		return false
	}
	if _, isObj := haystack.(*goja.Object); !isObj {
		if s, ok := haystack.Export().(string); ok {
			if needle == nil || goja.IsNull(needle) || goja.IsUndefined(needle) {
				return false
			}
			return strings.Contains(s, safeValueToString(vm, needle, ""))
		}
	}
	if isArrayValue(vm, haystack) {
		arrObj := haystack.ToObject(vm)
		n, _ := safeArrayLength(vm, arrObj)
		if n <= 0 {
			return false
		}
		matchItem := func(item goja.Value) bool {
			if deep {
				return deepEqual(vm, item, needle, 0, r)
			}
			return strictEqual(item, needle)
		}
		keys := arrObj.Keys()
		var indexKeys []string
		for _, k := range keys {
			r.checkBudget(vm)
			if isArrayIndexKey(k, n) {
				indexKeys = append(indexKeys, k)
			}
		}
		if int64(len(indexKeys)) < n && matchItem(goja.Undefined()) {
			return true
		}
		for _, k := range indexKeys {
			r.checkBudget(vm)
			item := safeGetProp(vm, arrObj, k)
			if matchItem(item) {
				return true
			}
		}
		return false
	}
	if hObj, ok := haystack.(*goja.Object); ok {
		if nObj, ok := needle.(*goja.Object); ok && !isArrayValue(vm, needle) {
			for _, k := range nObj.Keys() {
				r.checkBudget(vm)
				if !objectHasProperty(hObj, k) {
					return false
				}
				if deep {
					if !deepEqual(vm, safeGetProp(vm, hObj, k), safeGetProp(vm, nObj, k), 0, r) {
						return false
					}
				} else if !strictEqual(safeGetProp(vm, hObj, k), safeGetProp(vm, nObj, k)) {
					return false
				}
			}
			return true
		}
	}
	return false
}

func objectHasProperty(obj *goja.Object, name string) bool {
	for cur := obj; cur != nil; cur = cur.Prototype() {
		for _, k := range cur.GetOwnPropertyNames() {
			if k == name {
				return true
			}
		}
	}
	return false
}

func matchRegex(vm *goja.Runtime, actual, pattern goja.Value) bool {
	if actual == nil || goja.IsNull(actual) || goja.IsUndefined(actual) {
		return false
	}
	if _, isObj := actual.(*goja.Object); isObj {
		return false
	}
	s, ok := actual.Export().(string)
	if !ok {
		return false
	}
	if pObj, isObj := pattern.(*goja.Object); isObj && pObj.ClassName() == "RegExp" {
		if testFn, fnOK := goja.AssertFunction(pObj.Get("test")); fnOK {
			res, err := testFn(pObj, vm.ToValue(s))
			if err == nil && res != nil {
				return res.ToBoolean()
			}
		}
	}
	patStr := pattern.String()
	re, err := regexp.Compile(patStr)
	if err != nil {
		return false
	}
	return re.MatchString(s)
}
