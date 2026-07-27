package main

import (
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const defaultRequestHistoryLimit = 200

type requestRecord struct {
	At           time.Time `json:"at"`
	RequestID    string    `json:"request_id"`
	Endpoint     string    `json:"endpoint"`
	Model        string    `json:"model"`
	GroupID      int       `json:"group_id"`
	GroupName    string    `json:"group_name"`
	Platform     string    `json:"platform"`
	Status       int       `json:"status"`
	Stream       bool      `json:"stream"`
	RequestBytes int64     `json:"request_bytes,omitempty"`
	TTFBMillis   *int64    `json:"ttfb_ms"`
	TTFTMillis   *int64    `json:"ttft_ms"`
	TotalMillis  int64     `json:"total_ms"`
	ErrorCode    string    `json:"error_code,omitempty"`
	ErrorSource  string    `json:"error_source,omitempty"`
	ErrorPhase   string    `json:"error_phase,omitempty"`
}

type requestTrafficSummary struct {
	SampleSize   int       `json:"sample_size"`
	SuccessCount int       `json:"success_count"`
	ErrorCount   int       `json:"error_count"`
	StartedAt    time.Time `json:"started_at"`
}

type requestStore struct {
	mu        sync.RWMutex
	capacity  int
	startedAt time.Time
	records   []requestRecord
}

func newRequestStore(capacity int) *requestStore {
	if capacity <= 0 {
		capacity = defaultRequestHistoryLimit
	}
	return &requestStore{
		capacity:  capacity,
		startedAt: time.Now().UTC(),
		records:   make([]requestRecord, 0, capacity),
	}
}

func (s *requestStore) add(record requestRecord) {
	if s == nil {
		return
	}
	record.At = record.At.UTC()
	record.Model = truncateUTF8(record.Model, maxModelIDBytes)
	if record.ErrorCode != "" && (record.ErrorSource == "" || record.ErrorPhase == "") {
		record.ErrorSource, record.ErrorPhase = requestErrorLocation(record.ErrorCode)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.records) == s.capacity {
		copy(s.records, s.records[1:])
		s.records[len(s.records)-1] = record
		return
	}
	s.records = append(s.records, record)
}

func (s *requestStore) list(limit int) []requestRecord {
	if s == nil {
		return []requestRecord{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > len(s.records) {
		limit = len(s.records)
	}
	result := make([]requestRecord, 0, limit)
	for index := len(s.records) - 1; index >= len(s.records)-limit; index-- {
		result = append(result, s.records[index])
	}
	return result
}

func (s *requestStore) summary() requestTrafficSummary {
	if s == nil {
		return requestTrafficSummary{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	summary := requestTrafficSummary{
		SampleSize: len(s.records),
		StartedAt:  s.startedAt,
	}
	for _, record := range s.records {
		if record.Status >= http.StatusOK && record.Status < http.StatusMultipleChoices && record.ErrorCode == "" {
			summary.SuccessCount++
		} else {
			summary.ErrorCount++
		}
	}
	return summary
}

func truncateUTF8(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	for maxBytes > 0 && !utf8.RuneStart(value[maxBytes]) {
		maxBytes--
	}
	return value[:maxBytes]
}

func (s *requestStore) latestByModel() map[string]requestRecord {
	result := make(map[string]requestRecord)
	if s == nil {
		return result
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, record := range s.records {
		if record.Model != "" {
			result[record.Model] = record
		}
	}
	return result
}

func (s *requestStore) latestByGroup() map[int]requestRecord {
	result := make(map[int]requestRecord)
	if s == nil {
		return result
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, record := range s.records {
		if record.GroupID > 0 {
			result[record.GroupID] = record
		}
	}
	return result
}

func (g *Gateway) recordRequest(
	r *http.Request,
	group GroupConfig,
	model string,
	requestBytes int64,
	status int,
	stream bool,
	metrics responseMetrics,
	total time.Duration,
	errorCode string,
) {
	if g == nil || g.requests == nil {
		return
	}
	g.requests.add(requestRecord{
		At:           time.Now(),
		RequestID:    strings.TrimSpace(r.Header.Get("X-Request-ID")),
		Endpoint:     adminEndpointName(r.URL.Path),
		Model:        model,
		GroupID:      group.ID,
		GroupName:    group.DisplayName,
		Platform:     group.Platform,
		Status:       status,
		Stream:       stream,
		RequestBytes: requestBytes,
		TTFBMillis:   durationMillisPointer(metrics.TTFB),
		TTFTMillis:   durationMillisPointer(metrics.TTFT),
		TotalMillis:  durationMillis(total),
		ErrorCode:    errorCode,
	})
}

func requestErrorLocation(code string) (source, phase string) {
	switch code {
	case "invalid_gateway_token", "invalid_admin_token":
		return "gateway", "authentication"
	case "request_body_too_large", "request_body_read_failed":
		return "gateway", "request_body"
	case "request_body_empty", "request_body_invalid_json", "model_missing", "model_invalid", "model_too_long":
		return "gateway", "request_validation"
	case "model_not_configured", "group_disabled", "model_disabled", "group_key_missing":
		return "gateway", "routing"
	case "request_filter_failed":
		return "gateway", "compatibility_filter"
	case "catalog_unavailable", "model_not_in_catalog":
		return "gateway", "catalog"
	case "invalid_upstream_url":
		return "gateway", "upstream_config"
	case "build_upstream_request_failed":
		return "gateway", "upstream_request"
	case "upstream_connect_failed", "upstream_timeout":
		return "transport", "upstream_connect"
	case "response_copy_failed":
		return "transport", "response_stream"
	}
	if strings.HasPrefix(code, "upstream_http_") {
		return "upstream", "upstream_response"
	}
	if code != "" {
		return "gateway", "proxy"
	}
	return "", ""
}

func durationMillisPointer(value time.Duration) *int64 {
	if value < 0 {
		return nil
	}
	milliseconds := value.Milliseconds()
	return &milliseconds
}
