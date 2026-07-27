package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func newTestCatalog(t *testing.T, entries map[string]any) *outputLimitCatalog {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "model_pricing.json")
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatalf("marshal entries: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write pricing file: %v", err)
	}
	return &outputLimitCatalog{path: path, fallback: defaultAnthropicFallbackMaxOutputTokens}
}

func maxOutputTokensOf(t *testing.T, body []byte) (int, bool) {
	t.Helper()
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	return decodeMaxOutputTokens(parsed["max_output_tokens"])
}

func TestOutputLimitCatalogReadsPerModelLimit(t *testing.T) {
	catalog := newTestCatalog(t, map[string]any{
		"claude-opus-5":   map[string]any{"max_output_tokens": 128000},
		"claude-3-haiku":  map[string]any{"max_output_tokens": 4096},
		"claude-opus-4-1": map[string]any{"max_output_tokens": 32000},
	})

	for model, want := range map[string]int{
		"claude-opus-5":   128000,
		"claude-3-haiku":  4096,
		"claude-opus-4-1": 32000,
	} {
		if got := catalog.Limit(model); got != want {
			t.Fatalf("Limit(%q) = %d, want %d", model, got, want)
		}
	}
}

// 未收录模型必须退到保守值，而不是继承上一个模型的上限。
func TestOutputLimitCatalogFallsBackForUnknownModel(t *testing.T) {
	catalog := newTestCatalog(t, map[string]any{
		"claude-opus-5": map[string]any{"max_output_tokens": 128000},
	})
	if got := catalog.Limit("claude-brand-new-9"); got != defaultAnthropicFallbackMaxOutputTokens {
		t.Fatalf("unknown model limit = %d, want fallback %d", got, defaultAnthropicFallbackMaxOutputTokens)
	}
}

func TestOutputLimitCatalogFallsBackWhenFileMissing(t *testing.T) {
	catalog := &outputLimitCatalog{
		path:     filepath.Join(t.TempDir(), "absent.json"),
		fallback: defaultAnthropicFallbackMaxOutputTokens,
	}
	if got := catalog.Limit("claude-opus-5"); got != defaultAnthropicFallbackMaxOutputTokens {
		t.Fatalf("missing-file limit = %d, want fallback %d", got, defaultAnthropicFallbackMaxOutputTokens)
	}
}

// 目录随上游同步更新后，无需重启即可生效。
func TestOutputLimitCatalogPicksUpFileUpdate(t *testing.T) {
	catalog := newTestCatalog(t, map[string]any{
		"claude-opus-5": map[string]any{"max_output_tokens": 64000},
	})
	if got := catalog.Limit("claude-opus-5"); got != 64000 {
		t.Fatalf("initial limit = %d, want 64000", got)
	}

	raw, err := json.Marshal(map[string]any{
		"claude-opus-5": map[string]any{"max_output_tokens": 128000},
	})
	if err != nil {
		t.Fatalf("marshal update: %v", err)
	}
	if err := os.WriteFile(catalog.path, raw, 0o600); err != nil {
		t.Fatalf("rewrite pricing file: %v", err)
	}
	catalog.mu.Lock()
	catalog.loaded = false
	catalog.mu.Unlock()

	if got := catalog.Limit("claude-opus-5"); got != 128000 {
		t.Fatalf("updated limit = %d, want 128000", got)
	}
}

func TestPrepareUpstreamBodyInjectsMissingMaxOutputTokens(t *testing.T) {
	catalog := newTestCatalog(t, map[string]any{
		"claude-opus-5": map[string]any{"max_output_tokens": 128000},
	})
	body := []byte(`{"model":"claude-opus-5","input":"hi","stream":true}`)

	prepared, err := prepareUpstreamBody(body, "anthropic", "/v1/responses", catalog)
	if err != nil {
		t.Fatalf("prepareUpstreamBody: %v", err)
	}
	got, present := maxOutputTokensOf(t, prepared.Body)
	if !present || got != 128000 {
		t.Fatalf("max_output_tokens = (%d, %v), want (128000, true)", got, present)
	}
}

