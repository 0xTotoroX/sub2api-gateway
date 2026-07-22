package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAdminOverviewSeparatesCatalogAndTrafficState(t *testing.T) {
	gateway := newTestGateway(t, testConfig("http://upstream.test"), nil)
	now := time.Now()
	gateway.cacheMu.Lock()
	gateway.cache = modelCache{
		Models:      []Model{{ID: "gpt-test"}, {ID: "deepseek-test"}},
		RefreshedAt: now.Add(-time.Minute),
		ExpiresAt:   now.Add(time.Minute),
		GroupStates: map[int]modelGroupState{
			12: {
				Count:         1,
				LastAttemptAt: now.Add(-time.Minute),
				LastSuccessAt: now.Add(-time.Minute),
				Available:     true,
			},
			15: {
				Count:         1,
				Error:         "upstream_timeout",
				LastAttemptAt: now.Add(-time.Minute),
				LastSuccessAt: now.Add(-time.Hour),
				Available:     true,
			},
		},
		GroupModels: map[int]cachedGroupModels{
			12: {Models: []Model{{ID: "gpt-test"}}, LastSuccessAt: now.Add(-time.Minute)},
			15: {Models: []Model{{ID: "deepseek-test"}}, LastSuccessAt: now.Add(-time.Hour)},
		},
	}
	gateway.cacheMu.Unlock()
	gateway.requests.add(requestRecord{
		At:          now.Add(-time.Second),
		RequestID:   "req-overview",
		Endpoint:    "responses",
		Model:       "gpt-test",
		GroupID:     12,
		GroupName:   "gpt",
		Platform:    "openai",
		Status:      http.StatusOK,
		TotalMillis: 1250,
	})

	request := httptest.NewRequest(http.MethodGet, "/admin/api/overview", nil)
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	var response adminOverviewResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Gateway.Status != "degraded" || response.Catalog.State != "partial" {
		t.Fatalf("gateway=%#v catalog=%#v", response.Gateway, response.Catalog)
	}
	if len(response.Groups) != 2 || response.Groups[0].CatalogState != "fresh" || response.Groups[1].CatalogState != "retained" {
		t.Fatalf("groups = %#v", response.Groups)
	}
	if response.Groups[1].DirectoryFetchOK || !response.Groups[1].CachedAvailable || !response.Groups[1].RetainedAfterError {
		t.Fatalf("retained group semantics = %#v", response.Groups[1])
	}
	if response.Traffic.SampleSize != 1 || response.Traffic.SuccessCount != 1 {
		t.Fatalf("traffic = %#v", response.Traffic)
	}
	body := recorder.Body.String()
	for _, secret := range []string{"router-secret", "gpt-secret", "deepseek-secret"} {
		if strings.Contains(body, secret) {
			t.Fatalf("overview exposed secret %q", secret)
		}
	}
}

func TestAdminResolveUsesExactModelAndSameOrigin(t *testing.T) {
	gateway := newTestGateway(t, testConfig("http://upstream.test"), nil)
	now := time.Now()
	gateway.cacheMu.Lock()
	gateway.cache = modelCache{
		Models:      []Model{{ID: "gpt-test"}},
		RefreshedAt: now,
		ExpiresAt:   now.Add(time.Minute),
		GroupStates: map[int]modelGroupState{
			12: {Count: 1, LastAttemptAt: now, LastSuccessAt: now, Available: true},
		},
		GroupModels: map[int]cachedGroupModels{
			12: {Models: []Model{{ID: "gpt-test"}}, LastSuccessAt: now},
		},
	}
	gateway.cacheMu.Unlock()

	post := func(body string, authorizedOrigin bool) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/admin/api/resolve", strings.NewReader(body))
		request.Host = "127.0.0.1:4000"
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Gateway-Admin", "dashboard")
		if authorizedOrigin {
			request.Header.Set("Origin", "http://127.0.0.1:4000")
		}
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)
		return recorder
	}

	if response := post(`{"model":"gpt-test","endpoint":"responses"}`, false); response.Code != http.StatusForbidden {
		t.Fatalf("missing origin status = %d", response.Code)
	}
	response := post(`{"model":"gpt-test","endpoint":"responses"}`, true)
	if response.Code != http.StatusOK {
		t.Fatalf("matched status = %d body=%s", response.Code, response.Body.String())
	}
	var resolved adminResolveResponse
	if err := json.Unmarshal(response.Body.Bytes(), &resolved); err != nil {
		t.Fatal(err)
	}
	if !resolved.Matched || !resolved.Routable || resolved.Group == nil || resolved.Group.ID != 12 {
		t.Fatalf("resolved = %#v", resolved)
	}

	response = post(`{"model":" gpt-test ","endpoint":"responses"}`, true)
	if err := json.Unmarshal(response.Body.Bytes(), &resolved); err != nil {
		t.Fatal(err)
	}
	if resolved.Matched || resolved.Reason != "model_not_configured" {
		t.Fatalf("whitespace-normalized unexpectedly: %#v", resolved)
	}
}

