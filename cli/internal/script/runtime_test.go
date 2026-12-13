package script

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

func TestVariableScopesAndInfoAndHelpers(t *testing.T) {
	globals := &postman.Environment{
		Values: []postman.EnvVar{
			{Key: "g_key", Value: "g_val", Type: "default", Enabled: true},
		},
	}
	env := &postman.Environment{
		Values: []postman.EnvVar{
			{Key: "e_key", Value: "e_val", Type: "default", Enabled: true},
			{Key: "sec_key", Value: "super-secret-xyz", Type: "secret", Enabled: true},
		},
	}
	r := vars.NewResolver(globals, map[string]string{"c_key": "c_val"}, nil, env)

	runner := NewRunner(RunOptions{
		EventName:   "prerequest",
		RequestName: "Get User",
		RequestID:   "req-123",
		Resolver:    r,
	})

	runner.Run(`
		pm.test("info", function() {
			pm.expect(pm.info.eventName).to.equal("prerequest");
			pm.expect(pm.info.requestName).to.equal("Get User");
			pm.expect(pm.info.requestId).to.equal("req-123");
		});

		pm.test("scopes", function() {
			pm.expect(pm.globals.get("g_key")).to.equal("g_val");
			pm.globals.set("g_new", "123");
			pm.expect(pm.globals.has("g_new")).to.be.true;
			pm.globals.unset("g_key");
			pm.expect(pm.globals.get("g_key")).to.be.undefined;

			pm.expect(pm.collectionVariables.get("c_key")).to.equal("c_val");
			pm.collectionVariables.set("c_new", 42);
			pm.expect(pm.collectionVariables.toObject()).to.eql({ c_key: "c_val", c_new: "42" });

			pm.expect(pm.environment.get("e_key")).to.equal("e_val");
			pm.environment.set("e_new", "ev");
			pm.expect(pm.environment.has("e_new")).to.be.true;

			pm.variables.set("local_only", "lval");
			pm.expect(pm.variables.get("local_only")).to.equal("lval");
			pm.expect(pm.variables.replaceIn("{{e_new}}-{{local_only}}")).to.equal("ev-lval");
			pm.variables.unset("local_only");
			pm.expect(pm.variables.has("local_only")).to.be.false;
		});

		pm.test("atob/btoa", function() {
			var enc = btoa("hello:world");
			pm.expect(enc).to.equal("aGVsbG86d29ybGQ=");
			pm.expect(atob(enc)).to.equal("hello:world");
		});

		console.log("secret is", pm.environment.get("sec_key"));
		console.warn("warn", { ok: true });
		console.info("info msg");
		console.error("err msg");
	`)

	if len(runner.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", runner.ScriptErrors)
	}
	if len(runner.Tests) != 3 {
		t.Fatalf("expected 3 tests, got %d", len(runner.Tests))
	}
	for _, tr := range runner.Tests {
		if !tr.Passed {
			t.Fatalf("test %q failed: %s", tr.Name, tr.Error)
		}
	}

	logs := runner.MaskedConsoleLogs()
	if len(logs) != 4 {
		t.Fatalf("expected 4 logs, got %d", len(logs))
	}
	if strings.Contains(logs[0].Message, "super-secret-xyz") {
		t.Fatalf("secret leaked in console log: %q", logs[0].Message)
	}
	if !strings.Contains(logs[0].Message, "********") {
		t.Fatalf("expected masked secret in console log: %q", logs[0].Message)
	}
}

