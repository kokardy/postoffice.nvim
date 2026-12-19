package script

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dop251/goja"
	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

const (
	DefaultTimeout            = 5 * time.Second
	maxHostIterations         = 100000
	maxConsoleLogs            = 200
	maxConsoleLogMessageBytes = 4096
	maxConsoleTotalBytes      = 256 * 1024 // 256 KB
	maxTests                  = 500
	maxTestNameBytes          = 512
	maxTestErrorBytes         = 2048
	maxScriptErrors           = 50
	maxScriptErrorBytes       = 4096
)

type scriptTimeoutError struct {
	msg string
}

func (e scriptTimeoutError) Error() string {
	return e.msg
}

// TestResult は pm.test() 1件の実行結果を表す。
type TestResult struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Error  string `json:"error,omitempty"`
}

// ConsoleLog は console.* の出力 1行を表す。
type ConsoleLog struct {
	Level   string `json:"level"`
	Message string `json:"message"`
}

// Header はスクリプト内で参照・変更される HTTP ヘッダを表す。
type Header struct {
	Key   string
	Value string
}

// RequestState は prerequest スクリプトから参照・変更されるリクエスト状態を表す。
type RequestState struct {
	Method   string
	URL      string
	Headers  []Header
	BodyMode string
	BodyRaw  string
}

// ResponseInfo は test スクリプトに公開する HTTP レスポンス情報を表す。
type ResponseInfo struct {
	Code         int
	Status       string
	ResponseTime int64
	ResponseSize int
	Headers      []Header
	Body         []byte
}

// RunOptions はスクリプト実行時のコンテキスト情報を表す。
type RunOptions struct {
	EventName   string // "prerequest" or "test"
	RequestName string
	RequestID   string
	Resolver    *vars.Resolver
	Request     *RequestState
	Response    *ResponseInfo
	Timeout     time.Duration
}

// Runner は複数スクリプト（Collection -> Folder -> Request）を通して結果を蓄積する。
type Runner struct {
	opts                  RunOptions
	deadline              time.Time
	hostSteps             int
	consoleTotalBytes     int
	consoleTruncated      bool
	testsTruncated        bool
	scriptErrorsTruncated bool
	Tests                 []TestResult
	ConsoleLogs           []ConsoleLog
	ScriptErrors          []string
	Warnings              []string
}

// NewRunner は新しい Runner を生成する。
func NewRunner(opts RunOptions) *Runner {
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	return &Runner{
		opts: opts,
	}
}

func (r *Runner) checkBudget(vm *goja.Runtime) {
	if r == nil {
		return
	}
	r.hostSteps++
	if r.hostSteps > maxHostIterations {
		if vm != nil {
			vm.Interrupt("script execution timed out")
		}
		panic(scriptTimeoutError{msg: "script execution timed out: host iteration budget exceeded"})
	}
	if r.hostSteps == 1 || r.hostSteps&0xf == 0 {
		if !r.deadline.IsZero() && time.Now().After(r.deadline) {
			if vm != nil {
				vm.Interrupt("script execution timed out")
			}
			panic(scriptTimeoutError{msg: "script execution timed out"})
		}
	}
}

func (r *Runner) appendConsoleLog(level, msg string) {
	msg, _ = truncateUTF8Bytes(msg, maxConsoleLogMessageBytes, "... (truncated)")
	if r.consoleTruncated || len(r.ConsoleLogs) >= maxConsoleLogs || r.consoleTotalBytes+len(msg) > maxConsoleTotalBytes {
		if !r.consoleTruncated {
			r.consoleTruncated = true
			r.Warnings = append(r.Warnings, fmt.Sprintf("Console log output exceeded limit (%d entries / %dKB); remaining logs were omitted", maxConsoleLogs, maxConsoleTotalBytes/1024))
		}
		return
	}
	r.ConsoleLogs = append(r.ConsoleLogs, ConsoleLog{
		Level:   level,
		Message: msg,
	})
	r.consoleTotalBytes += len(msg)
}

