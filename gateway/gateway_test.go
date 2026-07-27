package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProxyRoutesExactModelAndReplacesAuthorization(t *testing.T) {
	type capturedRequest struct {
		path          string
		query         string
		authorization string
		groupID       string
		body          string
	}
	captured := make(chan capturedRequest, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"gpt-test","object":"model"},{"id":"deepseek-test","object":"model"}]}`)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read upstream body: %v", err)
			return
		}
		captured <- capturedRequest{
			path:          r.URL.Path,
			query:         r.URL.RawQuery,
			authorization: r.Header.Get("Authorization"),
			groupID:       r.Header.Get("X-Gateway-Group-ID"),
			body:          string(body),
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	gateway := newTestGateway(t, cfg, upstream.Client())
	server := httptest.NewServer(gateway.Handler())
	defer server.Close()

	tests := []struct {
		name      string
		path      string
		body      string
		wantKey   string
		wantGroup string
	}{
		{
			name:      "responses uses GPT group",
			path:      "/v1/responses?trace=1",
			body:      "{\n  \"model\": \"gpt-test\", \"input\": \"keep spacing\"\n}",
			wantKey:   "gpt-secret",
			wantGroup: "12",
		},
		{
			name:      "chat uses DeepSeek group",
			path:      "/v1/chat/completions?trace=2",
			body:      `{"model":"deepseek-test","messages":[{"role":"user","content":"hi"}]}`,
			wantKey:   "deepseek-secret",
			wantGroup: "15",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request, err := http.NewRequest(http.MethodPost, server.URL+test.path, strings.NewReader(test.body))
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
				t.Fatalf("status = %d, want 200", response.StatusCode)
			}

			got := <-captured
			if got.path != strings.Split(test.path, "?")[0] {
				t.Errorf("path = %q", got.path)
			}
			if got.query != strings.Split(test.path, "?")[1] {
				t.Errorf("query = %q", got.query)
			}
			if got.authorization != "Bearer "+test.wantKey {
				t.Errorf("authorization = %q", got.authorization)
			}
			if got.groupID != test.wantGroup {
				t.Errorf("group id = %q", got.groupID)
			}
			if got.body != test.body {
				t.Errorf("body changed:\n got: %q\nwant: %q", got.body, test.body)
			}
		})
	}
}

func TestUpstreamRedirectsAreNotFollowed(t *testing.T) {
	t.Run("model catalog 302", func(t *testing.T) {
		var redirectedCalls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/models":
				http.Redirect(w, r, "/redirect-target", http.StatusFound)
			case "/redirect-target":
				redirectedCalls.Add(1)
				_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"}]}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer upstream.Close()

		cfg := testConfig(upstream.URL)
		cfg.Groups = cfg.Groups[:1]
		gateway := newTestGateway(t, cfg, upstream.Client())
		request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		request.Header.Set("Authorization", "Bearer router-secret")
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)

		if recorder.Code != http.StatusBadGateway {
			t.Fatalf("status = %d body=%s, want 502", recorder.Code, recorder.Body.String())
		}
		if got := redirectedCalls.Load(); got != 0 {
			t.Fatalf("redirect target calls = %d, want 0", got)
		}
	})

	t.Run("proxy 307", func(t *testing.T) {
		var redirectedCalls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/models":
				_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"}]}`)
			case "/v1/responses":
				http.Redirect(w, r, "/redirect-target", http.StatusTemporaryRedirect)
			case "/redirect-target":
				redirectedCalls.Add(1)
				w.WriteHeader(http.StatusTeapot)
			default:
				http.NotFound(w, r)
			}
		}))
		defer upstream.Close()

		cfg := testConfig(upstream.URL)
		cfg.Groups = cfg.Groups[:1]
		gateway := newTestGateway(t, cfg, upstream.Client())
		request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-test"}`))
		request.Header.Set("Authorization", "Bearer router-secret")
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)

		if recorder.Code != http.StatusTemporaryRedirect {
			t.Fatalf("status = %d body=%s, want 307", recorder.Code, recorder.Body.String())
		}
		if got := redirectedCalls.Load(); got != 0 {
			t.Fatalf("redirect target calls = %d, want 0", got)
		}
	})
}

