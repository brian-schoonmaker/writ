package gateway_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/gateway"
)

// rawSession posts JSON-RPC exactly as written, as a hostile agent could;
// the SDK's client would tidy it up.
type rawSession struct {
	url, id, token string
}

const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`

func openRaw(t *testing.T, url, token string) *rawSession {
	t.Helper()
	s := &rawSession{url: url, token: token}
	h, _ := s.post(t, initialize)
	if s.id = h.Get("Mcp-Session-Id"); s.id == "" {
		t.Fatal("no session")
	}
	return s
}

func (s *rawSession) post(t *testing.T, body string) (http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if s.id != "" {
		req.Header.Set("Mcp-Session-Id", s.id)
	}
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.Header, string(b)
}

// call sends tools/call with args written into the message unchanged.
func (s *rawSession) call(t *testing.T, tool, args string) string {
	t.Helper()
	_, out := s.post(t, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+args+`}}`)
	return out
}

// Policy and the upstream must read the same arguments. JSON with a repeated
// key means different things to different parsers, so an agent could show
// policy a staging service and the upstream a production one.
func TestUpstreamGetsWhatPolicyChecked(t *testing.T) {
	var received []string
	no := false
	srv := mcp.NewServer(&mcp.Implementation{Name: "up"}, nil)
	srv.AddTool(&mcp.Tool{Name: "act", InputSchema: json.RawMessage(`{"type":"object"}`), Annotations: &mcp.ToolAnnotations{DestructiveHint: &no}},
		func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			received = append(received, string(r.Params.Arguments))
			return &mcp.CallToolResult{}, nil
		})
	engine := &recordingEngine{}
	gw := gateway.New(inMemory{srv}, quiet)
	gw.EnablePolicy(engine)
	t.Cleanup(func() { _ = gw.Close() })
	if err := gw.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(gw.HTTPHandler(nil))
	t.Cleanup(ts.Close)
	agent := openRaw(t, ts.URL, "")

	for name, args := range map[string]string{
		"repeated key":                `{"serviceId":"PROD","serviceId":"STAGING"}`,
		"repeated key, escaped":       `{"serviceId":"PROD","service\u0049d":"STAGING"}`,
		"keys differing in case":      `{"serviceId":"STAGING","serviceid":"PROD"}`,
		"Unicode case (Kelvin sign)":  `{"key":"a","\u212aey":"b"}`,
		"repeated key inside a list":  `{"envVars":[{"key":"A","key":"B"}]}`,
		"repeated key inside objects": `{"a":{"b":{"c":1,"c":2}}}`,
		"not an object":               `["PROD"]`,
		"nested without end":          strings.Repeat(`{"a":`, 100) + "1" + strings.Repeat("}", 100),
	} {
		engine.last.Args = nil
		if out := agent.call(t, "act", args); !strings.Contains(out, "denied by policy: arguments") {
			t.Errorf("%s: want a refusal, got %s", name, out)
		}
		if engine.last.Args != nil {
			t.Errorf("%s: policy was asked about arguments that mean two things", name)
		}
	}
	if len(received) != 0 {
		t.Fatalf("the upstream received refused calls: %v", received)
	}

	// Accepted arguments arrive whole: digits, markup, and null included.
	agent.call(t, "act", `{ "id": 9007199254740993, "html": "<b>&", "none": null, "list": [1.50, {}] }`)
	if want := `{"html":"<b>&","id":9007199254740993,"list":[1.50,{}],"none":null}`; len(received) != 1 || received[0] != want {
		t.Errorf("upstream received %v, want %s", received, want)
	}
}