func (r *Runner) appendTestResult(tr TestResult) {
	tr.Name, _ = truncateUTF8Bytes(tr.Name, maxTestNameBytes, "... (truncated)")
	tr.Error, _ = truncateUTF8Bytes(tr.Error, maxTestErrorBytes, "... (truncated)")
	if r.testsTruncated || len(r.Tests) >= maxTests {
		if !r.testsTruncated {
			r.testsTruncated = true
			r.Warnings = append(r.Warnings, fmt.Sprintf("pm.test count exceeded limit (%d); remaining test results were omitted", maxTests))
		}
		return
	}
	r.Tests = append(r.Tests, tr)
}

func (r *Runner) appendScriptError(msg string) {
	msg, _ = truncateUTF8Bytes(msg, maxScriptErrorBytes, "... (truncated)")
	if r.scriptErrorsTruncated || len(r.ScriptErrors) >= maxScriptErrors {
		if !r.scriptErrorsTruncated {
			r.scriptErrorsTruncated = true
			r.Warnings = append(r.Warnings, fmt.Sprintf("Script error count exceeded limit (%d); remaining errors were omitted", maxScriptErrors))
		}
		return
	}
	r.ScriptErrors = append(r.ScriptErrors, msg)
}

// Run は 1つの JS スクリプトを実行する。エラー発生時は ScriptErrors に記録して継続可能とする。
func (r *Runner) Run(code string) {
	if strings.TrimSpace(code) == "" {
		return
	}

	vm := goja.New()
	r.deadline = time.Now().Add(r.opts.Timeout)
	r.hostSteps = 0
	timer := time.AfterFunc(r.opts.Timeout, func() {
		vm.Interrupt("script execution timed out")
	})
	defer func() {
		timer.Stop()
		r.deadline = time.Time{}
		if rec := recover(); rec != nil {
			if te, ok := rec.(scriptTimeoutError); ok {
				r.appendScriptError(te.Error())
				return
			}
			panic(rec)
		}
	}()

	r.setupGlobals(vm)
	r.setupConsole(vm)
	r.setupPM(vm)

	if _, err := vm.RunString(code); err != nil {
		r.appendScriptError(formatScriptError(vm, err))
	}
}

// MaskedConsoleLogs は機密値をマスクした ConsoleLog スライスを返す。
func (r *Runner) MaskedConsoleLogs() []ConsoleLog {
	if len(r.ConsoleLogs) == 0 {
		return nil
	}
	out := make([]ConsoleLog, len(r.ConsoleLogs))
	for i, l := range r.ConsoleLogs {
		msg := l.Message
		if r.opts.Resolver != nil {
			msg = r.opts.Resolver.Mask(msg)
		}
		out[i] = ConsoleLog{
			Level:   l.Level,
			Message: msg,
		}
	}
	return out
}

// MaskedScriptErrors は機密値をマスクした ScriptErrors スライスを返す。
func (r *Runner) MaskedScriptErrors() []string {
	if len(r.ScriptErrors) == 0 {
		return nil
	}
	out := make([]string, len(r.ScriptErrors))
	for i, e := range r.ScriptErrors {
		if r.opts.Resolver != nil {
			out[i] = r.opts.Resolver.Mask(e)
		} else {
			out[i] = e
		}
	}
	return out
}

func (r *Runner) setupGlobals(vm *goja.Runtime) {
	_ = vm.Set("btoa", func(call goja.FunctionCall) goja.Value {
		s := call.Argument(0).String()
		return vm.ToValue(base64.StdEncoding.EncodeToString([]byte(s)))
	})
	_ = vm.Set("atob", func(call goja.FunctionCall) goja.Value {
		s := call.Argument(0).String()
		decoded, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
		}
		if err != nil {
			panic(vm.NewTypeError("InvalidCharacterError: invalid base64 string"))
		}
		return vm.ToValue(string(decoded))
	})
}

