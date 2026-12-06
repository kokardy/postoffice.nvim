package script

import (
	"strings"
	"testing"
	"time"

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
