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
	if response.ProviderName != "Sub2API Bridge" || response.BaseURL != "http://127.0.0.1:4000/v1" {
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
	for _, target := range []string{"/admin", "/admin/", "/admin/styles.css", "/admin/icons.js", "/admin/app.js", "/admin/icon.svg"} {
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
		if target == "/admin" || target == "/admin/" {
			requiredIDs := []string{
				"main-content", "headerMeta", "monitorLink", "connectionBanner", "connectionMessage",
				"retryButton", "refreshButton", "overview", "overviewTimestamp", "liveIndicator",
				"routeTopology", "summaryStrip", "groups", "groupsMeta", "groupGrid", "models", "routeCount",
				"routeSearch", "groupFilter", "routeStatusFilter", "routesBody", "routeModels",
				"resolveForm", "modelInput", "resolveButton", "resolveResult", "requests",
				"requestsMeta", "requestsBody", "client-setup", "clientConfigPanel", "providerName",
				"settings", "settingsNav", "settingsForm", "settingsUpstreamURL", "settingsUpstreamHint",
				"settingsGroups", "settingsPersistedBadge", "settingsStatus", "saveSettingsButton",
				"clientBaseURL", "clientAPIKey", "clientDefaultModel", "clientWireAPI",
				"clientWebSockets", "clientConfigStatus", "toggleTokenButton", "copyBaseURLButton",
				"copyAPIKeyButton", "copyFullConfigButton", "importCCSwitchButton", "toastRegion",
				"themeSelect", "themeControl", "modelViewTabs", "requestMetrics", "clientSetupDetails", "clientSetupNav",
			}
			for _, id := range requiredIDs {
				if !strings.Contains(body, `id="`+id+`"`) {
					t.Errorf("%s missing admin element #%s", target, id)
				}
			}
			for _, marker := range []string{
				`<title>Sub2API Model Bridge</title>`,
				`href="#overview" data-section-link aria-current="location"`,
				`href="/admin/icon.svg" type="image/svg+xml"`,
				`src="/admin/icons.js" defer`,
				`data-model-view="published" aria-pressed="true"`,
				`data-lucide="layout-dashboard"`,
				`class="overview-console"`,
				`id="routeTopology"`,
				`<form id="settingsForm"`,
				`<label for="settingsUpstreamURL">Sub2API Base URL</label>`,
				`<details id="clientSetupDetails"`,
				`<h3 id="topologyHeading">Sub2API 接入，CC Switch 使用</h3>`,
				`<p>Sub2API → Bridge → CC Switch</p>`,
				`data-theme-option="auto"`,
				`data-theme-option="light"`,
				`data-theme-option="dark"`,
				`class="toolbar-action refresh-button"`,
				`<small>Base URL、Bridge Token 与一键导入</small>`,
				`<label for="clientBaseURL">Base URL</label>`,
				`<label for="clientAPIKey">API Key · Bridge Token</label>`,
			} {
				if !strings.Contains(body, marker) {
					t.Errorf("%s missing admin markup %q", target, marker)
				}
			}
			if strings.Contains(body, "<svg") {
				t.Errorf("%s contains a hand-authored interface SVG", target)
			}
			sectionMarkers := []string{`id="overview"`, `id="settings"`, `id="groups"`, `id="models"`, `id="client-setup"`, `id="requests"`}
			previous := -1
			for _, marker := range sectionMarkers {
				if count := strings.Count(body, marker); count != 1 {
					t.Errorf("%s section marker %s count = %d, want 1", target, marker, count)
				}
				current := strings.Index(body, marker)
				if current <= previous {
					t.Errorf("%s section order mismatch at %s", target, marker)
				}
				previous = current
			}
			detailsStart := strings.Index(body, `<details id="clientSetupDetails"`)
			if detailsStart < 0 {
				t.Errorf("%s missing client setup disclosure", target)
			} else if detailsEnd := strings.Index(body[detailsStart:], ">"); detailsEnd < 0 {
				t.Errorf("%s has malformed client setup disclosure", target)
			} else {
				detailsTag := body[detailsStart : detailsStart+detailsEnd+1]
				if strings.Contains(body, `id="tokenDialog"`) || strings.Contains(detailsTag, " open") {
					t.Errorf("%s client setup disclosure/token dialog mismatch", target)
				}
			}
			if strings.Contains(body, `<summary>\n                <span>\n                  <strong>查看接入配置</strong>\n                  <small>Base URL、Bridge Token 与一键导入</small>\n                </span>\n                <svg`) {
				t.Errorf("%s client setup summary contains a redundant inline chevron", target)
			}
		}
		if target == "/admin/app.js" {
			if !strings.Contains(body, "ccswitch://v1/import") || strings.Contains(body, "sessionStorage") {
				t.Fatalf("%s deep-link/session storage mismatch", target)
			}
			for _, marker := range []string{
				`status < 300 && !request?.error_code`,
				`pollQueued`,
				`updateDashboard({ force: true })`,
				`clientConfigStale`,
				`clientConfigFingerprint`,
				`invalidateClientConfig`,
				`modelMobileCard`,
				`request-mobile-primary`,
				`request-mobile-timings`,
				`function requestDiagnosticLabel(request)`,
				`function formatRequestBytes(value)`,
				`sectionNav?.addEventListener("focusin"`,
				`sectionNav?.addEventListener("click"`,
				`window.addEventListener("hashchange", () => syncSectionNavigation());`,
				`link.setAttribute("aria-current", "location");`,
				`link.scrollIntoView({ inline: "nearest", block: "nearest", behavior: "auto" });`,
				`function scrollSectionIntoView(target, behavior = "auto")`,
				`function alignInitialSection()`,
				`Promise.allSettled([updateDashboard(), loadSettings()]).then(alignInitialSection);`,
				`function publishedModelCount(overview)`,
				`条映射 · ${viewLabel}视图`,
				`resolveDetail("模型", request.model || "—")`,
				`const requestMetric = groupMetric(`,
				`window.clearTimeout(state.resolveTimer);`,
				`const CLIENT_TOKEN_MASK = "••••••••••••••••"`,
				`settings: "/admin/api/settings"`,
				`async function loadSettings()`,
				`async function saveSettings(event)`,
				`key_configured: Boolean(group.key_configured)`,
				`function renderTopology(overview)`,
				`function topologyUpstream(gateway, groups, availableGroups, activeGroups)`,
				`function topologyBridge(meta, publishedModels, availableGroups, activeGroups)`,
				`source.href = "#settings"`,
				`client.href = "#client-setup"`,
				`topologyFlow("汇入")`,
				`topologyFlow("发布")`,
				`function setTokenVisibilityButton(visible)`,
				`window.RouterIcons.create(name, { className })`,
			} {
				if !strings.Contains(body, marker) {
					t.Errorf("%s missing admin behavior marker %q", target, marker)
				}
			}
			if strings.Contains(body, "bindEvents();\n  loadClientConfig();") {
				t.Errorf("%s eagerly loads client config", target)
			}
		}
		if target == "/admin/icons.js" {
			for _, marker := range []string{
				`Lucide icon node subset derived from lucide-static 1.26.0`,
				`function create(name, options = {})`,
				`function hydrate(root = document)`,
				`window.RouterIcons = Object.freeze({ create, hydrate });`,
			} {
				if !strings.Contains(body, marker) {
					t.Errorf("%s missing icon registry marker %q", target, marker)
				}
			}
		}
		if target == "/admin/styles.css" {
			for _, marker := range []string{
				"/* Bridge Console ---------------------------------------------------------- */",
				"@media (max-width: 1023px), (width: 1024px)",
				".section-nav {\n    display: flex;",
				".section-nav a,\n  .section-nav [data-section-link] { min-height: 40px; flex: 0 0 auto;",
				"grid-template-columns: repeat(5, minmax(0, 1fr))",
				".model-mobile-card",
				".request-mobile-primary",
				".request-mobile-timings",
				"--canvas: #f7f9f9;",
				"--text: #0f1419;",
				"--blue: #1d9bf0;",
				"/* Upstream settings */",
				".settings-group-row-inner",
				"--topology-bg: #ffffff;",
				"--topology-border: #d8dfe3;",
				"--bridge-bg: #0f1419;",
				".overview-console",
				".topology-fabric",
				".topology-upstream-node",
				".topology-groups",
				".topology-bridge",
				".topology-node-link",
				".theme-control",
				".toolbar-action",
				".topology-group-arrow { display: none; }",
				".group-metric-value.tone-danger { color: var(--red); }",
				".route-topology.is-refreshing",
				".disclosure-icon",
				"@media (prefers-contrast: more)",
			} {
				if !strings.Contains(body, marker) {
					t.Errorf("%s missing responsive navigation marker %q", target, marker)
				}
			}
		}
		if target == "/admin/icon.svg" {
			for _, marker := range []string{`<title id="title">Sub2API Model Bridge</title>`, `stroke="#fff"`, `M32 27L37 32L32 37L27 32Z`} {
				if !strings.Contains(body, marker) {
					t.Errorf("%s missing icon marker %q", target, marker)
				}
			}
		}
	}
}