func (r *Runner) setupConsole(vm *goja.Runtime) {
	console := vm.NewObject()
	logFn := func(level string) func(goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			r.checkBudget(vm)
			if r.consoleTruncated {
				return goja.Undefined()
			}
			var sb strings.Builder
			for i, arg := range call.Arguments {
				r.checkBudget(vm)
				rem := maxConsoleLogMessageBytes - sb.Len()
				if i > 0 {
					if rem <= 1 {
						break
					}
					sb.WriteByte(' ')
					rem--
				} else if rem <= 0 {
					break
				}
				part := formatConsoleArg(vm, arg, r)
				if len(part) > rem {
					part, _ = truncateUTF8Bytes(part, rem, "... (truncated)")
					sb.WriteString(part)
					break
				}
				sb.WriteString(part)
			}
			r.appendConsoleLog(level, sb.String())
			return goja.Undefined()
		}
	}
	_ = console.Set("log", logFn("log"))
	_ = console.Set("info", logFn("info"))
	_ = console.Set("warn", logFn("warn"))
	_ = console.Set("error", logFn("error"))
	_ = vm.Set("console", console)
}

func formatConsoleArg(vm *goja.Runtime, v goja.Value, r *Runner) string {
	if v == nil || goja.IsUndefined(v) {
		return "undefined"
	}
	if goja.IsNull(v) {
		return "null"
	}
	if _, ok := v.(*goja.Object); ok {
		st := &formatState{
			runner:  r,
			visited: make(map[*goja.Object]bool),
		}
		out := formatConsoleJSONLike(vm, v, 0, st)
		if len(out) > maxFormatBytes {
			out, _ = truncateUTF8Bytes(out, maxFormatBytes, "... (truncated)")
		}
		return out
	}
	out := safeValueToString(vm, v, "")
	if len(out) > maxConsoleLogMessageBytes {
		out, _ = truncateUTF8Bytes(out, maxConsoleLogMessageBytes, "... (truncated)")
	}
	return out
}