// 客户端显式传值在上限内时必须原样保留。
func TestPrepareUpstreamBodyPreservesClientValue(t *testing.T) {
	catalog := newTestCatalog(t, map[string]any{
		"claude-opus-5": map[string]any{"max_output_tokens": 128000},
	})
	body := []byte(`{"model":"claude-opus-5","max_output_tokens":4096}`)

	prepared, err := prepareUpstreamBody(body, "anthropic", "/v1/responses", catalog)
	if err != nil {
		t.Fatalf("prepareUpstreamBody: %v", err)
	}
	got, _ := maxOutputTokensOf(t, prepared.Body)
	if got != 4096 {
		t.Fatalf("max_output_tokens = %d, want 4096 preserved", got)
	}
}

// 超过模型真实上限时收敛，否则上游直接拒绝整个请求。
func TestPrepareUpstreamBodyClampsOversizedValue(t *testing.T) {
	catalog := newTestCatalog(t, map[string]any{
		"claude-opus-5": map[string]any{"max_output_tokens": 128000},
	})
	body := []byte(`{"model":"claude-opus-5","max_output_tokens":999999}`)

	prepared, err := prepareUpstreamBody(body, "anthropic", "/v1/responses", catalog)
	if err != nil {
		t.Fatalf("prepareUpstreamBody: %v", err)
	}
	got, _ := maxOutputTokensOf(t, prepared.Body)
	if got != 128000 {
		t.Fatalf("max_output_tokens = %d, want clamped to 128000", got)
	}
}

// null 视为缺失，交由目录补齐。
func TestPrepareUpstreamBodyTreatsNullAsMissing(t *testing.T) {
	catalog := newTestCatalog(t, map[string]any{
		"claude-opus-5": map[string]any{"max_output_tokens": 128000},
	})
	body := []byte(`{"model":"claude-opus-5","max_output_tokens":null}`)

	prepared, err := prepareUpstreamBody(body, "anthropic", "/v1/responses", catalog)
	if err != nil {
		t.Fatalf("prepareUpstreamBody: %v", err)
	}
	got, present := maxOutputTokensOf(t, prepared.Body)
	if !present || got != 128000 {
		t.Fatalf("max_output_tokens = (%d, %v), want (128000, true)", got, present)
	}
}

// 非 Anthropic 平台不得被改写：grok/openai 自身没有这个必填约束。
func TestPrepareUpstreamBodyLeavesNonAnthropicUntouched(t *testing.T) {
	catalog := newTestCatalog(t, map[string]any{
		"grok-4.5": map[string]any{"max_output_tokens": 64000},
	})
	body := []byte(`{"model":"grok-4.5","input":"hi"}`)

	for _, platform := range []string{"grok", "openai", "gemini"} {
		prepared, err := prepareUpstreamBody(body, platform, "/v1/responses", catalog)
		if err != nil {
			t.Fatalf("prepareUpstreamBody(%s): %v", platform, err)
		}
		if _, present := maxOutputTokensOf(t, prepared.Body); present {
			t.Fatalf("platform %s must not receive an injected max_output_tokens", platform)
		}
	}
}

// 非 /v1/responses 路径不参与改写。
func TestPrepareUpstreamBodyLeavesOtherPathsUntouched(t *testing.T) {
	catalog := newTestCatalog(t, map[string]any{
		"claude-opus-5": map[string]any{"max_output_tokens": 128000},
	})
	body := []byte(`{"model":"claude-opus-5","messages":[]}`)

	prepared, err := prepareUpstreamBody(body, "anthropic", "/v1/chat/completions", catalog)
	if err != nil {
		t.Fatalf("prepareUpstreamBody: %v", err)
	}
	if _, present := maxOutputTokensOf(t, prepared.Body); present {
		t.Fatal("chat_completions path must not be rewritten")
	}
}

// 目录不可用时不得破坏请求，保持可用性优先。
func TestPrepareUpstreamBodyNilCatalogIsSafe(t *testing.T) {
	body := []byte(`{"model":"claude-opus-5","input":"hi"}`)
	prepared, err := prepareUpstreamBody(body, "anthropic", "/v1/responses", nil)
	if err != nil {
		t.Fatalf("prepareUpstreamBody: %v", err)
	}
	if _, present := maxOutputTokensOf(t, prepared.Body); present {
		t.Fatal("nil catalog must not inject a value")
	}
}