func TestProxyRejectsUnknownAndUnconfiguredModels(t *testing.T) {
	var proxyCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			key := r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			switch key {
			case "Bearer gpt-secret":
				_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"}]}`)
			default:
				http.Error(w, "bad key", http.StatusUnauthorized)
			}
			return
		}
		proxyCalls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()

	gateway := newTestGateway(t, testConfig(upstream.URL), upstream.Client())
	gateway.configMu.Lock()
	gateway.config.Groups[1].Key = ""
	gateway.configMu.Unlock()

	tests := []struct {
		model      string
		wantStatus int
	}{
		{model: "unknown", wantStatus: http.StatusNotFound},
		// deepseek group has no key, so it never discovers models and stays unroutable.
		{model: "deepseek-test", wantStatus: http.StatusNotFound},
	}
	for _, test := range tests {
		request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"`+test.model+`"}`))
		request.Header.Set("Authorization", "Bearer router-secret")
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)
		if recorder.Code != test.wantStatus {
			t.Errorf("model %q status = %d body=%s, want %d", test.model, recorder.Code, recorder.Body.String(), test.wantStatus)
		}
	}
	if got := proxyCalls.Load(); got != 0 {
		t.Fatalf("proxy upstream calls = %d, want 0", got)
	}
}

func TestProxyRejectionsExposeAndRecordDiagnostics(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"},{"id":"deepseek-test"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	gateway := newTestGateway(t, testConfig(upstream.URL), upstream.Client())
	cases := []struct {
		name   string
		body   string
		auth   string
		status int
		code   string
		phase  string
		param  string
	}{
		{name: "invalid token", body: `{"model":"gpt-test"}`, auth: "Bearer wrong", status: http.StatusUnauthorized, code: "invalid_gateway_token", phase: "authentication"},
		{name: "empty body", auth: "Bearer router-secret", status: http.StatusBadRequest, code: "request_body_empty", phase: "request_validation"},
		{name: "invalid json", body: "{", auth: "Bearer router-secret", status: http.StatusBadRequest, code: "request_body_invalid_json", phase: "request_validation"},
		{name: "missing model", body: `{}`, auth: "Bearer router-secret", status: http.StatusBadRequest, code: "model_missing", phase: "request_validation", param: "model"},
		{name: "unknown model", body: `{"model":"not-configured"}`, auth: "Bearer router-secret", status: http.StatusNotFound, code: "model_not_configured", phase: "routing", param: "model"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(test.body))
			request.Header.Set("Authorization", test.auth)
			request.Header.Set("X-Request-ID", "diag-"+strings.ReplaceAll(test.name, " ", "-"))
			recorder := httptest.NewRecorder()
			gateway.Handler().ServeHTTP(recorder, request)
			if recorder.Code != test.status {
				t.Fatalf("status = %d body=%s, want %d", recorder.Code, recorder.Body.String(), test.status)
			}
			if got := recorder.Header().Get(errorSourceHeader); got != "gateway" {
				t.Fatalf("error source = %q, want gateway", got)
			}
			if got := recorder.Header().Get(errorPhaseHeader); got != test.phase {
				t.Fatalf("error phase = %q, want %q", got, test.phase)
			}
			if got := recorder.Header().Get(errorCodeHeader); got != test.code {
				t.Fatalf("error code header = %q, want %q", got, test.code)
			}
			var response struct {
				Error struct {
					Code  string `json:"code"`
					Param string `json:"param"`
				} `json:"error"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response.Error.Code != test.code || response.Error.Param != test.param {
				t.Fatalf("error body = %#v, want code=%q param=%q", response.Error, test.code, test.param)
			}
			records := gateway.requests.list(1)
			if len(records) != 1 {
				t.Fatalf("records = %#v", records)
			}
			record := records[0]
			if record.RequestID != request.Header.Get("X-Request-ID") || record.ErrorCode != test.code || record.ErrorSource != "gateway" || record.ErrorPhase != test.phase {
				t.Fatalf("diagnostic record = %#v", record)
			}
			if test.name != "invalid token" && record.RequestBytes != int64(len(test.body)) {
				t.Fatalf("request bytes = %d, want %d", record.RequestBytes, len(test.body))
			}
		})
	}
}

func TestProxyUpstreamErrorsExposeDiagnosticsAndPreserveRequestID(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/v1/models":
				return jsonHTTPResponse(http.StatusOK, `{"data":[{"id":"gpt-test"}]}`), nil
			case "/v1/responses":
				response := jsonHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"quota"}}`)
				response.Header.Set("X-Request-ID", "different-upstream-id")
				response.Header.Set(errorSourceHeader, "untrusted")
				return response, nil
			default:
				return jsonHTTPResponse(http.StatusNotFound, `{}`), nil
			}
		}),
	}
	cfg := testConfig("http://upstream.test")
	cfg.Groups = cfg.Groups[:1]
	gateway := newTestGateway(t, cfg, client)
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-test"}`))
	request.Header.Set("Authorization", "Bearer router-secret")
	request.Header.Set("X-Request-ID", "diag-upstream-429")
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusTooManyRequests || recorder.Body.String() != `{"error":{"message":"quota"}}` {
		t.Fatalf("upstream response = status %d body %s", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("X-Request-ID") != "diag-upstream-429" || recorder.Header().Get(errorSourceHeader) != "upstream" || recorder.Header().Get(errorPhaseHeader) != "upstream_response" || recorder.Header().Get(errorCodeHeader) != "upstream_http_429" {
		t.Fatalf("diagnostic headers = %#v", recorder.Header())
	}
	record := gateway.requests.list(1)[0]
	if record.ErrorCode != "upstream_http_429" || record.ErrorSource != "upstream" || record.ErrorPhase != "upstream_response" {
		t.Fatalf("diagnostic record = %#v", record)
	}
}

func TestProxyTransportErrorsExposeDiagnostics(t *testing.T) {
	for _, test := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "connect", err: errors.New("dial failed"), status: http.StatusBadGateway, code: "upstream_connect_failed"},
		{name: "timeout", err: context.DeadlineExceeded, status: http.StatusGatewayTimeout, code: "upstream_timeout"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/v1/models" {
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"id":"gpt-test"}]}`), nil
				}
				return nil, test.err
			})}
			cfg := testConfig("http://upstream.test")
			cfg.Groups = cfg.Groups[:1]
			gateway := newTestGateway(t, cfg, client)
			request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-test"}`))
			request.Header.Set("Authorization", "Bearer router-secret")
			recorder := httptest.NewRecorder()
			gateway.Handler().ServeHTTP(recorder, request)
			if recorder.Code != test.status || recorder.Header().Get(errorSourceHeader) != "transport" || recorder.Header().Get(errorPhaseHeader) != "upstream_connect" || recorder.Header().Get(errorCodeHeader) != test.code {
				t.Fatalf("response = status %d headers %#v", recorder.Code, recorder.Header())
			}
			if record := gateway.requests.list(1)[0]; record.ErrorCode != test.code || record.ErrorSource != "transport" || record.ErrorPhase != "upstream_connect" {
				t.Fatalf("diagnostic record = %#v", record)
			}
		})
	}
}