func TestRequestMutationsInPreRequest(t *testing.T) {
	reqState := &RequestState{
		Method: "GET",
		URL:    "https://example.com/old",
		Headers: []Header{
			{Key: "Accept", Value: "text/plain"},
			{Key: "X-Remove", Value: "bye"},
		},
	}

	runner := NewRunner(RunOptions{
		EventName: "prerequest",
		Request:   reqState,
	})

	runner.Run(`
		pm.request.method = "post";
		pm.request.url = "https://example.com/new";
		pm.request.headers.upsert({ key: "Accept", value: "application/json" });
		pm.request.headers.add({ key: "X-Added", value: "val" });
		pm.request.headers.remove("x-remove");
		pm.request.body.raw = '{"hello":"world"}';

		pm.test("headers api", function() {
			pm.expect(pm.request.headers.has("accept")).to.be.true;
			pm.expect(pm.request.headers.get("X-Added")).to.equal("val");
			pm.expect(pm.request.headers.has("X-Remove")).to.be.false;
			var keys = [];
			pm.request.headers.each(function(h) { keys.push(h.key); });
			pm.expect(keys).to.eql(["Accept", "X-Added"]);
			pm.expect(pm.request.headers.all()).to.have.lengthOf(2);
		});
	`)

	if len(runner.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", runner.ScriptErrors)
	}
	if reqState.Method != "POST" {
		t.Fatalf("method = %q, want POST", reqState.Method)
	}
	if reqState.URL != "https://example.com/new" {
		t.Fatalf("url = %q", reqState.URL)
	}
	if reqState.BodyMode != "raw" || reqState.BodyRaw != `{"hello":"world"}` {
		t.Fatalf("unexpected body mutation: mode=%q raw=%q", reqState.BodyMode, reqState.BodyRaw)
	}
	if len(reqState.Headers) != 2 {
		t.Fatalf("expected 2 headers, got %+v", reqState.Headers)
	}
}

func TestResponseAndChaiExpectAssertions(t *testing.T) {
	resp := &ResponseInfo{
		Code:         201,
		Status:       "Created",
		ResponseTime: 45,
		ResponseSize: 38,
		Headers: []Header{
			{Key: "Content-Type", Value: "application/json"},
			{Key: "X-Req-Id", Value: "abc-999"},
		},
		Body: []byte(`{"id":10,"tags":["a","b"],"ok":true}`),
	}

	runner := NewRunner(RunOptions{
		EventName: "test",
		Response:  resp,
	})

	runner.Run(`
		pm.test("response helpers", function() {
			pm.response.to.be.ok;
			pm.response.to.have.status(201);
			pm.response.to.have.status("created");
			pm.response.to.have.header("content-type", "application/json");
			pm.response.to.not.have.header("X-Missing");
			pm.response.to.have.jsonBody();
			pm.response.to.have.jsonBody("id", 10);
			pm.response.to.have.jsonBody("tags");
			pm.expect(pm.response.responseTime).to.be.below(100);
			pm.expect(pm.response.responseSize).to.equal(38);
			pm.expect(pm.response.headers.get("x-req-id")).to.equal("abc-999");
			pm.expect(pm.response.text()).to.include("tags");
			var body = pm.response.json();
			pm.expect(body).to.deep.equal({ id: 10, tags: ["a", "b"], ok: true });
		});

		pm.test("chai bdd full chain", function() {
			pm.expect(5).to.be.above(3).and.gt(4).and.below(10).and.lt(6).and.least(5).and.gte(5).and.most(5).and.lte(5);
			pm.expect(true).to.be.true;
			pm.expect(false).to.be.false;
			pm.expect(null).to.be.null;
			pm.expect(undefined).to.be.undefined;
			pm.expect(1).to.be.ok.and.to.exist;
			pm.expect("").to.be.empty;
			pm.expect([]).to.be.empty;
			pm.expect({}).to.be.empty;
			pm.expect("hello").to.be.a("string").and.include("ell").and.match(/^he/).and.have.lengthOf(5);
			pm.expect([1, 2, 3]).to.be.an("array").and.contain(2).and.have.length(3);
			pm.expect({ a: 1, b: { c: 2 } }).to.have.property("b").that.eql({ c: 2 });
			pm.expect({ a: 1, b: 2 }).to.have.keys("a", "b");
			pm.expect({ a: 1, b: 2, c: 3 }).to.include.keys(["a", "c"]);
			pm.expect({ a: 1, b: 2 }).to.include({ a: 1 });
			pm.expect("red").to.be.oneOf(["red", "blue"]);
		});

		pm.test("failing test does not stop next test", function() {
			pm.expect(1).to.equal(2);
		});

		pm.test("runs after failure", function() {
			pm.expect(2).to.equal(2);
		});
	`)

	if len(runner.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", runner.ScriptErrors)
	}
	if len(runner.Tests) != 4 {
		t.Fatalf("expected 4 tests, got %d", len(runner.Tests))
	}
	if !runner.Tests[0].Passed || !runner.Tests[1].Passed || !runner.Tests[3].Passed {
		t.Fatalf("expected tests 0, 1, 3 to pass: %+v", runner.Tests)
	}
	if runner.Tests[2].Passed || !strings.Contains(runner.Tests[2].Error, "expected 1 to equal 2") {
		t.Fatalf("expected test 2 to fail with assertion message, got %+v", runner.Tests[2])
	}
}