func formatConsoleJSONLike(vm *goja.Runtime, v goja.Value, depth int, st *formatState) string {
	st.runner.checkBudget(vm)
	if st.exceeded || st.nodes >= maxFormatNodes || st.written >= maxFormatBytes {
		st.exceeded = true
		return `"[Truncated]"`
	}
	st.nodes++

	recordJSONScalar := func(s string) string {
		rem := st.remainingBytes()
		if rem == 0 || len(s) > rem {
			st.exceeded = true
			return `"[Truncated]"`
		}
		st.written += len(s)
		return s
	}

	if v == nil || goja.IsUndefined(v) {
		return recordJSONScalar("null")
	}
	if goja.IsNull(v) {
		return recordJSONScalar("null")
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
			b, _ := json.Marshal(truncatedStr)
			if wasTrunc {
				st.exceeded = true
			}
			out := string(b)
			st.written += len(out)
			return out
		}
		return recordJSONScalar(safeValueToString(vm, v, "null"))
	}
	if st.visited[obj] {
		return recordJSONScalar(`"[Circular]"`)
	}
	if depth >= maxFormatDepth {
		return recordJSONScalar(`"[MaxDepth]"`)
	}
	className := obj.ClassName()
	if className == "Function" {
		return recordJSONScalar(`"[Function]"`)
	}
	if className == "Date" || className == "RegExp" {
		s := safeValueToString(vm, obj, "["+className+"]")
		rem := st.remainingBytes()
		if rem < 2 {
			st.exceeded = true
			return `"[Truncated]"`
		}
		var wasTrunc bool
		s, wasTrunc = truncateUTF8Bytes(s, rem, "... (truncated)")
		if wasTrunc {
			st.exceeded = true
		}
		b, _ := json.Marshal(s)
		out := string(b)
		st.written += len(out)
		return out
	}
	st.visited[obj] = true
	defer delete(st.visited, obj)

	if className == "Array" {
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
				parts = append(parts, `"[Truncated]"`)
				break
			}
			if i > 0 {
				st.written++ // ","
			}
			elem, throws := safeGetPropChecked(vm, obj, fmt.Sprintf("%d", i))
			if throws {
				st.written += len(`"[Throws]"`)
				parts = append(parts, `"[Throws]"`)
			} else {
				parts = append(parts, formatConsoleJSONLike(vm, elem, depth+1, st))
			}
		}
		if !hitTruncated && !st.exceeded && n > maxFormatItems {
			more := fmt.Sprintf(`"... (%d more)"`, n-maxFormatItems)
			st.written += len(more)
			parts = append(parts, more)
		}
		return "[" + strings.Join(parts, ",") + "]"
	}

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
			parts = append(parts, `"...":"[Truncated]"`)
			break
		}
		val, throws := safeGetPropChecked(vm, obj, keys[i])
		if !throws && goja.IsUndefined(val) {
			continue
		}
		if len(parts) > 0 {
			st.written++ // ","
		}
		k, _ := truncateUTF8Bytes(keys[i], 128, "...")
		kb, _ := json.Marshal(k)
		st.written += len(kb) + 1 // key + ":"
		if throws {
			st.written += len(`"[Throws]"`)
			parts = append(parts, string(kb)+`:`+`"[Throws]"`)
		} else {
			parts = append(parts, string(kb)+`:`+formatConsoleJSONLike(vm, val, depth+1, st))
		}
	}
	if !hitTruncated && !st.exceeded && len(keys) > maxFormatItems {
		more := fmt.Sprintf(`"...":"(%d more)"`, len(keys)-maxFormatItems)
		st.written += len(more)
		parts = append(parts, more)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func (r *Runner) setupPM(vm *goja.Runtime) {
	pm := vm.NewObject()

	_ = pm.Set("environment", r.buildScopeStore(vm, "environment"))
	_ = pm.Set("collectionVariables", r.buildScopeStore(vm, "collection"))
	_ = pm.Set("globals", r.buildScopeStore(vm, "global"))
	_ = pm.Set("variables", r.buildVariablesStore(vm))

	info := vm.NewObject()
	_ = info.Set("eventName", r.opts.EventName)
	_ = info.Set("requestName", r.opts.RequestName)
	_ = info.Set("requestId", r.opts.RequestID)
	_ = pm.Set("info", info)

	if r.opts.Request != nil {
		_ = pm.Set("request", r.buildRequestObject(vm, r.opts.Request))
	}
	if r.opts.Response != nil {
		_ = pm.Set("response", r.buildResponseObject(vm, r.opts.Response))
	}

	_ = pm.Set("test", func(call goja.FunctionCall) goja.Value {
		r.checkBudget(vm)
		name := call.Argument(0).String()
		fn, ok := goja.AssertFunction(call.Argument(1))
		if !ok {
			r.appendTestResult(TestResult{
				Name:   name,
				Passed: false,
				Error:  "pm.test callback is not a function",
			})
			return goja.Undefined()
		}

		_, err := fn(goja.Undefined())
		if err != nil {
			var intr *goja.InterruptedError
			if errors.As(err, &intr) {
				panic(err)
			}
			r.appendTestResult(TestResult{
				Name:   name,
				Passed: false,
				Error:  formatScriptError(vm, err),
			})
			return goja.Undefined()
		}
		r.appendTestResult(TestResult{
			Name:   name,
			Passed: true,
		})
		return goja.Undefined()
	})

	_ = pm.Set("expect", func(call goja.FunctionCall) goja.Value {
		return newExpectation(vm, call.Argument(0), r)
	})

	_ = vm.Set("pm", pm)
}

func (r *Runner) buildScopeStore(vm *goja.Runtime, scope string) *goja.Object {
	obj := vm.NewObject()
	res := r.opts.Resolver

	_ = obj.Set("get", func(call goja.FunctionCall) goja.Value {
		if res == nil {
			return goja.Undefined()
		}
		k := call.Argument(0).String()
		if val, ok := res.GetScope(scope, k); ok {
			return vm.ToValue(val)
		}
		return goja.Undefined()
	})
	_ = obj.Set("set", func(call goja.FunctionCall) goja.Value {
		if res == nil {
			return goja.Undefined()
		}
		k := call.Argument(0).String()
		v := jsArgToString(call.Argument(1))
		res.SetScope(scope, k, v)
		return goja.Undefined()
	})
	_ = obj.Set("unset", func(call goja.FunctionCall) goja.Value {
		if res == nil {
			return goja.Undefined()
		}
		res.UnsetScope(scope, call.Argument(0).String())
		return goja.Undefined()
	})
	_ = obj.Set("has", func(call goja.FunctionCall) goja.Value {
		if res == nil {
			return vm.ToValue(false)
		}
		_, ok := res.GetScope(scope, call.Argument(0).String())
		return vm.ToValue(ok)
	})
	_ = obj.Set("clear", func(call goja.FunctionCall) goja.Value {
		if res == nil {
			return goja.Undefined()
		}
		res.ClearScope(scope)
		return goja.Undefined()
	})
	_ = obj.Set("toObject", func(call goja.FunctionCall) goja.Value {
		if res == nil {
			return vm.NewObject()
		}
		return mapToJSObject(vm, res.ToMap(scope), r)
	})
	return obj
}

func (r *Runner) buildVariablesStore(vm *goja.Runtime) *goja.Object {
	obj := vm.NewObject()
	res := r.opts.Resolver

	_ = obj.Set("get", func(call goja.FunctionCall) goja.Value {
		if res == nil {
			return goja.Undefined()
		}
		if val, ok := res.Get(call.Argument(0).String()); ok {
			return vm.ToValue(val)
		}
		return goja.Undefined()
	})
	_ = obj.Set("set", func(call goja.FunctionCall) goja.Value {
		if res == nil {
			return goja.Undefined()
		}
		k := call.Argument(0).String()
		v := jsArgToString(call.Argument(1))
		res.SetScope("local", k, v)
		return goja.Undefined()
	})
	_ = obj.Set("unset", func(call goja.FunctionCall) goja.Value {
		if res == nil {
			return goja.Undefined()
		}
		res.UnsetScope("local", call.Argument(0).String())
		return goja.Undefined()
	})
	_ = obj.Set("has", func(call goja.FunctionCall) goja.Value {
		if res == nil {
			return vm.ToValue(false)
		}
		return vm.ToValue(res.Has(call.Argument(0).String()))
	})
	_ = obj.Set("replaceIn", func(call goja.FunctionCall) goja.Value {
		if res == nil {
			return call.Argument(0)
		}
		expanded, _ := res.Expand(call.Argument(0).String())
		return vm.ToValue(expanded)
	})
	_ = obj.Set("toObject", func(call goja.FunctionCall) goja.Value {
		if res == nil {
			return vm.NewObject()
		}
		return mapToJSObject(vm, res.ToMap("all"), r)
	})
	return obj
}

func (r *Runner) buildRequestObject(vm *goja.Runtime, req *RequestState) *goja.Object {
	obj := vm.NewObject()

	_ = obj.DefineAccessorProperty("url",
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			return vm.ToValue(req.URL)
		}),
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			req.URL = call.Argument(0).String()
			return goja.Undefined()
		}),
		goja.FLAG_FALSE, goja.FLAG_TRUE,
	)

	_ = obj.DefineAccessorProperty("method",
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			return vm.ToValue(req.Method)
		}),
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			req.Method = strings.ToUpper(strings.TrimSpace(call.Argument(0).String()))
			return goja.Undefined()
		}),
		goja.FLAG_FALSE, goja.FLAG_TRUE,
	)

	headersObj := vm.NewObject()
	_ = headersObj.Set("get", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		for _, h := range req.Headers {
			if strings.EqualFold(h.Key, name) {
				return vm.ToValue(h.Value)
			}
		}
		return goja.Undefined()
	})
	_ = headersObj.Set("has", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		for _, h := range req.Headers {
			if strings.EqualFold(h.Key, name) {
				return vm.ToValue(true)
			}
		}
		return vm.ToValue(false)
	})
	_ = headersObj.Set("add", func(call goja.FunctionCall) goja.Value {
		k, v, ok := parseHeaderArgs(vm, call)
		if ok {
			req.Headers = append(req.Headers, Header{Key: k, Value: v})
		}
		return goja.Undefined()
	})
	_ = headersObj.Set("upsert", func(call goja.FunctionCall) goja.Value {
		k, v, ok := parseHeaderArgs(vm, call)
		if !ok {
			return goja.Undefined()
		}
		for i := range req.Headers {
			if strings.EqualFold(req.Headers[i].Key, k) {
				req.Headers[i].Key = k
				req.Headers[i].Value = v
				return goja.Undefined()
			}
		}
		req.Headers = append(req.Headers, Header{Key: k, Value: v})
		return goja.Undefined()
	})
	_ = headersObj.Set("remove", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		filtered := req.Headers[:0]
		for _, h := range req.Headers {
			if !strings.EqualFold(h.Key, name) {
				filtered = append(filtered, h)
			}
		}
		req.Headers = filtered
		return goja.Undefined()
	})
	_ = headersObj.Set("all", func(call goja.FunctionCall) goja.Value {
		return headersToJSArray(vm, req.Headers, r)
	})
	_ = headersObj.Set("each", func(call goja.FunctionCall) goja.Value {
		fn, ok := goja.AssertFunction(call.Argument(0))
		if !ok {
			return goja.Undefined()
		}
		snapshot := append([]Header(nil), req.Headers...)
		for _, h := range snapshot {
			r.checkBudget(vm)
			item := vm.NewObject()
			_ = item.Set("key", h.Key)
			_ = item.Set("value", h.Value)
			if _, err := fn(goja.Undefined(), item); err != nil {
				panic(err)
			}
		}
		return goja.Undefined()
	})
	_ = obj.Set("headers", headersObj)

	bodyObj := vm.NewObject()
	_ = bodyObj.DefineAccessorProperty("mode",
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			return vm.ToValue(req.BodyMode)
		}),
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			req.BodyMode = call.Argument(0).String()
			return goja.Undefined()
		}),
		goja.FLAG_FALSE, goja.FLAG_TRUE,
	)
	_ = bodyObj.DefineAccessorProperty("raw",
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			return vm.ToValue(req.BodyRaw)
		}),
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			req.BodyRaw = call.Argument(0).String()
			if req.BodyMode == "" {
				req.BodyMode = "raw"
			}
			return goja.Undefined()
		}),
		goja.FLAG_FALSE, goja.FLAG_TRUE,
	)
	_ = bodyObj.Set("toString", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(req.BodyRaw)
	})
	_ = obj.Set("body", bodyObj)

	return obj
}