func TestProxyRejectsOverlongModelBeforeRouting(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()

	gateway := newTestGateway(t, testConfig(upstream.URL), upstream.Client())
	body, err := json.Marshal(map[string]string{"model": strings.Repeat("m", maxModelIDBytes+1)})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer router-secret")
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s, want 400", recorder.Code, recorder.Body.String())
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("upstream calls = %d, want 0", got)
	}
}

func TestProxyTimingIncludesRequestBodyRead(t *testing.T) {
	const delay = 50 * time.Millisecond
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/v1/models":
				return jsonHTTPResponse(http.StatusOK, `{"data":[{"id":"gpt-test"}]}`), nil
			case "/v1/responses":
				return jsonHTTPResponse(http.StatusOK, `{"ok":true}`), nil
			default:
				return jsonHTTPResponse(http.StatusNotFound, `{}`), nil
			}
		}),
	}

	cfg := testConfig("http://upstream.test")
	cfg.Groups = cfg.Groups[:1]
	gateway := newTestGateway(t, cfg, client)
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", &delayedReader{
		delay:  delay,
		reader: strings.NewReader(`{"model":"gpt-test"}`),
	})
	request.Header.Set("Authorization", "Bearer router-secret")
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	records := gateway.requests.list(1)
	if len(records) != 1 || records[0].TTFBMillis == nil {
		t.Fatalf("request records = %#v", records)
	}
	minimumMillis := (delay / 2).Milliseconds()
	if *records[0].TTFBMillis < minimumMillis || records[0].TotalMillis < minimumMillis {
		t.Fatalf("timings excluded delayed body read: %#v", records[0])
	}
}

func TestProxyForwardsOnlyRequiredRequestHeaders(t *testing.T) {
	type capturedRequest struct {
		host          string
		authorization string
		groupID       string
		headers       http.Header
	}
	captured := make(chan capturedRequest, 1)
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/v1/models":
				return jsonHTTPResponse(http.StatusOK, `{"object":"list","data":[{"id":"gpt-test","object":"model"}]}`), nil
			case "/v1/responses":
				captured <- capturedRequest{
					host:          r.Host,
					authorization: r.Header.Get("Authorization"),
					groupID:       r.Header.Get("X-Gateway-Group-ID"),
					headers:       r.Header.Clone(),
				}
				return jsonHTTPResponse(http.StatusOK, `{"ok":true}`), nil
			default:
				return jsonHTTPResponse(http.StatusNotFound, `{"error":"not found"}`), nil
			}
		}),
	}

	cfg := testConfig("http://upstream.test")
	gateway := newTestGateway(t, cfg, client)
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-test","stream":true}`))
	request.Host = "client.example"
	request.Header.Set("Authorization", "Bearer router-secret")
	request.Header.Set("Accept", "text/event-stream")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "idem-123")
	request.Header.Set("OpenAI-Beta", "responses=v1")
	request.Header.Set("User-Agent", "gateway-test")
	request.Header.Set("X-Request-ID", "req-123")
	request.Header.Set("Cookie", "session=secret")
	request.Header.Set("X-Api-Key", "client-secret")
	request.Header.Set("Proxy-Authorization", "Basic abc123")
	request.Header.Set("X-Auth-Token", "token-secret")
	request.Header.Set("X-Custom", "drop-me")
	request.Header.Set("Accept-Encoding", "br")

	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}

	got := <-captured
	if got.host != "upstream.test" {
		t.Fatalf("upstream host = %q, want %q", got.host, "upstream.test")
	}
	if got.authorization != "Bearer gpt-secret" {
		t.Fatalf("authorization = %q", got.authorization)
	}
	if got.groupID != "12" {
		t.Fatalf("group id = %q", got.groupID)
	}
	for name, want := range map[string]string{
		"Accept":          "text/event-stream",
		"Content-Type":    "application/json",
		"Idempotency-Key": "idem-123",
		"Openai-Beta":     "responses=v1",
		"User-Agent":      "gateway-test",
		"X-Request-Id":    "req-123",
	} {
		if got.headers.Get(name) != want {
			t.Fatalf("%s = %q, want %q", name, got.headers.Get(name), want)
		}
	}
	for _, blocked := range []string{
		"Cookie",
		"X-Api-Key",
		"Proxy-Authorization",
		"X-Auth-Token",
		"X-Custom",
		"Accept-Encoding",
	} {
		if value := got.headers.Get(blocked); value != "" {
			t.Fatalf("blocked header %s leaked upstream: %q", blocked, value)
		}
	}
}