func TestScriptTimeout(t *testing.T) {
	runner := NewRunner(RunOptions{
		EventName: "prerequest",
		Timeout:   60 * time.Millisecond,
	})
	runner.Run(`while (true) {}`)
	if len(runner.ScriptErrors) != 1 {
		t.Fatalf("expected 1 timeout error, got %v", runner.ScriptErrors)
	}
	if !strings.Contains(runner.ScriptErrors[0], "timed out") {
		t.Fatalf("expected timeout error message, got %q", runner.ScriptErrors[0])
	}
}

func TestCyclicExpectLazyAndSafeFormatting(t *testing.T) {
	runner := NewRunner(RunOptions{
		EventName: "test",
	})
	runner.Run(`
		pm.test("passing cyclic equal/eql does not format or crash", function() {
			var x = { a: 1 };
			x.self = x;
			pm.expect(x).to.equal(x);
			pm.expect(x).to.eql(x);
		});

		pm.test("failing cyclic equal formats safely with [Circular]", function() {
			var x = { a: 1 };
			x.self = x;
			pm.expect(x).to.equal({});
		});

		pm.test("failing deep and wide values are bounded", function() {
			var deep = { n: 1 };
			var cur = deep;
			for (var i = 0; i < 12; i++) {
				cur.next = { n: i };
				cur = cur.next;
			}
			pm.expect(deep).to.equal({});
		});

		pm.test("failing long array is item-bounded", function() {
			var arr = [];
			for (var i = 0; i < 100; i++) {
				arr.push(i);
			}
			pm.expect(arr).to.equal([]);
		});
	`)

	if len(runner.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", runner.ScriptErrors)
	}
	if len(runner.Tests) != 4 {
		t.Fatalf("expected 4 tests, got %d", len(runner.Tests))
	}
	if !runner.Tests[0].Passed {
		t.Fatalf("cyclic passing test failed: %+v", runner.Tests[0])
	}
	if runner.Tests[1].Passed || !strings.Contains(runner.Tests[1].Error, "[Circular]") {
		t.Fatalf("expected [Circular] in failure error, got %+v", runner.Tests[1])
	}
	if runner.Tests[2].Passed || !strings.Contains(runner.Tests[2].Error, "[MaxDepth]") {
		t.Fatalf("expected [MaxDepth] in failure error, got %+v", runner.Tests[2])
	}
	if runner.Tests[3].Passed || !strings.Contains(runner.Tests[3].Error, "... (50 more)") {
		t.Fatalf("expected bounded array message in failure error, got %+v", runner.Tests[3])
	}
}

func TestHostBudgetAndGiantSparseArray(t *testing.T) {
	start := time.Now()
	runner := NewRunner(RunOptions{
		EventName: "test",
		Timeout:   150 * time.Millisecond,
	})
	runner.Run(`
		pm.test("giant sparse array oneOf miss finishes fast", function() {
			pm.expect(1).to.be.oneOf(new Array(4294967295));
		});
		pm.test("giant sparse array oneOf undefined hit finishes fast", function() {
			pm.expect(undefined).to.be.oneOf(new Array(4294967295));
		});
		console.log("sparse", new Array(4294967295));
	`)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("sparse array operations took too long: %v", elapsed)
	}
	if len(runner.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", runner.ScriptErrors)
	}
	if len(runner.Tests) != 2 || runner.Tests[0].Passed || !runner.Tests[1].Passed {
		t.Fatalf("unexpected test results: %+v", runner.Tests)
	}
	if len(runner.ConsoleLogs) != 1 || !strings.Contains(runner.ConsoleLogs[0].Message, "... (4294967245 more)") {
		t.Fatalf("expected bounded console output, got %+v", runner.ConsoleLogs)
	}

	// Host callback loop (headers.each) respects deadline timeout
	headers := make([]Header, 50)
	for i := range headers {
		headers[i] = Header{Key: "X-H", Value: "v"}
	}
	timeoutRunner := NewRunner(RunOptions{
		EventName: "prerequest",
		Timeout:   40 * time.Millisecond,
		Request: &RequestState{
			Method:  "GET",
			URL:     "https://example.com",
			Headers: headers,
		},
	})
	timeoutRunner.Run(`
		pm.request.headers.each(function() {
			var until = Date.now() + 15;
			while (Date.now() < until) {}
		});
	`)
	if len(timeoutRunner.ScriptErrors) != 1 || !strings.Contains(timeoutRunner.ScriptErrors[0], "timed out") {
		t.Fatalf("expected host callback timeout error, got %+v", timeoutRunner.ScriptErrors)
	}
}