func TestAdminResolveRejectsOriginSchemeMismatch(t *testing.T) {
	gateway := newTestGateway(t, testConfig("http://upstream.test"), nil)
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4000/admin/api/resolve", strings.NewReader(`{"model":"gpt-test","endpoint":"responses"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Gateway-Admin", "dashboard")
	request.Header.Set("Origin", "https://127.0.0.1:4000")
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s, want 403", recorder.Code, recorder.Body.String())
	}
}

func TestAdminRequestsAreNewestFirstAndBounded(t *testing.T) {
	gateway := newTestGateway(t, testConfig("http://upstream.test"), nil)
	gateway.requests = newRequestStore(2)
	for index, model := range []string{"first", "second", "third"} {
		gateway.requests.add(requestRecord{
			At:          time.Now().Add(time.Duration(index) * time.Second),
			RequestID:   "req-" + model,
			Model:       model,
			Status:      http.StatusOK,
			TotalMillis: int64(index),
		})
	}

	request := httptest.NewRequest(http.MethodGet, "/admin/api/requests?limit=2", nil)
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Data []requestRecord `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Data) != 2 || response.Data[0].Model != "third" || response.Data[1].Model != "second" {
		t.Fatalf("data = %#v", response.Data)
	}
}

func TestRequestSummaryTreats2xxErrorCodeAsError(t *testing.T) {
	store := newRequestStore(10)
	for _, record := range []requestRecord{
		{Status: http.StatusOK},
		{Status: http.StatusNoContent},
		{Status: http.StatusOK, ErrorCode: "response_copy_failed"},
		{Status: http.StatusBadGateway, ErrorCode: "upstream_http_502"},
	} {
		store.add(record)
	}

	summary := store.summary()
	if summary.SampleSize != 4 || summary.SuccessCount != 2 || summary.ErrorCount != 2 {
		t.Fatalf("summary = %#v", summary)
	}
}

func TestAdminRefreshUsesSameOriginProtection(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"},{"id":"deepseek-test"}]}`)
	}))
	defer upstream.Close()
	gateway := newTestGateway(t, testConfig(upstream.URL), upstream.Client())

	post := func(origin string, marker bool) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/admin/api/refresh", nil)
		request.Host = "127.0.0.1:4000"
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		if marker {
			request.Header.Set("X-Gateway-Admin", "dashboard")
		}
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)
		return recorder
	}

	if response := post("http://127.0.0.1:4000", false); response.Code != http.StatusForbidden {
		t.Fatalf("missing marker status = %d", response.Code)
	}
	if response := post("", true); response.Code != http.StatusForbidden {
		t.Fatalf("missing origin status = %d", response.Code)
	}
	if response := post("https://127.0.0.1:4000", true); response.Code != http.StatusForbidden {
		t.Fatalf("scheme mismatch status = %d", response.Code)
	}
	if response := post("http://127.0.0.1:4000", true); response.Code != http.StatusOK {
		t.Fatalf("same-origin status = %d body=%s", response.Code, response.Body.String())
	}
}