func (r *Runner) buildResponseObject(vm *goja.Runtime, resp *ResponseInfo) *goja.Object {
	obj := vm.NewObject()
	_ = obj.Set("code", resp.Code)
	_ = obj.Set("status", resp.Status)
	_ = obj.Set("responseTime", resp.ResponseTime)
	_ = obj.Set("responseSize", resp.ResponseSize)

	_ = obj.Set("text", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(string(resp.Body))
	})
	_ = obj.Set("json", func(call goja.FunctionCall) goja.Value {
		var parsed any
		if err := json.Unmarshal(resp.Body, &parsed); err != nil {
			panic(vm.NewTypeError("response body is not valid JSON: %v", err))
		}
		return vm.ToValue(parsed)
	})

	headersObj := vm.NewObject()
	_ = headersObj.Set("get", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		for _, h := range resp.Headers {
			if strings.EqualFold(h.Key, name) {
				return vm.ToValue(h.Value)
			}
		}
		return goja.Undefined()
	})
	_ = headersObj.Set("has", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		for _, h := range resp.Headers {
			if strings.EqualFold(h.Key, name) {
				return vm.ToValue(true)
			}
		}
		return vm.ToValue(false)
	})
	_ = headersObj.Set("all", func(call goja.FunctionCall) goja.Value {
		return headersToJSArray(vm, resp.Headers, r)
	})
	_ = headersObj.Set("each", func(call goja.FunctionCall) goja.Value {
		fn, ok := goja.AssertFunction(call.Argument(0))
		if !ok {
			return goja.Undefined()
		}
		for _, h := range resp.Headers {
			r.checkBudget(vm)
			item := vm.NewObject()
			_ = item.Set("key", h.Key)
			_ = item.Set("value", h.Value)
			if _, err := fn(goja.Undefined(), item); err != nil {
				panic(err)
			}
		}
		return goja.Undefined()
	})
	_ = obj.Set("headers", headersObj)

	_ = obj.Set("to", buildResponseToObject(vm, resp, false, r))
	return obj
}