func TestBusinessEndpointsRequireRouterToken(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	gateway := newTestGateway(t, testConfig(upstream.URL), upstream.Client())
	for _, request := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/v1/models", nil),
		httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-test"}`)),
	} {
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status = %d, want 401", request.Method, request.URL.Path, recorder.Code)
		}
	}
}

func TestModelsPublishesDiscoveredUpstreamModelsAndCaches(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Authorization")
		mu.Lock()
		calls[key]++
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch key {
		case "Bearer gpt-secret":
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"gpt-test","object":"model"},{"id":"not-allowed","object":"model"}]}`)
		case "Bearer deepseek-secret":
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"deepseek-test","object":"model"},{"id":"other","object":"model"}]}`)
		default:
			http.Error(w, "wrong key", http.StatusUnauthorized)
		}
	}))
	defer upstream.Close()

	gateway := newTestGateway(t, testConfig(upstream.URL), upstream.Client())
	for iteration := 0; iteration < 2; iteration++ {
		request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		request.Header.Set("Authorization", "Bearer router-secret")
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("iteration %d status = %d, body=%s", iteration, recorder.Code, recorder.Body.String())
		}
		var response modelListResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(response.Data))
		for _, model := range response.Data {
			got = append(got, model.ID)
		}
		want := []string{"deepseek-test", "gpt-test", "not-allowed", "other"}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("models = %v, want %v", got, want)
		}
	}

	// Direct inference should also accept discovered non-seed models.
	proxy := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"not-allowed"}`))
	proxy.Header.Set("Authorization", "Bearer router-secret")
	proxyRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(proxyRecorder, proxy)
	if proxyRecorder.Code != http.StatusOK {
		t.Fatalf("discovered model proxy status=%d body=%s", proxyRecorder.Code, proxyRecorder.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if calls["Bearer gpt-secret"] < 1 || calls["Bearer deepseek-secret"] < 1 {
		t.Fatalf("model fetch calls = %#v, want at least one per group", calls)
	}
}

func TestEmptySuccessfulModelCatalogIsUnavailable(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[]}`)
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	cfg.Groups = cfg.Groups[:1]
	gateway := newTestGateway(t, cfg, upstream.Client())

	modelsRequest := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	modelsRequest.Header.Set("Authorization", "Bearer router-secret")
	modelsRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(modelsRecorder, modelsRequest)
	if modelsRecorder.Code != http.StatusBadGateway {
		t.Fatalf("models status = %d body=%s, want 502", modelsRecorder.Code, modelsRecorder.Body.String())
	}

	healthRequest := httptest.NewRequest(http.MethodGet, "/health", nil)
	healthRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(healthRecorder, healthRequest)
	if healthRecorder.Code != http.StatusOK {
		t.Fatalf("health status = %d body=%s", healthRecorder.Code, healthRecorder.Body.String())
	}
	var health struct {
		Status     string `json:"status"`
		Ready      bool   `json:"ready"`
		ModelCache struct {
			ModelCount int `json:"model_count"`
		} `json:"model_cache"`
		Groups []struct {
			Available bool `json:"available"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(healthRecorder.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if health.Ready || health.Status != "degraded" || health.ModelCache.ModelCount != 0 {
		t.Fatalf("health = %#v", health)
	}
	if len(health.Groups) != 1 || health.Groups[0].Available {
		t.Fatalf("group health = %#v", health.Groups)
	}
}

func TestRefreshSeparatesDirectoryFetchAndAvailability(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.Header.Get("Authorization") {
			case "Bearer gpt-secret":
				return jsonHTTPResponse(http.StatusOK, `{"data":[{"id":"gpt-test"}]}`), nil
			case "Bearer deepseek-secret":
				return jsonHTTPResponse(http.StatusOK, `{"data":[]}`), nil
			default:
				return jsonHTTPResponse(http.StatusUnauthorized, `{}`), nil
			}
		}),
	}
	gateway := newTestGateway(t, testConfig("http://upstream.test"), client)
	request := httptest.NewRequest(http.MethodPost, "/admin/refresh", nil)
	request.Header.Set("Authorization", "Bearer router-secret")
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	var response refreshResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Status != "partial" || len(response.Groups) != 2 {
		t.Fatalf("refresh response = %#v", response)
	}
	groups := make(map[int]refreshGroupState, len(response.Groups))
	for _, group := range response.Groups {
		groups[group.ID] = group
	}
	if group := groups[12]; !group.Healthy || !group.DirectoryFetchOK || !group.Available || group.Count != 1 {
		t.Fatalf("available group = %#v", group)
	}
	if group := groups[15]; group.Healthy || !group.DirectoryFetchOK || group.Available || group.Count != 0 {
		t.Fatalf("empty group = %#v", group)
	}
}

func TestAdminRefreshRequiresTokenAndInvalidatesCache(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"gpt-test","object":"model"}]}`)
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	cfg.Groups = cfg.Groups[:1]
	gateway := newTestGateway(t, cfg, upstream.Client())

	getModels := func() {
		request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		request.Header.Set("Authorization", "Bearer router-secret")
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("models status = %d", recorder.Code)
		}
	}
	getModels()
	if got := calls.Load(); got != 1 {
		t.Fatalf("initial calls = %d", got)
	}

	unauthorized := httptest.NewRequest(http.MethodPost, "/admin/refresh", nil)
	unauthorized.Header.Set("Authorization", "Bearer wrong")
	unauthorizedRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(unauthorizedRecorder, unauthorized)
	if unauthorizedRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d", unauthorizedRecorder.Code)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("unauthorized refresh contacted upstream: calls=%d", got)
	}

	authorized := httptest.NewRequest(http.MethodPost, "/admin/refresh", nil)
	authorized.Header.Set("Authorization", "Bearer router-secret")
	authorizedRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(authorizedRecorder, authorized)
	if authorizedRecorder.Code != http.StatusOK {
		t.Fatalf("authorized status = %d body=%s", authorizedRecorder.Code, authorizedRecorder.Body.String())
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("authorized refresh calls = %d, want 2 total", got)
	}
	getModels()
	if got := calls.Load(); got != 2 {
		t.Fatalf("post-refresh cache miss: calls=%d", got)
	}
}

