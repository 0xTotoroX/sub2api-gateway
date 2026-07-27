package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 端到端验证：确认真正转发到上游的请求体带有按模型解析出的输出上限。
func TestProxyInjectsAnthropicMaxOutputTokens(t *testing.T) {
	dir := t.TempDir()
	pricingPath := filepath.Join(dir, "model_pricing.json")
	pricing := `{
		"claude-probe-opus": {"max_output_tokens": 128000},
		"claude-probe-haiku": {"max_output_tokens": 4096}
	}`
	if err := os.WriteFile(pricingPath, []byte(pricing), 0o600); err != nil {
		t.Fatalf("write pricing: %v", err)
	}

	forwarded := make(chan string, 8)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[
				{"id":"claude-probe-opus","object":"model"},
				{"id":"claude-probe-haiku","object":"model"},
				{"id":"claude-probe-unlisted","object":"model"},
				{"id":"grok-probe","object":"model"}]}`)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read upstream body: %v", err)
			return
		}
		forwarded <- string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	cfg.Groups = []GroupConfig{
		{
			ID:       13,
			Name:     "claude",
			Platform: "anthropic",
			KeyEnv:   "TEST_CLAUDE_KEY",
			Key:      "claude-secret",
			Models:   []string{"claude-probe-opus", "claude-probe-haiku", "claude-probe-unlisted"},
		},
		{
			ID:       14,
			Name:     "grok",
			Platform: "grok",
			KeyEnv:   "TEST_GROK_KEY",
			Key:      "grok-secret",
			Models:   []string{"grok-probe"},
		},
	}

	gateway := newTestGateway(t, cfg, upstream.Client())
	gateway.outputLimits = &outputLimitCatalog{
		path:     pricingPath,
		fallback: defaultAnthropicFallbackMaxOutputTokens,
	}
	server := httptest.NewServer(gateway.Handler())
	defer server.Close()

	tests := []struct {
		name    string
		body    string
		want    int
		present bool
	}{
		{
			name:    "missing value is filled from catalog",
			body:    `{"model":"claude-probe-opus","input":"hi"}`,
			want:    128000,
			present: true,
		},
		{
			name:    "null is treated as missing",
			body:    `{"model":"claude-probe-opus","input":"hi","max_output_tokens":null}`,
			want:    128000,
			present: true,
		},
		{
			name:    "in-range client value is preserved",
			body:    `{"model":"claude-probe-opus","input":"hi","max_output_tokens":4096}`,
			want:    4096,
			present: true,
		},
		{
			name:    "oversized client value is clamped",
			body:    `{"model":"claude-probe-opus","input":"hi","max_output_tokens":999999}`,
			want:    128000,
			present: true,
		},
		{
			name:    "per-model limit differs for a smaller model",
			body:    `{"model":"claude-probe-haiku","input":"hi"}`,
			want:    4096,
			present: true,
		},
		{
			name:    "model absent from catalog uses conservative fallback",
			body:    `{"model":"claude-probe-unlisted","input":"hi"}`,
			want:    defaultAnthropicFallbackMaxOutputTokens,
			present: true,
		},
		{
			name:    "non-anthropic platform is untouched",
			body:    `{"model":"grok-probe","input":"hi"}`,
			present: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request, err := http.NewRequest(http.MethodPost, server.URL+"/v1/responses", strings.NewReader(test.body))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer router-secret")
			request.Header.Set("Content-Type", "application/json")
			response, err := server.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				payload, _ := io.ReadAll(response.Body)
				t.Fatalf("status = %d, body = %s", response.StatusCode, payload)
			}

			var upstreamBody string
			select {
			case upstreamBody = <-forwarded:
			default:
				t.Fatal("upstream received no request")
			}

			var parsed map[string]json.RawMessage
			if err := json.Unmarshal([]byte(upstreamBody), &parsed); err != nil {
				t.Fatalf("unmarshal forwarded body: %v", err)
			}
			got, present := decodeMaxOutputTokens(parsed["max_output_tokens"])
			if present != test.present {
				t.Fatalf("max_output_tokens present = %v, want %v (body: %s)", present, test.present, upstreamBody)
			}
			if test.present && got != test.want {
				t.Fatalf("max_output_tokens = %d, want %d (body: %s)", got, test.want, upstreamBody)
			}
		})
	}
}