func TestThrowingErrorGettersDoNotPanic(t *testing.T) {
	runner := NewRunner(RunOptions{
		EventName: "test",
	})
	runner.Run(`
		pm.test("throwing getter in pm.test", function() {
			throw {
				get name() { throw new Error("inner name error"); },
				get message() { throw new Error("inner message error"); },
				toString: function() { throw new Error("inner toString error"); }
			};
		});

		throw {
			get name() { throw new Error("top-level inner"); },
			message: "outer-msg"
		};
	`)

	if len(runner.Tests) != 1 || runner.Tests[0].Passed || runner.Tests[0].Error == "" {
		t.Fatalf("expected safe failed test for throwing getter, got %+v", runner.Tests)
	}
	if len(runner.ScriptErrors) != 1 || !strings.Contains(runner.ScriptErrors[0], "outer-msg") {
		t.Fatalf("expected safe script error containing outer-msg, got %+v", runner.ScriptErrors)
	}
}

func TestDeepEqualDatesRegExpsAndCyclicObjects(t *testing.T) {
	runner := NewRunner(RunOptions{
		EventName: "test",
	})
	runner.Run(`
		pm.test("Date deep equality", function() {
			pm.expect(new Date(1700000000000)).to.eql(new Date(1700000000000));
			pm.expect(new Date(1700000000000)).to.deep.equal(new Date(1700000000000));
			pm.expect(new Date(1000)).to.not.eql(new Date(2000));
			pm.expect(new Date(NaN)).to.eql(new Date(NaN));
			pm.expect(new Date(1000)).to.not.eql({});
		});

		pm.test("RegExp deep equality", function() {
			pm.expect(/abc/gi).to.eql(/abc/ig);
			pm.expect(/abc/g).to.not.eql(/abc/i);
			pm.expect(/abc/).to.not.eql(/def/);
			pm.expect(/abc/).to.not.eql({});
		});

		pm.test("Cyclic object deep equality", function() {
			var a = { v: 1 };
			a.self = a;
			var b = { v: 1 };
			b.self = b;
			var c = { v: 2 };
			c.self = c;
			pm.expect(a).to.eql(b);
			pm.expect(a).to.not.eql(c);
		});
	`)

	if len(runner.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", runner.ScriptErrors)
	}
	if len(runner.Tests) != 3 {
		t.Fatalf("expected 3 tests, got %d", len(runner.Tests))
	}
	for _, tr := range runner.Tests {
		if !tr.Passed {
			t.Fatalf("test %q failed: %s", tr.Name, tr.Error)
		}
	}
}