func TestAdminRefreshRetainsLastSuccessfulGroupWithinRetentionWindow(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/v1/models" {
				return jsonHTTPResponse(http.StatusNotFound, `{"error":"not found"}`), nil
			}
			if calls.Add(1) == 1 {
				return jsonHTTPResponse(http.StatusOK, `{"object":"list","data":[{"id":"gpt-test","object":"model"}]}`), nil
			}
			return jsonHTTPResponse(http.StatusBadGateway, `{"error":{"message":"upstream down"}}`), nil
		}),
	}

	cfg := testConfig("http://upstream.test")
	cfg.Groups = cfg.Groups[:1]
	gateway := newTestGateway(t, cfg, client)

	getModels := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		request.Header.Set("Authorization", "Bearer router-secret")
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)
		return recorder
	}

	initial := getModels()
	if initial.Code != http.StatusOK || !strings.Contains(initial.Body.String(), "gpt-test") {
		t.Fatalf("initial models status=%d body=%s", initial.Code, initial.Body.String())
	}

	refresh := httptest.NewRequest(http.MethodPost, "/admin/refresh", nil)
	refresh.Header.Set("Authorization", "Bearer router-secret")
	refreshRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(refreshRecorder, refresh)
	if refreshRecorder.Code != http.StatusOK {
		t.Fatalf("refresh status=%d body=%s", refreshRecorder.Code, refreshRecorder.Body.String())
	}
	if !strings.Contains(refreshRecorder.Body.String(), `"status":"partial"`) {
		t.Fatalf("refresh body missing partial status: %s", refreshRecorder.Body.String())
	}

	retained := getModels()
	if retained.Code != http.StatusOK || !strings.Contains(retained.Body.String(), "gpt-test") {
		t.Fatalf("retained models status=%d body=%s", retained.Code, retained.Body.String())
	}
}

func TestSSEIsFlushedAndPreserved(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"gpt-test","object":"model"}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = io.WriteString(w, "event: first\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"one\"}\n\n")
		flusher.Flush()
		time.Sleep(5 * time.Millisecond)
		_, _ = io.WriteString(w, "event: second\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"two\"}\n\n")
		flusher.Flush()
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	gateway := newTestGateway(t, cfg, upstream.Client())
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-test","stream":true}`))
	request.Header.Set("Authorization", "Bearer router-secret")
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	if !recorder.Flushed {
		t.Fatal("SSE response was not flushed")
	}
	want := "event: first\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"one\"}\n\nevent: second\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"two\"}\n\n"
	if recorder.Body.String() != want {
		t.Fatalf("body = %q, want %q", recorder.Body.String(), want)
	}
}