func TestOperationalRefreshStillRequiresRouterToken(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"},{"id":"deepseek-test"}]}`)
	}))
	defer upstream.Close()
	gateway := newTestGateway(t, testConfig(upstream.URL), upstream.Client())

	post := func(token string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/admin/refresh", nil)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)
		return recorder
	}

	if response := post(""); response.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d", response.Code)
	}
	if response := post("router-secret"); response.Code != http.StatusOK {
		t.Fatalf("authorized status = %d body=%s", response.Code, response.Body.String())
	}
}

func TestAdminClientConfigReturnsCCSwitchSettings(t *testing.T) {
	cfg := testConfig("http://upstream.test")
	cfg.Groups[0].Models = append(cfg.Groups[0].Models, "gpt-5.6-terra")
	gateway := newTestGateway(t, cfg, nil)

	request := httptest.NewRequest(http.MethodPost, "/admin/api/client-config", strings.NewReader(`{}`))
	request.Host = "127.0.0.1:4000"
	request.Header.Set("Origin", "http://127.0.0.1:4000")
	request.Header.Set("X-Gateway-Admin", "dashboard")
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache-control = %q", recorder.Header().Get("Cache-Control"))
	}
	var response adminClientConfigResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.ProviderName != "Sub2API Router" || response.BaseURL != "http://127.0.0.1:4000/v1" {
		t.Fatalf("provider settings = %#v", response)
	}
	if response.APIKey != "router-secret" || response.DefaultModel != "gpt-5.6-terra" {
		t.Fatalf("credentials/model = %#v", response)
	}
	if response.WireAPI != "responses" || response.SupportsWebSockets {
		t.Fatalf("wire settings = %#v", response)
	}
}

func TestAdminClientConfigRejectsCrossOriginRequest(t *testing.T) {
	gateway := newTestGateway(t, testConfig("http://upstream.test"), nil)
	request := httptest.NewRequest(http.MethodPost, "/admin/api/client-config", strings.NewReader(`{}`))
	request.Host = "127.0.0.1:4000"
	request.Header.Set("Origin", "http://localhost:4000")
	request.Header.Set("X-Gateway-Admin", "dashboard")
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestRootRedirectsToAdminWithoutCapturingUnknownPaths(t *testing.T) {
	gateway := newTestGateway(t, testConfig("http://upstream.test"), nil)

	rootRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	rootRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(rootRecorder, rootRequest)
	if rootRecorder.Code != http.StatusFound {
		t.Fatalf("root status = %d body=%s", rootRecorder.Code, rootRecorder.Body.String())
	}
	if location := rootRecorder.Header().Get("Location"); location != "/admin" {
		t.Fatalf("root location = %q", location)
	}

	missingRequest := httptest.NewRequest(http.MethodGet, "/missing", nil)
	missingRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(missingRecorder, missingRequest)
	if missingRecorder.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d body=%s", missingRecorder.Code, missingRecorder.Body.String())
	}
}

func TestAdminWebServesEmbeddedAssetsWithSecurityHeaders(t *testing.T) {
	gateway := newTestGateway(t, testConfig("http://upstream.test"), nil)
	for _, target := range []string{"/admin", "/admin/", "/admin/styles.css", "/admin/app.js"} {
		request := httptest.NewRequest(http.MethodGet, target, nil)
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status = %d body=%s", target, recorder.Code, recorder.Body.String())
		}
		if recorder.Header().Get("Content-Security-Policy") == "" || recorder.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatalf("%s missing admin security headers", target)
		}
		body := recorder.Body.String()
		if (target == "/admin" || target == "/admin/") && (!strings.Contains(body, `id="clientConfigPanel"`) || strings.Contains(body, `id="tokenDialog"`)) {
			t.Fatalf("%s client config panel/token dialog mismatch", target)
		}
		if target == "/admin/app.js" && (!strings.Contains(body, "ccswitch://v1/import") || strings.Contains(body, "sessionStorage")) {
			t.Fatalf("%s deep-link/session storage mismatch", target)
		}
	}
}