func buildResponseToObject(vm *goja.Runtime, resp *ResponseInfo, negate bool, r *Runner) *goja.Object {
	toObj := vm.NewObject()

	assertResp := func(cond bool, posMsgFn, negMsgFn func() string) {
		if negate {
			if cond {
				throwAssertionError(vm, negMsgFn())
			}
			return
		}
		if !cond {
			throwAssertionError(vm, posMsgFn())
		}
	}

	_ = toObj.DefineAccessorProperty("not",
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			return buildResponseToObject(vm, resp, !negate, r)
		}),
		nil, goja.FLAG_FALSE, goja.FLAG_TRUE,
	)

	beObj := vm.NewObject()
	_ = beObj.DefineAccessorProperty("ok",
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			ok := resp.Code >= 200 && resp.Code < 300
			assertResp(ok,
				func() string { return fmt.Sprintf("expected response status %d to be ok (2xx)", resp.Code) },
				func() string { return fmt.Sprintf("expected response status %d not to be ok (2xx)", resp.Code) },
			)
			return goja.Undefined()
		}),
		nil, goja.FLAG_FALSE, goja.FLAG_TRUE,
	)
	_ = toObj.Set("be", beObj)

	haveObj := vm.NewObject()
	_ = haveObj.Set("status", func(call goja.FunctionCall) goja.Value {
		arg := call.Argument(0)
		if codeFloat, isNum := toFiniteFloat(arg); isNum {
			want := int(codeFloat)
			assertResp(resp.Code == want,
				func() string { return fmt.Sprintf("expected response status to be %d, got %d", want, resp.Code) },
				func() string { return fmt.Sprintf("expected response status not to be %d", want) },
			)
			return goja.Undefined()
		}
		wantStr := arg.String()
		assertResp(strings.EqualFold(resp.Status, wantStr),
			func() string { return fmt.Sprintf("expected response status to be %q, got %q", wantStr, resp.Status) },
			func() string { return fmt.Sprintf("expected response status not to be %q", wantStr) },
		)
		return goja.Undefined()
	})
	_ = haveObj.Set("header", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		found := false
		var vals []string
		for _, h := range resp.Headers {
			if strings.EqualFold(h.Key, name) {
				found = true
				vals = append(vals, h.Value)
			}
		}
		if len(call.Arguments) >= 2 {
			wantVal := call.Argument(1).String()
			matched := false
			for _, v := range vals {
				if v == wantVal {
					matched = true
					break
				}
			}
			assertResp(found && matched,
				func() string {
					return fmt.Sprintf("expected response header %q to equal %q (got %v)", name, wantVal, vals)
				},
				func() string { return fmt.Sprintf("expected response header %q not to equal %q", name, wantVal) },
			)
			return goja.Undefined()
		}
		assertResp(found,
			func() string { return fmt.Sprintf("expected response to have header %q", name) },
			func() string { return fmt.Sprintf("expected response not to have header %q", name) },
		)
		return goja.Undefined()
	})
	_ = haveObj.Set("jsonBody", func(call goja.FunctionCall) goja.Value {
		var parsed any
		err := json.Unmarshal(resp.Body, &parsed)
		if err != nil {
			assertResp(false,
				func() string { return fmt.Sprintf("expected response to have valid JSON body: %v", err) },
				func() string { return "expected response not to have valid JSON body" },
			)
			return goja.Undefined()
		}
		if len(call.Arguments) == 0 {
			assertResp(true,
				func() string { return "" },
				func() string { return "expected response not to have JSON body" },
			)
			return goja.Undefined()
		}
		arg0 := call.Argument(0)
		if len(call.Arguments) >= 2 {
			path := arg0.String()
			got, exists := lookupJSONPath(parsed, path)
			want := call.Argument(1)
			ok := exists && deepEqual(vm, vm.ToValue(got), want, 0, r)
			assertResp(ok,
				func() string {
					return fmt.Sprintf("expected JSON body path %q to equal %s (got %s)", path, safeFormatValueWithRunner(vm, want, r), safeFormatValueWithRunner(vm, vm.ToValue(got), r))
				},
				func() string {
					return fmt.Sprintf("expected JSON body path %q not to equal %s", path, safeFormatValueWithRunner(vm, want, r))
				},
			)
			return goja.Undefined()
		}
		if path, isStr := arg0.Export().(string); isStr {
			_, exists := lookupJSONPath(parsed, path)
			assertResp(exists,
				func() string { return fmt.Sprintf("expected JSON body to have path %q", path) },
				func() string { return fmt.Sprintf("expected JSON body not to have path %q", path) },
			)
			return goja.Undefined()
		}
		ok := deepEqual(vm, vm.ToValue(parsed), arg0, 0, r)
		assertResp(ok,
			func() string {
				return fmt.Sprintf("expected JSON body to equal %s", safeFormatValueWithRunner(vm, arg0, r))
			},
			func() string {
				return fmt.Sprintf("expected JSON body not to equal %s", safeFormatValueWithRunner(vm, arg0, r))
			},
		)
		return goja.Undefined()
	})
	_ = toObj.Set("have", haveObj)

	return toObj
}