func TestSSEMetricsTrackFirstByteAndVisibleText(t *testing.T) {
	var body bytes.Buffer
	body.WriteString("event: message\r\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\r\n\r\n")
	recorder := httptest.NewRecorder()
	metrics, copied, err := copyResponse(recorder, bytes.NewReader(body.Bytes()), true, time.Now().Add(-20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if copied != int64(body.Len()) {
		t.Fatalf("copied = %d, want %d", copied, body.Len())
	}
	if metrics.TTFB < 0 || metrics.TTFT < 0 {
		t.Fatalf("metrics = %#v, want both timings", metrics)
	}
}

func TestProxyClassifiesSSECopyErrorsAroundTerminalEvent(t *testing.T) {
	tests := []struct {
		name          string
		payload       string
		wantErrorCode string
	}{
		{
			name: "cancel after response completed",
			payload: "data: {\"type\":\"response.output_text.delta\",\"delta\":\"done\"}\n\n" +
				"event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n",
		},
		{
			name: "cancel after done marker",
			payload: "data: {\"choices\":[{\"delta\":{\"content\":\"done\"}}]}\n\n" +
				"data: [DONE]\n\n",
		},
		{
			name:          "cancel before terminal event",
			payload:       "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n",
			wantErrorCode: "response_copy_failed",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					switch r.URL.Path {
					case "/v1/models":
						return jsonHTTPResponse(http.StatusOK, `{"data":[{"id":"gpt-test"}]}`), nil
					case "/v1/responses":
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
							Body:       &dataThenErrorReadCloser{data: []byte(test.payload), err: context.Canceled},
							Request:    r,
						}, nil
					default:
						return jsonHTTPResponse(http.StatusNotFound, `{}`), nil
					}
				}),
			}
			cfg := testConfig("http://upstream.test")
			cfg.Groups = cfg.Groups[:1]
			gateway := newTestGateway(t, cfg, client)
			request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-test","stream":true}`))
			request.Header.Set("Authorization", "Bearer router-secret")
			recorder := httptest.NewRecorder()
			gateway.Handler().ServeHTTP(recorder, request)

			records := gateway.requests.list(1)
			if len(records) != 1 || records[0].ErrorCode != test.wantErrorCode {
				t.Fatalf("request records = %#v, want error_code %q", records, test.wantErrorCode)
			}
			if test.wantErrorCode == "response_copy_failed" && (records[0].ErrorSource != "transport" || records[0].ErrorPhase != "response_stream") {
				t.Fatalf("copy error diagnostics = %#v", records[0])
			}
		})
	}
}

