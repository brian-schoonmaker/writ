package labapi

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"sigs.k8s.io/yaml"

	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/lab"
)

var spans = lab.NewSpanRecorder(200)

func TestMain(m *testing.M) {
	spans.Install()
	os.Exit(m.Run())
}

// newServer serves a copy of the repository's scenarios.
func newServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	return newServerWith(t, nil)
}

func newServerWith(t *testing.T, servers *lab.Servers) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../scenarios")); err != nil {
		t.Fatal(err)
	}
	s := &Server{WS: &lab.Workspace{Dir: dir}, Servers: servers, Spans: spans, Version: "test"}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts, dir
}

func do(t *testing.T, method, url, body string, hdr ...string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "Host" {
			req.Host = hdr[i+1]
			continue
		}
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func decode[T any](t *testing.T, s string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
	return v
}

// Every route is described in openapi.yaml, and vice versa.
func TestOpenAPIMatchesRoutes(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := yaml.Unmarshal(openAPI, &doc); err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	for path, ops := range doc.Paths {
		for method := range ops {
			if method != "parameters" {
				documented[strings.ToUpper(method)+" "+path] = true
			}
		}
	}
	served := map[string]bool{}
	for _, r := range (&Server{}).routes() {
		served[r.pattern] = true
		if !documented[r.pattern] {
			t.Errorf("%s is served but not in openapi.yaml", r.pattern)
		}
	}
	for d := range documented {
		if !served[d] {
			t.Errorf("%s is in openapi.yaml but not served", d)
		}
	}
}

func TestGuard(t *testing.T) {
	ts, _ := newServer(t)
	u := ts.URL + "/api/v1/setups/x"
	if code, _ := do(t, "GET", ts.URL+"/api/v1/health", "", "Host", "evil.example:8799"); code != http.StatusForbidden {
		t.Errorf("non-loopback Host (DNS rebinding): %d", code)
	}
	req, _ := http.NewRequest("PUT", u, strings.NewReader("apiVersion=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("form post: %d", resp.StatusCode)
	}
	if code, _ := do(t, "PUT", u, `{}`, "Origin", "https://evil.example"); code != http.StatusForbidden {
		t.Errorf("cross-origin JSON: %d", code)
	}
	if code, _ := do(t, "DELETE", u, "", "Origin", "https://evil.example"); code != http.StatusForbidden {
		t.Errorf("cross-origin delete: %d", code)
	}
	if code, _ := do(t, "GET", ts.URL+"/api/v1/health", ""); code != http.StatusOK {
		t.Errorf("health: %d", code)
	}
}

const newSetup = `{"apiVersion":"writ.dev/v1alpha1","kind":"Setup","name":"my-setup","upstream":{"kind":"render-sim"},
 "policy":{"data":{"upstreams":{"render":{"protected_environments":[]}}}},
 "agents":[{"name":"deploy-bot","onBehalfOf":"alice","scopes":["render:destructive"]}]}`

func TestSetupLifecycle(t *testing.T) {
	ts, dir := newServer(t)
	u := ts.URL + "/api/v1/setups/my-setup"
	count := func() int {
		_, b := do(t, "GET", ts.URL+"/api/v1/setups", "")
		return len(decode[struct{ Items []lab.SetupFile }](t, b).Items)
	}
	before := count()

	code, body := do(t, "PUT", u, newSetup)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	v := decode[struct{ File, YAML string }](t, body)
	b, err := os.ReadFile(filepath.Join(dir, "setups", "my-setup.yaml"))
	if v.File != "setups/my-setup.yaml" || err != nil || !strings.HasPrefix(string(b), "apiVersion: writ.dev/v1alpha1\nkind: Setup\nname: my-setup\n") || string(b) != v.YAML {
		t.Fatalf("file %s: %v\n%s", v.File, err, b)
	}
	if code, _ := do(t, "PUT", u, newSetup); code != http.StatusOK {
		t.Errorf("replace: %d", code)
	}
	if code, body := do(t, "GET", u, ""); code != http.StatusOK || !strings.Contains(body, `"protected_environments": []`) {
		t.Errorf("get: %d %s", code, body)
	}
	if n := count(); n != before+1 {
		t.Errorf("list: %d setups, want %d", n, before+1)
	}

	bad := strings.Replace(newSetup, `"render-sim"`, `"render-real"`, 1)
	bad = strings.Replace(bad, `"scopes":["render:destructive"]`, `"scopes":[]`, 1)
	code, body = do(t, "PUT", u, bad)
	inv := decode[apiError](t, body)
	if code != http.StatusUnprocessableEntity || len(inv.Problems) != 2 {
		t.Errorf("invalid setup: %d %+v", code, inv)
	}
	if code, _ := do(t, "PUT", ts.URL+"/api/v1/setups/other-name", newSetup); code != http.StatusBadRequest {
		t.Errorf("name mismatch: %d", code)
	}
	if code, _ := do(t, "PUT", u, `{"apiVersion":"writ.dev/v1alpha1","kind":"Setup","name":"my-setup","upstrem":{}}`); code != http.StatusBadRequest {
		t.Errorf("unknown field: %d", code)
	}

	if code, body := do(t, "DELETE", ts.URL+"/api/v1/setups/render-dev", ""); code != http.StatusConflict || !strings.Contains(body, "scoped-tokens") {
		t.Errorf("delete in use: %d %s", code, body)
	}
	if code, _ := do(t, "DELETE", u, ""); code != http.StatusNoContent {
		t.Errorf("delete: %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "setups", "my-setup.yaml")); !os.IsNotExist(err) {
		t.Errorf("file still there: %v", err)
	}
	if code, _ := do(t, "GET", u, ""); code != http.StatusNotFound {
		t.Errorf("get deleted: %d", code)
	}
}

func TestScenarioLifecycle(t *testing.T) {
	ts, dir := newServer(t)
	u := ts.URL + "/api/v1/scenarios/my-scenario"
	sc := `{"apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"my-scenario","setup":"render-dev",
	 "steps":[{"call":{"agent":"docs-bot","tool":"list_services"},"expect":{"outcome":"ok"}}]}`
	code, body := do(t, "PUT", u, sc)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	v := decode[struct {
		File      string
		SetupName string
		Item      lab.Scenario
	}](t, body)
	if v.File != "my-scenario.yaml" || v.SetupName != "render-dev" || v.Item.Setup != "setups/render-dev.yaml" {
		t.Errorf("setup given by name should be stored as its file: %+v", v)
	}
	if _, err := os.Stat(filepath.Join(dir, "my-scenario.yaml")); err != nil {
		t.Error(err)
	}
	// Existing files keep their names.
	_, body = do(t, "GET", ts.URL+"/api/v1/scenarios/scoped-tokens", "")
	cur := decode[struct {
		File string
		Item lab.Scenario
	}](t, body)
	cur.Item.Description = "edited"
	b, _ := json.Marshal(cur.Item)
	if code, body := do(t, "PUT", ts.URL+"/api/v1/scenarios/scoped-tokens", string(b)); code != http.StatusOK || !strings.Contains(body, `"file": "01-scoped-tokens.yaml"`) {
		t.Errorf("replace existing: %d %s", code, body)
	}
	if code, body := do(t, "PUT", u, strings.Replace(sc, "render-dev", "no-such-setup", 1)); code != http.StatusUnprocessableEntity || !strings.Contains(body, "no-such-setup") {
		t.Errorf("unknown setup: %d %s", code, body)
	}
	if code, _ := do(t, "DELETE", u, ""); code != http.StatusNoContent {
		t.Errorf("delete: %d", code)
	}
}

func TestValidate(t *testing.T) {
	ts, _ := newServer(t)
	u := ts.URL + "/api/v1/validate"
	y, _ := json.Marshal(map[string]string{"yaml": "apiVersion: writ.dev/v1alpha1\nkind: Scenario\nname: x\nsetup: render-dev\nsteps:\n  - call: {tool: list_services}\n"})
	if _, body := do(t, "POST", u, string(y)); !strings.Contains(body, `"ok": true`) {
		t.Errorf("valid yaml: %s", body)
	}
	y, _ = json.Marshal(map[string]string{"yaml": "apiVersion: writ.dev/v1alpha1\nkind: Scenario\nname: x\nsetup: nope\nsteps:\n  - {call: {tool: a}, wait: 1s}\n"})
	_, body := do(t, "POST", u, string(y))
	r := decode[struct {
		OK       bool
		Problems []string
	}](t, body)
	if r.OK || len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "exactly one of") {
		t.Errorf("invalid yaml: %+v", r)
	}
	_, body = do(t, "POST", u, newSetup)
	if !strings.Contains(body, `"kind": "Setup"`) || !strings.Contains(body, `"ok": true`) {
		t.Errorf("setup JSON: %s", body)
	}
}

func TestPolicyPreview(t *testing.T) {
	ts, _ := newServer(t)
	_, body := do(t, "POST", ts.URL+"/api/v1/policy/preview", `{"data":{"upstreams":{"render":{"mode":"readonly"}}}}`)
	var r struct {
		Data struct {
			Upstreams map[string]map[string]any `json:"upstreams"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &r); err != nil || r.Data.Upstreams["render"]["mode"] != "readonly" || r.Data.Upstreams["render"]["protected_action"] != "deny" {
		t.Errorf("preview: %v %s", err, body)
	}
}

func TestToolCatalog(t *testing.T) {
	ts, _ := newServer(t)
	_, body := do(t, "GET", ts.URL+"/api/v1/upstreams/render-sim/tools", "")
	r := decode[struct{ Tools []lab.Tool }](t, body)
	classes := map[string]string{}
	for _, tl := range r.Tools {
		classes[tl.Name] = tl.Class
	}
	if classes["trigger_deploy"] != "destructive" || classes["list_services"] != "read" || len(r.Tools) < 20 {
		t.Errorf("catalog: %d tools, %v", len(r.Tools), classes)
	}
	if code, _ := do(t, "GET", ts.URL+"/api/v1/upstreams/nope/tools", ""); code != http.StatusNotFound {
		t.Errorf("unknown kind: %d", code)
	}
}

// events reads a run's server-sent events until "done".
func events(t *testing.T, url string) (steps []lab.StepResult, done *lab.Result) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<22)
	var name string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data := []byte(strings.TrimPrefix(line, "data: "))
			switch name {
			case "step":
				var st lab.StepResult
				_ = json.Unmarshal(data, &st)
				steps = append(steps, st)
			case "done":
				done = &lab.Result{}
				_ = json.Unmarshal(data, done)
				return steps, done
			}
		}
	}
	return steps, done
}

func startRun(t *testing.T, ts *httptest.Server, body string) string {
	t.Helper()
	code, resp := do(t, "POST", ts.URL+"/api/v1/runs", body)
	if code != http.StatusAccepted {
		t.Fatalf("start run: %d %s", code, resp)
	}
	return decode[summary](t, resp).ID
}

func TestRunStreamsSteps(t *testing.T) {
	ts, _ := newServer(t)
	id := startRun(t, ts, `{"scenario":"sso-approval"}`)
	steps, done := events(t, ts.URL+"/api/v1/runs/"+id+"/events")
	if done == nil || !done.Passed || len(steps) != 5 || len(done.Steps) != 5 {
		t.Fatalf("steps %d, done %+v", len(steps), done)
	}
	if steps[1].Refused == nil || !strings.Contains(steps[1].Refused[0], "is not an approver") {
		t.Errorf("step 2: %+v", steps[1])
	}
	// The approved call carries its trace: policy, approval, upstream.
	call := done.Steps[3].Call
	var names []string
	for _, sp := range call.Spans {
		names = append(names, sp.Name)
	}
	got := strings.Join(names, ",")
	for _, want := range []string{"tools/call trigger_deploy", "writ.policy", "writ.approval", "upstream tools/call trigger_deploy"} {
		if !strings.Contains(got, want) {
			t.Errorf("trace lacks %q: %s", want, got)
		}
	}
	if code, body := do(t, "GET", ts.URL+"/api/v1/traces/"+call.Event.TraceID, ""); code != http.StatusOK || !strings.Contains(body, "writ.approval") {
		t.Errorf("trace endpoint: %d", code)
	}

	// Late subscribers get the whole run replayed.
	steps2, done2 := events(t, ts.URL+"/api/v1/runs/"+id+"/events")
	if len(steps2) != 5 || done2 == nil || !done2.Passed {
		t.Errorf("replay: %d steps, %+v", len(steps2), done2)
	}
	_, body := do(t, "GET", ts.URL+"/api/v1/runs/"+id, "")
	if r := decode[struct{ Status string }](t, body); r.Status != RunDone {
		t.Errorf("get run: %s", body)
	}
	_, body = do(t, "GET", ts.URL+"/api/v1/runs", "")
	if !strings.Contains(body, id) {
		t.Errorf("list runs: %s", body)
	}
}

// One scenario, another setup: the compare view's building block.
func TestRunWithOtherSetup(t *testing.T) {
	ts, _ := newServer(t)
	sc := `{"apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"prod-deploy","setup":"render-dev",
	 "steps":[{"call":{"agent":"deploy-bot","tool":"trigger_deploy","args":{"serviceId":"srv-sim-prod-api"}}}]}`
	decisions := map[string]string{}
	for _, setup := range []string{"render-dev", "render-prod-approval"} {
		id := startRun(t, ts, `{"scenarioSpec":`+sc+`,"setup":"`+setup+`"}`)
		_, done := events(t, ts.URL+"/api/v1/runs/"+id+"/events")
		if done == nil || len(done.Steps) != 1 {
			t.Fatalf("%s: %+v", setup, done)
		}
		decisions[setup] = done.Steps[0].Call.Decision
	}
	if decisions["render-dev"] != "deny" || decisions["render-prod-approval"] != "approve" {
		t.Errorf("decisions: %v", decisions)
	}
	// An unsaved setup works too.
	id := startRun(t, ts, `{"scenarioSpec":`+sc+`,"setupSpec":`+newSetup+`}`)
	if _, done := events(t, ts.URL+"/api/v1/runs/"+id+"/events"); done == nil || done.Steps[0].Call.Decision != "allow" {
		t.Errorf("unsaved setup: %+v", done)
	}
}

func TestRunRequestErrors(t *testing.T) {
	ts, _ := newServer(t)
	for body, want := range map[string]int{
		`{}`:                  http.StatusBadRequest,
		`{"scenario":"nope"}`: http.StatusNotFound,
		`{"scenario":"sso-approval","setup":"nope"}`:                                                                       http.StatusNotFound,
		`{"scenario":"sso-approval","setup":"render-dev","setupSpec":{}}`:                                                  http.StatusBadRequest,
		`{"scenarioSpec":{"apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"x","setup":"render-dev","steps":[]}}`: http.StatusUnprocessableEntity,
	} {
		if code, resp := do(t, "POST", ts.URL+"/api/v1/runs", body); code != want {
			t.Errorf("%s: %d, want %d (%s)", body, code, want, resp)
		}
	}
	if code, _ := do(t, "GET", ts.URL+"/api/v1/runs/run_nope", ""); code != http.StatusNotFound {
		t.Errorf("unknown run: %d", code)
	}
}

// A human step: the stream says what's waiting, a refused person is told
// why, an approver's decision finishes the run.
func TestHumanDecisionOverHTTP(t *testing.T) {
	ts, _ := newServer(t)
	sc := `{"apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"by-hand","setup":"render-prod-approval",
	 "steps":[{"name":"deploy","call":{"agent":"deploy-bot","tool":"trigger_deploy","args":{"serviceId":"srv-sim-prod-api"}},"expect":{"waits":true}},
	          {"human":{"prompt":"Ship it?"},"expect":{"outcome":"ok","approver":"bob@example.com"}}]}`
	id := startRun(t, ts, `{"scenarioSpec":`+sc+`}`)

	resp, err := http.Get(ts.URL + "/api/v1/runs/" + id + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	sc2 := bufio.NewScanner(resp.Body)
	sc2.Buffer(make([]byte, 1<<20), 1<<22)
	var name string
	var prompt lab.HumanPrompt
	var done *lab.Result
	for sc2.Scan() && done == nil {
		line := sc2.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: ") && name == "human":
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &prompt)
			if prompt.Prompt != "Ship it?" || prompt.Approval.Tool != "trigger_deploy" {
				t.Fatalf("prompt: %+v", prompt)
			}
			if _, body := do(t, "GET", ts.URL+"/api/v1/runs/"+id, ""); !strings.Contains(body, `"prompt": "Ship it?"`) {
				t.Errorf("the run shows what's waiting: %s", body)
			}
			code, body := do(t, "POST", ts.URL+"/api/v1/runs/"+id+"/decisions", `{"approve":true,"by":"alice@example.com"}`)
			if r := decode[lab.DecisionReply](t, body); code != http.StatusOK || r.Accepted || !strings.Contains(strings.Join(r.Refused, ""), "two-person rule") {
				t.Errorf("alice: %d %s", code, body)
			}
			code, body = do(t, "POST", ts.URL+"/api/v1/runs/"+id+"/decisions", `{"approve":true,"by":"bob@example.com","comment":"ok"}`)
			if r := decode[lab.DecisionReply](t, body); code != http.StatusOK || !r.Accepted {
				t.Errorf("bob: %d %s", code, body)
			}
		case strings.HasPrefix(line, "data: ") && name == "done":
			done = &lab.Result{}
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), done)
		}
	}
	if done == nil || !done.Passed {
		t.Fatalf("run: %+v", done)
	}
	if code, _ := do(t, "POST", ts.URL+"/api/v1/runs/"+id+"/decisions", `{"approve":true,"by":"bob@example.com"}`); code != http.StatusConflict {
		t.Errorf("nothing waiting: %d", code)
	}
	if code, _ := do(t, "POST", ts.URL+"/api/v1/runs/"+id+"/decisions", `{"approve":true}`); code != http.StatusBadRequest {
		t.Errorf("no by: %d", code)
	}
}

// Creating never replaces: not an item with the same name, nor a file that
// doesn't load.
func TestCreateOnly(t *testing.T) {
	ts, dir := newServer(t)
	setups, scenarios := ts.URL+"/api/v1/setups/", ts.URL+"/api/v1/scenarios/"
	const sc = `{"apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"mine","setup":"render-dev","steps":[{"call":{"tool":"list_services"}}]}`
	for _, tc := range []struct{ url, file, body string }{
		{setups + "my-setup", "setups/my-setup.yaml", newSetup},
		{scenarios + "mine", "mine.yaml", sc},
	} {
		if code, body := do(t, "PUT", tc.url, tc.body, "If-None-Match", "*"); code != http.StatusCreated {
			t.Fatalf("%s: create: %d %s", tc.file, code, body)
		}
		if code, body := do(t, "PUT", tc.url, tc.body, "If-None-Match", "*"); code != http.StatusConflict || !strings.Contains(body, "already exists ("+tc.file+")") {
			t.Errorf("%s: create again: %d %s", tc.file, code, body)
		}
		if code, _ := do(t, "PUT", tc.url, tc.body); code != http.StatusOK {
			t.Errorf("%s: replace: %d", tc.file, code)
		}
		path := filepath.Join(dir, tc.file)
		if err := os.WriteFile(path, []byte("kind: Broken\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, hdr := range [][]string{nil, {"If-None-Match", "*"}} {
			if code, body := do(t, "PUT", tc.url, tc.body, hdr...); code != http.StatusConflict || !strings.Contains(body, "fix or rename that file") {
				t.Errorf("%s: over a file that doesn't load: %d %s", tc.file, code, body)
			}
		}
		if b, _ := os.ReadFile(path); string(b) != "kind: Broken\n" {
			t.Errorf("%s was overwritten:\n%s", tc.file, b)
		}
	}
}

func TestValidateChecksAgentsAndWarns(t *testing.T) {
	ts, _ := newServer(t)
	type reply struct {
		OK                 bool
		Problems, Warnings []string
	}
	const sc = `{"apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"mine","setup":"fake-dev","steps":[{"call":{"agent":"docs-bot","tool":"get_item"}}]}`
	_, body := do(t, "POST", ts.URL+"/api/v1/validate", sc)
	if r := decode[reply](t, body); r.OK || len(r.Problems) != 1 || !strings.Contains(r.Problems[0], `agent "docs-bot" is not in setup "fake-dev"`) {
		t.Errorf("an agent the setup lacks: %+v", r)
	}
	if code, body := do(t, "PUT", ts.URL+"/api/v1/scenarios/mine", sc); code != http.StatusUnprocessableEntity || !strings.Contains(body, "docs-bot") {
		t.Errorf("saving it: %d %s", code, body)
	}
	_, body = do(t, "POST", ts.URL+"/api/v1/validate", strings.Replace(newSetup, "render-sim", "fake", 1))
	if r := decode[reply](t, body); !r.OK || len(r.Warnings) == 0 || !strings.Contains(r.Warnings[0], "has no effect here") {
		t.Errorf("scopes for another upstream: %+v", r)
	}
}

// A run of unsaved edits keeps them, so they can be edited again.
func TestUnsavedRunKeepsItsScenario(t *testing.T) {
	ts, _ := newServer(t)
	type run struct {
		ID, Scenario string
		Unsaved      bool
		ScenarioSpec *lab.Scenario
	}
	start := func(body string) run {
		t.Helper()
		code, b := do(t, "POST", ts.URL+"/api/v1/runs", body)
		if code != http.StatusAccepted {
			t.Fatalf("%d %s", code, b)
		}
		started := decode[run](t, b)
		_, b = do(t, "GET", ts.URL+"/api/v1/runs/"+started.ID, "")
		got := decode[run](t, b)
		if got.Unsaved != started.Unsaved {
			t.Errorf("summary says unsaved %v, the run %v", started.Unsaved, got.Unsaved)
		}
		return got
	}
	r := start(`{"scenarioSpec":{"apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"draft","setup":"render-dev","steps":[{"name":"look","call":{"tool":"list_services"}}]}}`)
	if !r.Unsaved || r.ScenarioSpec == nil || r.ScenarioSpec.Steps[0].Name != "look" || r.ScenarioSpec.Setup != "render-dev" {
		t.Errorf("unsaved run: %+v", r)
	}
	if r := start(`{"scenario":"scoped-tokens"}`); r.Unsaved || r.ScenarioSpec != nil {
		t.Errorf("saved run: %+v", r)
	}
}

func TestConnectToAServerByURL(t *testing.T) {
	srv := fakeupstream.NewServer(fakeupstream.NewStore())
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hunter2" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(up.Close)
	ts, _ := newServerWith(t, &lab.Servers{AllowURLs: true})
	api := ts.URL + "/api/v1"
	spec := `{"kind":"url","name":"notes","url":"` + up.URL + `"}`

	if code, body := do(t, "POST", api+"/upstreams/connect", spec); code != http.StatusUnprocessableEntity || !strings.Contains(body, "wants a token") {
		t.Errorf("without a token: %d %s", code, body)
	}
	if code, body := do(t, "PUT", api+"/upstreams/token", `{"url":"`+up.URL+`","token":"hunter2"}`); code != http.StatusNoContent {
		t.Fatalf("token: %d %s", code, body)
	}
	code, body := do(t, "POST", api+"/upstreams/connect", spec)
	if r := decode[struct{ Tools []lab.Tool }](t, body); code != http.StatusOK || len(r.Tools) != 5 {
		t.Errorf("connect: %d %s", code, body)
	}
	_, body = do(t, "GET", api+"/upstreams", "")
	if !strings.Contains(body, `"urls": true`) || !strings.Contains(body, up.URL) || strings.Contains(body, "hunter2") {
		t.Errorf("upstreams should say which URLs have a token, not the token: %s", body)
	}

	// The default mode the editor shows is the one a run uses.
	_, body = do(t, "POST", api+"/policy/preview", `{"data":{},"upstream":`+spec+`}`)
	if r := decode[struct {
		Data struct{ Upstreams map[string]map[string]any }
	}](t, body); r.Data.Upstreams["notes"]["mode"] != "readonly" {
		t.Errorf("preview: %s", body)
	}
}

func TestServersTheLabLacks(t *testing.T) {
	ts, _ := newServer(t)
	api := ts.URL + "/api/v1"
	for _, spec := range []string{`{"kind":"url","url":"http://127.0.0.1:1/mcp"}`, `{"kind":"server","name":"x"}`} {
		if code, body := do(t, "POST", api+"/upstreams/connect", spec); code != http.StatusUnprocessableEntity || !strings.Contains(body, "this lab") {
			t.Errorf("connect %s: %d %s", spec, code, body)
		}
		setup := `{"apiVersion":"writ.dev/v1alpha1","kind":"Setup","name":"x","upstream":` + spec + `}`
		if _, body := do(t, "POST", api+"/validate", setup); !strings.Contains(body, `"ok": true`) || !strings.Contains(body, "this lab") {
			t.Errorf("a setup another lab can use is valid here, with a warning: %s", body)
		}
	}
	if code, _ := do(t, "PUT", api+"/upstreams/token", `{"url":"http://127.0.0.1:1","token":"x"}`); code != http.StatusUnprocessableEntity {
		t.Errorf("token: %d", code)
	}
}

func TestCancelRun(t *testing.T) {
	ts, _ := newServer(t)
	id := startRun(t, ts, `{"scenarioSpec":{"apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"slow","setup":"render-dev","steps":[{"wait":"5m"},{"verifyAudit":{}}]}}`)
	cancel := ts.URL + "/api/v1/runs/" + id + "/cancel"
	if code, body := do(t, "POST", cancel, "{}"); code != http.StatusNoContent {
		t.Fatalf("cancel: %d %s", code, body)
	}
	_, res := events(t, ts.URL+"/api/v1/runs/"+id+"/events")
	if res == nil || res.Passed || !res.Stopped || len(res.Steps) > 1 {
		t.Errorf("result: %+v", res)
	}
	if code, _ := do(t, "POST", cancel, "{}"); code != http.StatusConflict {
		t.Errorf("a finished run: %d", code)
	}
	if code, _ := do(t, "POST", ts.URL+"/api/v1/runs/run_nope/cancel", "{}"); code != http.StatusNotFound {
		t.Errorf("no such run: %d", code)
	}
	if _, body := do(t, "GET", ts.URL+"/api/v1/runs", ""); !strings.Contains(body, `"stopped": true`) {
		t.Errorf("list: %s", body)
	}
}

func TestYAMLEndpoints(t *testing.T) {
	ts, dir := newServer(t)
	quote := func(s string) string { b, _ := json.Marshal(map[string]string{"yaml": s}); return string(b) }
	text := "# Mine.\napiVersion: writ.dev/v1alpha1\nkind: Setup\nname: typed\nupstream: {kind: fake}\n"
	url := ts.URL + "/api/v1/setups/typed"
	if code, body := do(t, "PUT", url, quote(text)); code != http.StatusCreated || decode[struct{ YAML string }](t, body).YAML != text {
		t.Fatalf("save text: %d %s", code, body)
	}
	if code, body := do(t, "PUT", url, quote("kind: Setup\nname: [")); code != http.StatusUnprocessableEntity {
		t.Errorf("text that doesn't parse: %d %s", code, body)
	}
	if code, _ := do(t, "PUT", url, quote(strings.Replace(text, "typed", "other", 1))); code != http.StatusBadRequest {
		t.Errorf("another name: %d", code)
	}

	// What a form would write, before it's valid.
	draft := `{"apiVersion":"writ.dev/v1alpha1","kind":"Setup","name":"typed","description":"d","upstream":{"kind":""}}`
	code, body := do(t, "POST", ts.URL+"/api/v1/yaml", draft)
	if got := decode[struct{ YAML string }](t, body).YAML; code != http.StatusOK || !strings.HasPrefix(got, "# Mine.\n") || !strings.Contains(got, "description: d\n") {
		t.Errorf("preview: %d %s", code, body)
	}

	if code, body := do(t, "POST", url+"/rename", `{"name":"Bad Name"}`); code != http.StatusUnprocessableEntity {
		t.Errorf("bad name: %d %s", code, body)
	}
	if code, body := do(t, "POST", url+"/rename", `{"name":"renamed"}`); code != http.StatusOK || !strings.Contains(body, "setups/renamed.yaml") {
		t.Errorf("rename: %d %s", code, body)
	}

	if err := os.WriteFile(filepath.Join(dir, "setups", "bad.yaml"), []byte("kind: Setup\nname: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	file := ts.URL + "/api/v1/file?path=setups/bad.yaml"
	if code, body := do(t, "GET", file, ""); code != http.StatusOK || !strings.Contains(body, `name: [`) {
		t.Errorf("read a broken file: %d %s", code, body)
	}
	if code, _ := do(t, "PUT", file, quote("kind: Setup")); code != http.StatusUnprocessableEntity {
		t.Errorf("still broken: %d", code)
	}
	if code, body := do(t, "PUT", file, quote(strings.Replace(text, "typed", "fixed", 1))); code != http.StatusOK || !strings.Contains(body, `"name": "fixed"`) {
		t.Errorf("fix: %d %s", code, body)
	}
	if code, _ := do(t, "GET", ts.URL+"/api/v1/file?path=../go.mod", ""); code != http.StatusNotFound {
		t.Errorf("outside the workspace: %d", code)
	}
}