func TestFormatDAGExplosionAndGiantStringBounded(t *testing.T) {
	start := time.Now()
	runner := NewRunner(RunOptions{
		EventName: "test",
		Timeout:   2 * time.Second,
	})
	runner.Run(`
		var prev = { x: 1 };
		for (var d = 0; d < 6; d++) {
			var next = {};
			for (var w = 0; w < 25; w++) {
				next["k" + w] = prev;
			}
			prev = next;
		}
		pm.test("DAG formatting in expect finishes fast and is truncated", function() {
			pm.expect(prev).to.equal({});
		});
		console.log("dag:", prev);

		var hugeJP = "あ".repeat(10000);
		pm.test("huge multibyte string in expect stays valid UTF-8 and bounded", function() {
			pm.expect(hugeJP).to.equal("x");
		});
		console.log(hugeJP);

		var manyArgs = [];
		for (var i = 0; i < 300; i++) {
			manyArgs.push("arg" + i + "_" + "z".repeat(40));
		}
		console.log.apply(console, manyArgs);
	`)
	if elapsed := time.Since(start); elapsed > 1*time.Second {
		t.Fatalf("DAG/giant formatting took too long: %v", elapsed)
	}
	if len(runner.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", runner.ScriptErrors)
	}
	if len(runner.Tests) != 2 {
		t.Fatalf("expected 2 tests, got %d", len(runner.Tests))
	}
	if runner.Tests[0].Passed || (!strings.Contains(runner.Tests[0].Error, "[Truncated]") && !strings.Contains(runner.Tests[0].Error, "... (truncated)")) || len(runner.Tests[0].Error) > maxTestErrorBytes {
		t.Fatalf("expected bounded truncated DAG test error, got %+v", runner.Tests[0])
	}
	if runner.Tests[1].Passed || !utf8.ValidString(runner.Tests[1].Error) || len(runner.Tests[1].Error) > maxTestErrorBytes || !strings.Contains(runner.Tests[1].Error, "truncated") {
		t.Fatalf("expected valid UTF-8 bounded huge string error, got len=%d valid=%v msg=%q", len(runner.Tests[1].Error), utf8.ValidString(runner.Tests[1].Error), runner.Tests[1].Error)
	}
	if len(runner.ConsoleLogs) != 3 {
		t.Fatalf("expected 3 console logs, got %d", len(runner.ConsoleLogs))
	}
	if (!strings.Contains(runner.ConsoleLogs[0].Message, "[Truncated]") && !strings.Contains(runner.ConsoleLogs[0].Message, "... (truncated)")) || len(runner.ConsoleLogs[0].Message) > maxConsoleLogMessageBytes {
		t.Fatalf("expected bounded truncated DAG console log, got len=%d msg=%q", len(runner.ConsoleLogs[0].Message), runner.ConsoleLogs[0].Message)
	}
	for i, l := range runner.ConsoleLogs {
		if !utf8.ValidString(l.Message) || len(l.Message) > maxConsoleLogMessageBytes {
			t.Fatalf("log %d invalid UTF-8 or exceeds max length: len=%d valid=%v", i, len(l.Message), utf8.ValidString(l.Message))
		}
	}
}

