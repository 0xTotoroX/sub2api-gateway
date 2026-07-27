package main

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 输出上限目录：Sub2API 每 10 分钟从上游价目仓库同步 model_pricing.json，
// 其中每个模型自带 max_output_tokens。此处只读该文件，不维护任何按模型
// 硬编码的表格，新模型发布后自动生效。
const (
	outputLimitPathEnv     = "GATEWAY_MODEL_PRICING_PATH"
	outputLimitFallbackEnv = "GATEWAY_ANTHROPIC_FALLBACK_MAX_OUTPUT_TOKENS"
	defaultOutputLimitPath = "/app/model-pricing/model_pricing.json"

	// 目录缺失或未收录该模型时的保守兜底值。取所有在册 Claude 模型的
	// 最小上限（claude-3-haiku 为 4096），保证任何模型都不会因为超限被拒。
	defaultAnthropicFallbackMaxOutputTokens = 4096

	outputLimitReloadInterval = 60 * time.Second
)

type outputLimitCatalog struct {
	path     string
	fallback int

	mu       sync.RWMutex
	limits   map[string]int
	modTime  time.Time
	loadedAt time.Time
	loaded   bool
}

func newOutputLimitCatalog() *outputLimitCatalog {
	path := strings.TrimSpace(os.Getenv(outputLimitPathEnv))
	if path == "" {
		path = defaultOutputLimitPath
	}
	fallback := defaultAnthropicFallbackMaxOutputTokens
	if raw := strings.TrimSpace(os.Getenv(outputLimitFallbackEnv)); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			fallback = parsed
		}
	}
	return &outputLimitCatalog{path: path, fallback: fallback}
}

// Limit 返回该模型的最大输出 token 数。目录不可用或未收录时返回兜底值。
func (c *outputLimitCatalog) Limit(model string) int {
	model = strings.TrimSpace(model)
	if model == "" {
		return c.fallback
	}
	c.refreshIfStale()

	c.mu.RLock()
	defer c.mu.RUnlock()
	if limit, ok := c.limits[strings.ToLower(model)]; ok && limit > 0 {
		return limit
	}
	return c.fallback
}

func (c *outputLimitCatalog) refreshIfStale() {
	c.mu.RLock()
	loaded := c.loaded
	loadedAt := c.loadedAt
	knownModTime := c.modTime
	c.mu.RUnlock()

	if loaded && time.Since(loadedAt) < outputLimitReloadInterval {
		return
	}

	info, err := os.Stat(c.path)
	if err != nil {
		c.mu.Lock()
		c.loaded = true
		c.loadedAt = time.Now()
		c.mu.Unlock()
		return
	}
	if loaded && info.ModTime().Equal(knownModTime) {
		c.mu.Lock()
		c.loadedAt = time.Now()
		c.mu.Unlock()
		return
	}

	limits, err := parseOutputLimits(c.path)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loaded = true
	c.loadedAt = time.Now()
	if err == nil {
		c.limits = limits
		c.modTime = info.ModTime()
	}
}

// parseOutputLimits 解析价目文件。文件是 <model> -> {..., "max_output_tokens": N}
// 的平铺映射，只取存在正整数上限的条目。
func parseOutputLimits(path string) (map[string]int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}

	limits := make(map[string]int, len(entries))
	for model, rawEntry := range entries {
		var entry struct {
			MaxOutputTokens *int `json:"max_output_tokens"`
		}
		if err := json.Unmarshal(rawEntry, &entry); err != nil {
			continue
		}
		if entry.MaxOutputTokens != nil && *entry.MaxOutputTokens > 0 {
			limits[strings.ToLower(strings.TrimSpace(model))] = *entry.MaxOutputTokens
		}
	}
	return limits, nil
}