func lookupJSONPath(root any, path string) (any, bool) {
	if path == "" {
		return root, true
	}
	cur := root
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		val, exists := m[seg]
		if !exists {
			return nil, false
		}
		cur = val
	}
	return cur, true
}

func parseHeaderArgs(vm *goja.Runtime, call goja.FunctionCall) (string, string, bool) {
	if len(call.Arguments) >= 2 {
		k := strings.TrimSpace(call.Argument(0).String())
		if k == "" {
			return "", "", false
		}
		return k, jsArgToString(call.Argument(1)), true
	}
	arg0 := call.Argument(0)
	if arg0 == nil || goja.IsNull(arg0) || goja.IsUndefined(arg0) {
		return "", "", false
	}
	if obj, ok := arg0.(*goja.Object); ok {
		k := strings.TrimSpace(jsArgToString(obj.Get("key")))
		if k == "" {
			return "", "", false
		}
		return k, jsArgToString(obj.Get("value")), true
	}
	return "", "", false
}

func headersToJSArray(vm *goja.Runtime, headers []Header, r *Runner) goja.Value {
	arr := make([]any, 0, len(headers))
	for _, h := range headers {
		r.checkBudget(vm)
		arr = append(arr, map[string]any{
			"key":   h.Key,
			"value": h.Value,
		})
	}
	return vm.ToValue(arr)
}

