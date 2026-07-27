package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPrepareUpstreamBodyLeavesUnfilteredRequestsUnchanged(t *testing.T) {
	tests := []struct {
		name     string
		platform string
		path     string
		body     string
	}{
		{
			name:     "Anthropic function tool",
			platform: "anthropic",
			path:     "/v1/responses",
			body:     "{\n  \"model\": \"claude-test\",\n  \"tools\": [{\"type\":\"function\",\"name\":\"lookup\"}]\n}",
		},
		{
			name:     "OpenAI platform with hosted search",
			platform: "openai",
			path:     "/v1/responses",
			body:     "{\n  \"model\": \"gpt-test\",\n  \"tools\": [{\"type\":\"web_search\"}]\n}",
		},
		{
			name:     "Grok platform with hosted search",
			platform: "grok",
			path:     "/v1/responses",
			body:     "{\n  \"model\": \"grok-test\",\n  \"tools\": [{\"type\":\"web_search\"}]\n}",
		},
		{
			name:     "Anthropic Chat Completions",
			platform: "anthropic",
			path:     "/v1/chat/completions",
			body:     "{\n  \"model\": \"claude-test\",\n  \"tools\": [{\"type\":\"web_search\"}]\n}",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			original := []byte(test.body)
			snapshot := append([]byte(nil), original...)
			prepared, err := prepareUpstreamBody(original, test.platform, test.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := prepared.Body
			if !bytes.Equal(got, snapshot) {
				t.Fatalf("body changed:\n got: %s\nwant: %s", got, snapshot)
			}
			if !bytes.Equal(original, snapshot) {
				t.Fatalf("input body was mutated:\n got: %s\nwant: %s", original, snapshot)
			}
		})
	}
}

