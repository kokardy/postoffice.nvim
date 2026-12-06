package script

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"

	"github.com/dop251/goja"
)

type expectation struct {
	vm          *goja.Runtime
	actual      goja.Value
	negate      bool
	deep        bool
	includeMode bool
}

func newExpectation(vm *goja.Runtime, actual goja.Value) *goja.Object {
	exp := &expectation{
		vm:     vm,
		actual: actual,
	}
	return exp.toJSObject()
}

func (e *expectation) clone() *expectation {
	return &expectation{
		vm:          e.vm,
		actual:      e.actual,
		negate:      e.negate,
		deep:        e.deep,
		includeMode: e.includeMode,
	}
}

func (e *expectation) assert(cond bool, posMsg, negMsg string) {
	if e.negate {
		if cond {
			throwAssertionError(e.vm, negMsg)
		}
		return
	}
	if !cond {
		throwAssertionError(e.vm, posMsg)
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
	definePropAssert := func(name string, eval func() (bool, string, string)) {
		getter := vm.ToValue(func(call goja.FunctionCall) goja.Value {
			ok, posMsg, negMsg := eval()
			e.assert(ok, posMsg, negMsg)
			return e.clone().toJSObject()
		})
		_ = obj.DefineAccessorProperty(name, getter, nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
	}

	definePropAssert("true", func() (bool, string, string) {
		ok := isBoolValue(e.actual, true)
		return ok, fmt.Sprintf("expected %s to be true", valRepr(e.actual)), fmt.Sprintf("expected %s not to be true", valRepr(e.actual))
	})
	definePropAssert("false", func() (bool, string, string) {
		ok := isBoolValue(e.actual, false)
		return ok, fmt.Sprintf("expected %s to be false", valRepr(e.actual)), fmt.Sprintf("expected %s not to be false", valRepr(e.actual))
	})
	definePropAssert("null", func() (bool, string, string) {
		ok := goja.IsNull(e.actual)
		return ok, fmt.Sprintf("expected %s to be null", valRepr(e.actual)), fmt.Sprintf("expected %s not to be null", valRepr(e.actual))
	})
	definePropAssert("undefined", func() (bool, string, string) {
		ok := goja.IsUndefined(e.actual)
		return ok, fmt.Sprintf("expected %s to be undefined", valRepr(e.actual)), fmt.Sprintf("expected %s not to be undefined", valRepr(e.actual))
	})
	definePropAssert("ok", func() (bool, string, string) {
		ok := e.actual != nil && !goja.IsUndefined(e.actual) && !goja.IsNull(e.actual) && e.actual.ToBoolean()
		return ok, fmt.Sprintf("expected %s to be truthy", valRepr(e.actual)), fmt.Sprintf("expected %s to be falsy", valRepr(e.actual))
	})
	definePropAssert("exist", func() (bool, string, string) {
		ok := e.actual != nil && !goja.IsUndefined(e.actual) && !goja.IsNull(e.actual)
		return ok, fmt.Sprintf("expected %s to exist", valRepr(e.actual)), fmt.Sprintf("expected %s not to exist", valRepr(e.actual))
	})
	definePropAssert("empty", func() (bool, string, string) {
		ok := isEmptyValue(vm, e.actual)
		return ok, fmt.Sprintf("expected %s to be empty", valRepr(e.actual)), fmt.Sprintf("expected %s not to be empty", valRepr(e.actual))
	})

	// Equality assertions
	equalFn := func(call goja.FunctionCall) goja.Value {
		expected := call.Argument(0)
		var ok bool
		if e.deep {
			ok = deepEqual(vm, e.actual, expected, 0)
		} else {
			ok = strictEqual(e.actual, expected)
		}
		e.assert(ok,
			fmt.Sprintf("expected %s to equal %s", valRepr(e.actual), valRepr(expected)),
			fmt.Sprintf("expected %s not to equal %s", valRepr(e.actual), valRepr(expected)),
		)
		return e.clone().toJSObject()
	}
	_ = obj.Set("equal", equalFn)
	_ = obj.Set("equals", equalFn)

	_ = obj.Set("eql", func(call goja.FunctionCall) goja.Value {
		expected := call.Argument(0)
		ok := deepEqual(vm, e.actual, expected, 0)
		e.assert(ok,
			fmt.Sprintf("expected %s to deeply equal %s", valRepr(e.actual), valRepr(expected)),
			fmt.Sprintf("expected %s not to deeply equal %s", valRepr(e.actual), valRepr(expected)),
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
				fmt.Sprintf("expected %s to be %s %s", valRepr(e.actual), op, valRepr(target)),
				fmt.Sprintf("expected %s not to be %s %s", valRepr(e.actual), op, valRepr(target)),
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
			fmt.Sprintf("expected %s (type %s) to be a %s", valRepr(e.actual), gotType, wantType),
			fmt.Sprintf("expected %s not to be a %s", valRepr(e.actual), wantType),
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
		ok := checkInclude(vm, e.actual, needle, e.deep)
		e.assert(ok,
			fmt.Sprintf("expected %s to include %s", valRepr(e.actual), valRepr(needle)),
			fmt.Sprintf("expected %s not to include %s", valRepr(e.actual), valRepr(needle)),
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
				propVal = targetObj.Get(propName)
			}
		}

		if len(call.Arguments) >= 2 {
			expectedVal := call.Argument(1)
			valMatch := false
			if hasProp {
				if e.deep {
					valMatch = deepEqual(vm, propVal, expectedVal, 0)
				} else {
					valMatch = strictEqual(propVal, expectedVal)
				}
			}
			e.assert(hasProp && valMatch,
				fmt.Sprintf("expected %s to have property %q equal to %s (got %s)", valRepr(e.actual), propName, valRepr(expectedVal), valRepr(propVal)),
				fmt.Sprintf("expected %s not to have property %q equal to %s", valRepr(e.actual), propName, valRepr(expectedVal)),
			)
		} else {
			e.assert(hasProp,
				fmt.Sprintf("expected %s to have property %q", valRepr(e.actual), propName),
				fmt.Sprintf("expected %s not to have property %q", valRepr(e.actual), propName),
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
			fmt.Sprintf("expected %s to have length %s (got %d)", valRepr(e.actual), valRepr(call.Argument(0)), gotLen),
			fmt.Sprintf("expected %s not to have length %s", valRepr(e.actual), valRepr(call.Argument(0))),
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
			fmt.Sprintf("expected %s to match %s", valRepr(e.actual), valRepr(pattern)),
			fmt.Sprintf("expected %s not to match %s", valRepr(e.actual), valRepr(pattern)),
		)
		return e.clone().toJSObject()
	})

	// oneOf(list)
	_ = obj.Set("oneOf", func(call goja.FunctionCall) goja.Value {
		listVal := call.Argument(0)
		ok := false
		if isArrayValue(vm, listVal) {
			arrObj := listVal.ToObject(vm)
			n := int(arrObj.Get("length").ToInteger())
			for i := 0; i < n; i++ {
				item := arrObj.Get(fmt.Sprintf("%d", i))
				if e.deep {
					if deepEqual(vm, e.actual, item, 0) {
						ok = true
						break
					}
				} else if strictEqual(e.actual, item) {
					ok = true
					break
				}
			}
		}
		e.assert(ok,
			fmt.Sprintf("expected %s to be one of %s", valRepr(e.actual), valRepr(listVal)),
			fmt.Sprintf("expected %s not to be one of %s", valRepr(e.actual), valRepr(listVal)),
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
		n := int(arrObj.Get("length").ToInteger())
		for i := 0; i < n; i++ {
			wantKeys = append(wantKeys, arrObj.Get(fmt.Sprintf("%d", i)).String())
		}
	} else {
		for _, arg := range call.Arguments {
			wantKeys = append(wantKeys, arg.String())
		}
	}

	if e.actual == nil || goja.IsNull(e.actual) || goja.IsUndefined(e.actual) {
		e.assert(false, fmt.Sprintf("expected %s to have keys %v", valRepr(e.actual), wantKeys), "expected not to have keys")
		return
	}
	actualObj := e.actual.ToObject(vm)
	actualKeys := actualObj.Keys()
	actualSet := make(map[string]bool, len(actualKeys))
	for _, k := range actualKeys {
		actualSet[k] = true
	}

	ok := true
	if e.includeMode {
		for _, wk := range wantKeys {
			if !actualSet[wk] {
				ok = false
				break
			}
		}
	} else {
		wantSet := make(map[string]bool, len(wantKeys))
		for _, wk := range wantKeys {
			wantSet[wk] = true
		}
		if len(wantSet) != len(actualSet) {
			ok = false
		} else {
			for wk := range wantSet {
				if !actualSet[wk] {
					ok = false
					break
				}
			}
		}
	}

	e.assert(ok,
		fmt.Sprintf("expected %s to have keys %v (got %v)", valRepr(e.actual), wantKeys, actualKeys),
		fmt.Sprintf("expected %s not to have keys %v", valRepr(e.actual), wantKeys),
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

func valRepr(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) {
		return "undefined"
	}
	if goja.IsNull(v) {
		return "null"
	}
	return fmt.Sprintf("%v", v.Export())
}

func isBoolValue(v goja.Value, want bool) bool {
	if v == nil || goja.IsNull(v) || goja.IsUndefined(v) {
		return false
	}
	b, ok := v.Export().(bool)
	return ok && b == want
}

func toFiniteFloat(v goja.Value) (float64, bool) {
	if v == nil || goja.IsNull(v) || goja.IsUndefined(v) {
		return 0, false
	}
	switch n := v.Export().(type) {
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	case float64:
		if math.IsNaN(n) {
			return 0, false
		}
		return n, true
	default:
		return 0, false
	}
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
	if s, ok := v.Export().(string); ok {
		return len([]rune(s)), true
	}
	if isArrayValue(vm, v) {
		obj := v.ToObject(vm)
		return int(obj.Get("length").ToInteger()), true
	}
	if obj, ok := v.(*goja.Object); ok && objectHasProperty(obj, "length") {
		if n, nOK := toFiniteFloat(obj.Get("length")); nOK {
			return int(n), true
		}
	}
	return 0, false
}

func isEmptyValue(vm *goja.Runtime, v goja.Value) bool {
	if v == nil || goja.IsNull(v) || goja.IsUndefined(v) {
		return false
	}
	if s, ok := v.Export().(string); ok {
		return len(s) == 0
	}
	if isArrayValue(vm, v) {
		return v.ToObject(vm).Get("length").ToInteger() == 0
	}
	if obj, ok := v.(*goja.Object); ok {
		return len(obj.Keys()) == 0
	}
	return false
}

func deepEqual(vm *goja.Runtime, a, b goja.Value, depth int) bool {
	if depth > 64 {
		return false
	}
	if strictEqual(a, b) {
		return true
	}
	if a == nil || b == nil || goja.IsNull(a) || goja.IsNull(b) || goja.IsUndefined(a) || goja.IsUndefined(b) {
		return false
	}
	aArr := isArrayValue(vm, a)
	bArr := isArrayValue(vm, b)
	if aArr != bArr {
		return false
	}
	aObj, aIsObj := a.(*goja.Object)
	bObj, bIsObj := b.(*goja.Object)
	if !aIsObj || !bIsObj {
		return false
	}
	if aArr {
		la := int(aObj.Get("length").ToInteger())
		lb := int(bObj.Get("length").ToInteger())
		if la != lb {
			return false
		}
		for i := 0; i < la; i++ {
			idx := fmt.Sprintf("%d", i)
			if !deepEqual(vm, aObj.Get(idx), bObj.Get(idx), depth+1) {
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
		if keysA[i] != keysB[i] {
			return false
		}
	}
	for _, k := range keysA {
		if !deepEqual(vm, aObj.Get(k), bObj.Get(k), depth+1) {
			return false
		}
	}
	return true
}

func checkInclude(vm *goja.Runtime, haystack, needle goja.Value, deep bool) bool {
	if haystack == nil || goja.IsNull(haystack) || goja.IsUndefined(haystack) {
		return false
	}
	if s, ok := haystack.Export().(string); ok {
		if needle == nil || goja.IsNull(needle) || goja.IsUndefined(needle) {
			return false
		}
		return strings.Contains(s, needle.String())
	}
	if isArrayValue(vm, haystack) {
		arrObj := haystack.ToObject(vm)
		n := int(arrObj.Get("length").ToInteger())
		for i := 0; i < n; i++ {
			item := arrObj.Get(fmt.Sprintf("%d", i))
			if deep {
				if deepEqual(vm, item, needle, 0) {
					return true
				}
			} else if strictEqual(item, needle) {
				return true
			}
		}
		return false
	}
	if hObj, ok := haystack.(*goja.Object); ok {
		if nObj, ok := needle.(*goja.Object); ok && !isArrayValue(vm, needle) {
			for _, k := range nObj.Keys() {
				if !objectHasProperty(hObj, k) {
					return false
				}
				if deep {
					if !deepEqual(vm, hObj.Get(k), nObj.Get(k), 0) {
						return false
					}
				} else if !strictEqual(hObj.Get(k), nObj.Get(k)) {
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