func TestCompletedSSEClientCancellationCountsAsSuccess(t *testing.T) {
	upstreamDone := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"}]}`)
			return
		}
		defer close(upstreamDone)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"done\"}\n\n")
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n")
		flusher.Flush()
		<-r.Context().Done()
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	cfg.Groups = cfg.Groups[:1]
	gateway := newTestGateway(t, cfg, upstream.Client())
	server := httptest.NewServer(gateway.Handler())
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/responses", strings.NewReader(`{"model":"gpt-test","stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer router-secret")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(response.Body)
	sawTerminal := false
	for {
		line, readErr := reader.ReadString('\n')
		if strings.Contains(line, "response.completed") {
			sawTerminal = true
		}
		if sawTerminal && strings.TrimSpace(line) == "" {
			break
		}
		if readErr != nil {
			t.Fatalf("read stream before terminal event: %v", readErr)
		}
	}
	cancel()
	_ = response.Body.Close()

	select {
	case <-upstreamDone:
	case <-time.After(time.Second):
		t.Fatal("upstream request did not observe client cancellation")
	}
	deadline := time.Now().Add(time.Second)
	for {
		records := gateway.requests.list(1)
		if len(records) == 1 {
			if records[0].ErrorCode != "" || records[0].Status != http.StatusOK {
				t.Fatalf("completed canceled stream record = %#v", records[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("gateway did not record completed canceled stream")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEventHasVisibleTextCountsOnlyVisibleAssistantText(t *testing.T) {
	tests := []struct {
		name  string
		event map[string]any
		want  bool
	}{
		{
			name:  "responses output text",
			event: map[string]any{"type": "response.output_text.delta", "delta": "hello"},
			want:  true,
		},
		{
			name:  "responses whitespace",
			event: map[string]any{"type": "response.output_text.delta", "delta": " \n\t "},
			want:  false,
		},
		{
			name:  "typed tool arguments",
			event: map[string]any{"type": "response.function_call_arguments.delta", "delta": `{"query":"hello"}`},
			want:  false,
		},
		{
			name:  "typed reasoning",
			event: map[string]any{"type": "response.reasoning_summary_text.delta", "delta": "thinking"},
			want:  false,
		},
		{
			name: "chat content",
			event: map[string]any{
				"choices": []any{map[string]any{"delta": map[string]any{"content": "hello"}}},
			},
			want: true,
		},
		{
			name: "chat whitespace",
			event: map[string]any{
				"choices": []any{map[string]any{"delta": map[string]any{"content": " \n\t "}}},
			},
			want: false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := eventHasVisibleText(test.event); got != test.want {
				t.Fatalf("eventHasVisibleText(%#v) = %t, want %t", test.event, got, test.want)
			}
		})
	}
}

func TestSSEParserDisablesAfterOversizedFrame(t *testing.T) {
	parser := sseParser{}
	if parser.consume(bytes.Repeat([]byte("x"), maxSSEFrameBytes+1)) {
		t.Fatal("oversized incomplete frame reported visible text")
	}
	if !parser.disabled || len(parser.buffer) != 0 {
		t.Fatalf("parser after overflow = %#v", parser)
	}
	visibleFrame := []byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")
	if parser.consume(visibleFrame) || parser.finish() {
		t.Fatal("disabled parser resumed TTFT detection")
	}
}

func TestSSEParserTracksTerminalFrames(t *testing.T) {
	for _, frame := range []string{
		"event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n",
		"data: [DONE]\n\n",
	} {
		parser := sseParser{}
		if parser.consume([]byte(frame)) {
			t.Fatalf("terminal frame reported visible text: %q", frame)
		}
		if !parser.completed {
			t.Fatalf("terminal frame was not tracked: %q", frame)
		}
	}
}

func TestHealthDoesNotExposeSecrets(t *testing.T) {
	cfg := testConfig("http://user:password@example.test:8080?token=query-secret")
	gateway := newTestGateway(t, cfg, nil)
	request := httptest.NewRequest(http.MethodGet, "/health", nil)
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := recorder.Body.String()
	for _, secret := range []string{"gpt-secret", "deepseek-secret", "router-secret", "password", "query-secret"} {
		if strings.Contains(body, secret) {
			t.Fatalf("health response exposed %q: %s", secret, body)
		}
	}
	if !strings.Contains(body, `"key_configured":true`) {
		t.Fatalf("health response omitted redacted key status: %s", body)
	}
}

func TestHealthDoesNotWaitForModelRefresh(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"gpt-test","object":"model"}]}`)
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	cfg.Groups = cfg.Groups[:1]
	gateway := newTestGateway(t, cfg, upstream.Client())

	modelsDone := make(chan struct{})
	go func() {
		defer close(modelsDone)
		request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		request.Header.Set("Authorization", "Bearer router-secret")
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)
	}()
	<-started

	healthDone := make(chan int, 1)
	go func() {
		request := httptest.NewRequest(http.MethodGet, "/health", nil)
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)
		healthDone <- recorder.Code
	}()
	select {
	case status := <-healthDone:
		if status != http.StatusOK {
			t.Fatalf("health status = %d", status)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("health blocked behind model refresh")
	}

	close(release)
	<-modelsDone
}

func TestConfigFileAndEnvironmentOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "router.json")
	content := `{
		"listen_addr": ":4100",
		"upstream_url": "http://127.0.0.1:9999",
		"router_token_env": "TEST_ROUTER_TOKEN",
		"model_cache_ttl_seconds": 60,
		"model_fetch_timeout_seconds": 3,
		"max_body_bytes": 1024,
		"groups": [{
			"id": 12,
			"name": "gpt",
			"platform": "openai",
			"key_env": "TEST_GROUP_KEY",
			"models": ["gpt-test"]
		}]
	}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_ROUTER_TOKEN", "router-from-env")
	t.Setenv("TEST_GROUP_KEY", "key-from-env")
	t.Setenv(defaultListenAddrEnv, ":4200")
	if err := applyEnvironment(&cfg); err != nil {
		t.Fatal(err)
	}
	if err := validateConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != ":4200" || cfg.RouterToken != "router-from-env" || cfg.Groups[0].Key != "key-from-env" {
		t.Fatalf("environment overrides not applied: %#v", cfg)
	}
}

func TestDefaultConfigUsesLoopbackListener(t *testing.T) {
	if got := DefaultConfig().ListenAddr; got != "127.0.0.1:4000" {
		t.Fatalf("default listen address = %q, want loopback", got)
	}
	if got := DefaultConfig().MaxBodyBytes; got != 0 {
		t.Fatalf("default max body bytes = %d, want unlimited", got)
	}
}

func TestReadBodySupportsUnlimitedAndBoundedModes(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 2048)
	got, err := readBody(bytes.NewReader(body), 0)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatal("unlimited body changed")
	}
	if _, err := readBody(bytes.NewReader(body), 1024); err != errBodyTooLarge {
		t.Fatalf("bounded read error = %v, want %v", err, errBodyTooLarge)
	}
}