func mapToJSObject(vm *goja.Runtime, m map[string]string, r *Runner) *goja.Object {
	obj := vm.NewObject()
	for k, v := range m {
		r.checkBudget(vm)
		_ = obj.Set(k, v)
	}
	return obj
}

func jsArgToString(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return ""
	}
	return v.String()
}

func formatScriptError(vm *goja.Runtime, err error) (msg string) {
	if err == nil {
		return ""
	}
	defer func() {
		if rec := recover(); rec != nil {
			if msg == "" {
				msg = fmt.Sprintf("script error: %v", rec)
			}
		}
	}()

	var intr *goja.InterruptedError
	if errors.As(err, &intr) {
		return fmt.Sprint(intr.Value())
	}
	var ex *goja.Exception
	if errors.As(err, &ex) {
		val := ex.Value()
		if val != nil && !goja.IsUndefined(val) && !goja.IsNull(val) {
			if obj, ok := val.(*goja.Object); ok {
				var nameStr, msgStr string
				if vm != nil {
					if tryErr := vm.Try(func() {
						nameStr = jsArgToString(obj.Get("name"))
					}); tryErr != nil {
						nameStr = ""
					}
					if tryErr := vm.Try(func() {
						msgStr = jsArgToString(obj.Get("message"))
					}); tryErr != nil {
						msgStr = ""
					}
				} else {
					nameStr = jsArgToString(obj.Get("name"))
					msgStr = jsArgToString(obj.Get("message"))
				}
				if nameStr != "" && msgStr != "" {
					return nameStr + ": " + msgStr
				}
				if msgStr != "" {
					return msgStr
				}
				if nameStr != "" {
					return nameStr
				}
			}
		}
		if vm != nil {
			var exStr string
			if tryErr := vm.Try(func() {
				exStr = ex.String()
			}); tryErr == nil && exStr != "" {
				return exStr
			}
			return "script error (unprintable thrown object)"
		}
		return ex.String()
	}
	return err.Error()
}