func TestConsoleLogsTestsAndScriptErrorsLimits(t *testing.T) {
	t.Run("ConsoleLogs count limit and warning", func(t *testing.T) {
		runner := NewRunner(RunOptions{EventName: "test"})
		runner.Run(`
			for (var i = 0; i < 300; i++) {
				console.log("msg", i);
			}
		`)
		if len(runner.ConsoleLogs) != maxConsoleLogs {
			t.Fatalf("expected %d console logs, got %d", maxConsoleLogs, len(runner.ConsoleLogs))
		}
		if len(runner.Warnings) != 1 {
			t.Fatalf("expected 1 truncation warning, got %v", runner.Warnings)
		}
	})

	t.Run("ConsoleLogs total bytes limit and warning", func(t *testing.T) {
		runner := NewRunner(RunOptions{EventName: "test"})
		runner.Run(`
			var chunk = "a".repeat(3800);
			for (var i = 0; i < 80; i++) {
				console.log(chunk);
			}
		`)
		total := 0
		for _, l := range runner.ConsoleLogs {
			total += len(l.Message)
		}
		if total > maxConsoleTotalBytes {
			t.Fatalf("total console bytes %d exceeded limit %d", total, maxConsoleTotalBytes)
		}
		if len(runner.ConsoleLogs) >= maxConsoleLogs {
			t.Fatalf("expected total bytes cap hit before %d count cap, got %d logs", maxConsoleLogs, len(runner.ConsoleLogs))
		}
		if len(runner.Warnings) != 1 {
			t.Fatalf("expected 1 truncation warning for bytes cap, got %v", runner.Warnings)
		}
	})

	t.Run("Tests count, name, and error limits", func(t *testing.T) {
		runner := NewRunner(RunOptions{EventName: "test"})
		runner.Run(`
			var longName = "名".repeat(600);
			var longErr = "誤".repeat(2000);
			pm.test(longName, function() {
				throw new Error(longErr);
			});
			for (var i = 0; i < 600; i++) {
				pm.test("t" + i, function() {});
			}
		`)
		if len(runner.Tests) != maxTests {
			t.Fatalf("expected %d tests, got %d", maxTests, len(runner.Tests))
		}
		if len(runner.Tests[0].Name) > maxTestNameBytes || !utf8.ValidString(runner.Tests[0].Name) {
			t.Fatalf("test name exceeds limit or invalid UTF-8: len=%d", len(runner.Tests[0].Name))
		}
		if len(runner.Tests[0].Error) > maxTestErrorBytes || !utf8.ValidString(runner.Tests[0].Error) {
			t.Fatalf("test error exceeds limit or invalid UTF-8: len=%d", len(runner.Tests[0].Error))
		}
		if len(runner.Warnings) != 1 {
			t.Fatalf("expected 1 tests truncation warning, got %v", runner.Warnings)
		}
	})

	t.Run("ScriptErrors count and message limits", func(t *testing.T) {
		runner := NewRunner(RunOptions{EventName: "test"})
		for i := 0; i < 60; i++ {
			runner.Run(`throw new Error("エ".repeat(3000));`)
		}
		if len(runner.ScriptErrors) != maxScriptErrors {
			t.Fatalf("expected %d script errors, got %d", maxScriptErrors, len(runner.ScriptErrors))
		}
		for i, se := range runner.ScriptErrors {
			if len(se) > maxScriptErrorBytes || !utf8.ValidString(se) {
				t.Fatalf("script error %d exceeds limit or invalid UTF-8: len=%d", i, len(se))
			}
		}
		if len(runner.Warnings) != 1 {
			t.Fatalf("expected 1 script errors truncation warning, got %v", runner.Warnings)
		}
	})

	t.Run("truncateUTF8Bytes boundary cases do not panic", func(t *testing.T) {
		suffix := "... (truncated)" // len == 15
		for _, tc := range []struct {
			input    string
			maxBytes int
			want     string
			wantTr   bool
		}{
			{"hello", 10, "hello", false},
			{"hello", 0, "", true},
			{"hello", -5, "", true},
			{"0123456789abcdefghij", len(suffix), suffix, true},
			{"0123456789abcdefghij", 5, "... (", true},
			{"あいうえおかきくけこ", len(suffix) + 1, "... (truncated)", true},
			{"あいうえおかきくけこ", len(suffix) + 3, "あ... (truncated)", true},
		} {
			got, gotTr := truncateUTF8Bytes(tc.input, tc.maxBytes, suffix)
			if got != tc.want || gotTr != tc.wantTr || !utf8.ValidString(got) || (tc.maxBytes >= 0 && len(got) > tc.maxBytes) {
				t.Fatalf("truncateUTF8Bytes(%q, %d) = (%q, %v), want (%q, %v)", tc.input, tc.maxBytes, got, gotTr, tc.want, tc.wantTr)
			}
		}
	})

	t.Run("console.log 4096 boundary and nested getter logging stay within limits", func(t *testing.T) {
		runner := NewRunner(RunOptions{EventName: "test"})
		runner.Run(`
			// First arg exactly 4096 bytes followed by second arg: must preserve exact 4096 bytes without trailing space truncation
			console.log("a".repeat(4096), "tail");
			// Remaining space equals len("... (truncated)") (15 bytes): must not panic
			console.log("b".repeat(4080), "c".repeat(20));

			// Nested console.log inside getter exceeding maxConsoleLogs
			var nested = {
				get x() {
					for (var i = 0; i < 250; i++) {
						console.log("inner", i);
					}
					return "ok";
				}
			};
			console.log(nested);
		`)
		if len(runner.ScriptErrors) != 0 {
			t.Fatalf("unexpected script errors: %v", runner.ScriptErrors)
		}
		if len(runner.ConsoleLogs) != maxConsoleLogs {
			t.Fatalf("expected %d console logs, got %d", maxConsoleLogs, len(runner.ConsoleLogs))
		}
		if runner.ConsoleLogs[0].Message != strings.Repeat("a", 4096) {
			t.Fatalf("expected exact 4096-byte first log preserved, got len=%d", len(runner.ConsoleLogs[0].Message))
		}
		if !strings.HasSuffix(runner.ConsoleLogs[1].Message, "... (truncated)") || len(runner.ConsoleLogs[1].Message) > maxConsoleLogMessageBytes {
			t.Fatalf("unexpected second boundary log: len=%d", len(runner.ConsoleLogs[1].Message))
		}
		if len(runner.Warnings) != 1 {
			t.Fatalf("expected 1 truncation warning across nested logging, got %v", runner.Warnings)
		}
	})
}