func TestValidateConfigRejectsDuplicateModelsAndAllowsPendingKeys(t *testing.T) {
	unlimited := testConfig("http://127.0.0.1:8080")
	unlimited.MaxBodyBytes = 0
	if err := validateConfig(unlimited); err != nil {
		t.Fatalf("unlimited body validation error = %v", err)
	}

	negativeLimit := testConfig("http://127.0.0.1:8080")
	negativeLimit.MaxBodyBytes = -1
	if err := validateConfig(negativeLimit); err == nil || !strings.Contains(err.Error(), "non-negative") {
		t.Fatalf("negative body limit validation error = %v", err)
	}

	duplicate := testConfig("http://127.0.0.1:8080")
	duplicate.Groups[1].Models = []string{"gpt-test"}
	if err := validateConfig(duplicate); err == nil || !strings.Contains(err.Error(), "assigned") {
		t.Fatalf("duplicate model validation error = %v", err)
	}

	missingKey := testConfig("http://127.0.0.1:8080")
	missingKey.Groups[0].Key = ""
	if err := validateConfig(missingKey); err != nil {
		t.Fatalf("pending key validation error = %v", err)
	}

	missingKeyEnv := testConfig("http://127.0.0.1:8080")
	missingKeyEnv.Groups[0].KeyEnv = ""
	if err := validateConfig(missingKeyEnv); err == nil || !strings.Contains(err.Error(), "key_env") {
		t.Fatalf("missing key env validation error = %v", err)
	}

	overlongModel := testConfig("http://127.0.0.1:8080")
	overlongModel.Groups[0].Models = []string{strings.Repeat("m", maxModelIDBytes+1)}
	if err := validateConfig(overlongModel); err == nil || !strings.Contains(err.Error(), "must not exceed") {
		t.Fatalf("overlong model validation error = %v", err)
	}
}

func TestModelRefreshRetainsLastSuccessfulGroupForRetentionWindow(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"}]}`)
			return
		}
		http.Error(w, "upstream down", http.StatusBadGateway)
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	cfg.Groups = cfg.Groups[:1]
	cfg.ModelCacheTTLSeconds = 1
	cfg.ModelCacheRetentionSeconds = 60
	gateway := newTestGateway(t, cfg, upstream.Client())

	models, _, err := gateway.models(t.Context(), true)
	if err != nil || len(models) != 1 {
		t.Fatalf("initial refresh models=%v err=%v", models, err)
	}
	models, cache, err := gateway.models(t.Context(), true)
	if err != nil || len(models) != 1 || !cache.GroupStates[12].Available {
		t.Fatalf("retained refresh models=%v cache=%#v err=%v", models, cache, err)
	}

	gateway.cacheMu.Lock()
	gateway.cache.GroupModels[12] = cachedGroupModels{
		Models:        gateway.cache.GroupModels[12].Models,
		LastSuccessAt: time.Now().Add(-2 * time.Minute),
	}
	gateway.cacheMu.Unlock()
	_, _, err = gateway.models(t.Context(), true)
	if err == nil {
		t.Fatal("expired cache refresh unexpectedly succeeded")
	}
}

func testConfig(upstreamURL string) Config {
	return Config{
		ListenAddr:                 ":0",
		UpstreamURL:                upstreamURL,
		RouterToken:                "router-secret",
		RouterTokenEnv:             "TEST_ROUTER_TOKEN",
		ModelCacheTTLSeconds:       60,
		ModelFetchTimeoutSeconds:   2,
		ModelCacheRetentionSeconds: 24 * 60 * 60,
		MaxBodyBytes:               1 << 20,
		Groups: []GroupConfig{
			{
				ID:       12,
				Name:     "gpt",
				Platform: "openai",
				KeyEnv:   "TEST_GPT_KEY",
				Key:      "gpt-secret",
				Models:   []string{"gpt-test"},
			},
			{
				ID:       15,
				Name:     "deepseek",
				Platform: "openai",
				KeyEnv:   "TEST_DEEPSEEK_KEY",
				Key:      "deepseek-secret",
				Models:   []string{"deepseek-test"},
			},
		},
	}
}

func newTestGateway(t *testing.T, cfg Config, client *http.Client) *Gateway {
	t.Helper()
	options := []Option{
		WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	}
	if client != nil {
		options = append(options, WithHTTPClient(client))
	}
	gateway, err := NewGateway(cfg, options...)
	if err != nil {
		t.Fatal(err)
	}
	return gateway
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type delayedReader struct {
	delay  time.Duration
	reader io.Reader
	once   sync.Once
}

func (r *delayedReader) Read(buffer []byte) (int, error) {
	r.once.Do(func() {
		time.Sleep(r.delay)
	})
	return r.reader.Read(buffer)
}

type dataThenErrorReadCloser struct {
	data []byte
	err  error
}

func (r *dataThenErrorReadCloser) Read(buffer []byte) (int, error) {
	if len(r.data) > 0 {
		count := copy(buffer, r.data)
		r.data = r.data[count:]
		return count, nil
	}
	if r.err != nil {
		err := r.err
		r.err = nil
		return 0, err
	}
	return 0, io.EOF
}

func (r *dataThenErrorReadCloser) Close() error {
	return nil
}

func jsonHTTPResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    &http.Request{URL: &url.URL{Scheme: "http", Host: "upstream.test"}},
	}
}

func TestParseModelDoesNotNormalizeWhitespace(t *testing.T) {
	model, err := parseModel(bytes.TrimSpace([]byte(`{"model":" gpt-test "}`)))
	if err != nil {
		t.Fatal(err)
	}
	if model != " gpt-test " {
		t.Fatalf("model = %q", model)
	}
}