func TestPrepareUpstreamBodyFiltersAnthropicHostedSearchTypes(t *testing.T) {
	body := []byte(`{
		"model":"claude-test",
		"tools":[
			{"type":"web_search"},
			{"type":"web_search_20250305"},
			{"type":"google_search"},
			{"type":"file_search","vector_store_ids":["vs_1"]},
			{"type":"function","name":"lookup","parameters":{"type":"object"}}
		],
		"tool_choice":"auto"
	}`)
	snapshot := append([]byte(nil), body...)

	prepared, err := prepareUpstreamBody(body, "anthropic", "/v1/responses", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := prepared.Body
	if !bytes.Equal(body, snapshot) {
		t.Fatal("input body was mutated")
	}

	var request struct {
		Tools []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"tools"`
		ToolChoice json.RawMessage `json:"tool_choice"`
	}
	if err := json.Unmarshal(got, &request); err != nil {
		t.Fatal(err)
	}
	if len(request.Tools) != 2 {
		t.Fatalf("tools = %#v, want file_search and function", request.Tools)
	}
	if request.Tools[0].Type != "file_search" || request.Tools[1].Type != "function" || request.Tools[1].Name != "lookup" {
		t.Fatalf("tools = %#v, want retained tools in original order", request.Tools)
	}
	if string(request.ToolChoice) != `"auto"` {
		t.Fatalf("tool_choice = %s, want auto", request.ToolChoice)
	}
}

func TestPrepareUpstreamBodyDropsToolsAndChoiceWhenOnlySearchRemains(t *testing.T) {
	body := []byte(`{
		"model":"claude-test",
		"tools":[{"type":"web_search"},{"type":"google_search"}],
		"tool_choice":"required"
	}`)

	prepared, err := prepareUpstreamBody(body, "anthropic", "/v1/responses", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := prepared.Body
	var request map[string]json.RawMessage
	if err := json.Unmarshal(got, &request); err != nil {
		t.Fatal(err)
	}
	if _, ok := request["tools"]; ok {
		t.Fatalf("tools survived filtering: %s", got)
	}
	if _, ok := request["tool_choice"]; ok {
		t.Fatalf("tool_choice survived without tools: %s", got)
	}
}

func TestPrepareUpstreamBodyKeepsFunctionAndValidChoice(t *testing.T) {
	body := []byte(`{
		"model":"claude-test",
		"tools":[
			{"type":"web_search"},
			{"type":"function","name":"get_weather","description":"weather","parameters":{"type":"object"}}
		],
		"tool_choice":{"type":"function","name":"get_weather"}
	}`)

	prepared, err := prepareUpstreamBody(body, "anthropic", "/v1/responses", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := prepared.Body
	var request struct {
		Tools      []json.RawMessage `json:"tools"`
		ToolChoice json.RawMessage   `json:"tool_choice"`
	}
	if err := json.Unmarshal(got, &request); err != nil {
		t.Fatal(err)
	}
	if len(request.Tools) != 1 {
		t.Fatalf("tools = %s, want one function", request.Tools)
	}
	var tool map[string]json.RawMessage
	if err := json.Unmarshal(request.Tools[0], &tool); err != nil {
		t.Fatal(err)
	}
	if string(tool["type"]) != `"function"` || string(tool["name"]) != `"get_weather"` {
		t.Fatalf("function tool changed: %s", request.Tools[0])
	}
	var choice map[string]string
	if err := json.Unmarshal(request.ToolChoice, &choice); err != nil {
		t.Fatal(err)
	}
	if choice["type"] != "function" || choice["name"] != "get_weather" {
		t.Fatalf("tool_choice changed: %s", request.ToolChoice)
	}
}

func TestPrepareUpstreamBodyDropsChoiceTargetingRemovedSearch(t *testing.T) {
	body := []byte(`{
		"model":"claude-test",
		"tools":[
			{"type":"google_search"},
			{"type":"function","name":"lookup","parameters":{"type":"object"}}
		],
		"tool_choice":{"type":"google_search"}
	}`)

	prepared, err := prepareUpstreamBody(body, "anthropic", "/v1/responses", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := prepared.Body
	var request map[string]json.RawMessage
	if err := json.Unmarshal(got, &request); err != nil {
		t.Fatal(err)
	}
	if _, ok := request["tool_choice"]; ok {
		t.Fatalf("tool_choice targeting removed search survived: %s", got)
	}
	if _, ok := request["tools"]; !ok {
		t.Fatalf("retained function tool was removed: %s", got)
	}
}

func TestProxyScopesAnthropicHostedSearchFilterToResponses(t *testing.T) {
	captured := make(chan []byte, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"claude-test","object":"model"}]}`)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read upstream body: %v", err)
			return
		}
		captured <- body
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	cfg.Groups = []GroupConfig{{
		ID:       13,
		Name:     "claude",
		Platform: "anthropic",
		KeyEnv:   "TEST_CLAUDE_KEY",
		Key:      "claude-secret",
		Models:   []string{"claude-test"},
	}}
	gateway := newTestGateway(t, cfg, upstream.Client())
	server := httptest.NewServer(gateway.Handler())
	defer server.Close()

	tests := []struct {
		name      string
		path      string
		wantExact bool
	}{
		{name: "Responses filters search", path: "/v1/responses"},
		{name: "Chat Completions remains byte exact", path: "/v1/chat/completions", wantExact: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := `{
				"model":"claude-test",
				"tools":[
					{"type":"web_search"},
					{"type":"function","name":"lookup","parameters":{"type":"object"}}
				],
				"tool_choice":{"type":"function","name":"lookup"}
			}`
			request, err := http.NewRequest(http.MethodPost, server.URL+test.path, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer router-secret")
			response, err := server.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				payload, _ := io.ReadAll(response.Body)
				t.Fatalf("status = %d body=%s", response.StatusCode, payload)
			}

			got := <-captured
			if test.wantExact {
				if string(got) != body {
					t.Fatalf("body changed:\n got: %s\nwant: %s", got, body)
				}
				return
			}
			var forwarded struct {
				Tools []struct {
					Type string `json:"type"`
					Name string `json:"name"`
				} `json:"tools"`
			}
			if err := json.Unmarshal(got, &forwarded); err != nil {
				t.Fatal(err)
			}
			if len(forwarded.Tools) != 1 || forwarded.Tools[0].Type != "function" || forwarded.Tools[0].Name != "lookup" {
				t.Fatalf("forwarded tools = %#v, want only lookup function", forwarded.Tools)
			}
		})
	}
}


func TestPrepareUpstreamBodyFlattensAnthropicNamespaceTools(t *testing.T) {
	body := []byte(`{
		"model":"claude-test",
		"tools":[
			{"type":"function","name":"shell"},
			{"type":"namespace","name":"node_repl","tools":[
				{"type":"function","name":"js","description":"run js","parameters":{"type":"object","properties":{}}}
			]},
			{"type":"web_search"}
		],
		"tool_choice":{"type":"namespace","name":"node_repl"},
		"input":[
			{"type":"function_call","call_id":"c1","name":"js","namespace":"node_repl","arguments":"{}"}
		]
	}`)
	prepared, err := prepareUpstreamBody(body, "anthropic", "/v1/responses", nil)
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		Tools []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"tools"`
		ToolChoice json.RawMessage `json:"tool_choice"`
		Input []struct {
			Type      string `json:"type"`
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"input"`
	}
	if err := json.Unmarshal(prepared.Body, &request); err != nil {
		t.Fatal(err)
	}
	if len(request.Tools) != 2 {
		t.Fatalf("tools=%#v, want shell + flattened namespace child", request.Tools)
	}
	if request.Tools[0].Type != "function" || request.Tools[0].Name != "shell" {
		t.Fatalf("first tool=%#v", request.Tools[0])
	}
	if request.Tools[1].Type != "function" || request.Tools[1].Name != "node_repl__js" {
		t.Fatalf("flattened tool=%#v", request.Tools[1])
	}
	var choice string
	if err := json.Unmarshal(request.ToolChoice, &choice); err != nil || choice != "auto" {
		t.Fatalf("tool_choice=%s err=%v, want auto", request.ToolChoice, err)
	}
	if len(request.Input) != 1 || request.Input[0].Name != "node_repl__js" || request.Input[0].Namespace != "" {
		t.Fatalf("input call=%#v", request.Input)
	}
	if prepared.NamespaceNames["node_repl__js"] != (namespacedToolName{Namespace: "node_repl", Name: "js"}) {
		t.Fatalf("namespace map=%#v", prepared.NamespaceNames)
	}
}

func TestRestoreResponsesNamespacePayloadRewritesFunctionCalls(t *testing.T) {
	names := map[string]namespacedToolName{
		"node_repl__js": {Namespace: "node_repl", Name: "js"},
	}
	payload := []byte(`{"type":"response.output_item.done","item":{"type":"function_call","name":"node_repl__js","arguments":"{}"}}`)
	got, changed, err := restoreResponsesNamespacePayload(payload, names)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v got=%s", changed, err, got)
	}
	if !bytes.Contains(got, []byte(`"name":"js"`)) || !bytes.Contains(got, []byte(`"namespace":"node_repl"`)) {
		t.Fatalf("restored=%s", got)
	}
}

func TestRestoreNamespaceSSERewritesDataFrames(t *testing.T) {
	names := map[string]namespacedToolName{
		"node_repl__js": {Namespace: "node_repl", Name: "js"},
	}
	payload := []byte("event: response.output_item.done\ndata: {\"item\":{\"type\":\"function_call\",\"name\":\"node_repl__js\"}}\n\ndata: [DONE]\n\n")
	got, changed, err := restoreNamespaceSSE(payload, names)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v got=%s", changed, err, got)
	}
	if !bytes.Contains(got, []byte(`"name":"js"`)) || !bytes.Contains(got, []byte(`"namespace":"node_repl"`)) {
		t.Fatalf("restored=%s", got)
	}
	if !bytes.Contains(got, []byte("data: [DONE]")) {
		t.Fatalf("missing done frame: %s", got)
	}
}

func TestPrepareUpstreamBodyLeavesOpenAINamespaceUnchanged(t *testing.T) {
	body := []byte(`{"model":"gpt-test","tools":[{"type":"namespace","name":"node_repl","tools":[{"type":"function","name":"js"}]}]}`)
	prepared, err := prepareUpstreamBody(body, "openai", "/v1/responses", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(prepared.Body, body) {
		t.Fatalf("openai body changed: %s", prepared.Body)
	}
	if prepared.NamespaceNames != nil {
		t.Fatalf("unexpected namespace map: %#v", prepared.NamespaceNames)
	}
}
