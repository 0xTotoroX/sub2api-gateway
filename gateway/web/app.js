"use strict";

const POLL_INTERVAL_MS = 15_000;
const REQUEST_TEST_FRESHNESS_MS = 60 * 60 * 1000;
const THEME_STORAGE_KEY = "sub2api-router-theme";
const CLIENT_TOKEN_MASK = "••••••••••••••••";
const SECTION_ORDER = ["overview", "models", "groups", "requests", "client-setup", "settings"];

const API = Object.freeze({
  overview: "/admin/api/overview",
  requests: "/admin/api/requests?limit=100",
  resolve: "/admin/api/resolve",
  refresh: "/admin/api/refresh",
  clientConfig: "/admin/api/client-config",
  settings: "/admin/api/settings",
  groupEnabled: (id) => `/admin/api/groups/${encodeURIComponent(id)}/enabled`,
  modelEnabled: "/admin/api/models/enabled",
});

const REQUIRED_ELEMENT_IDS = [
  "headerMeta",
  "monitorLink",
  "connectionBanner",
  "connectionMessage",
  "retryButton",
  "refreshButton",
  "themeControl",
  "overviewTimestamp",
  "liveIndicator",
  "routeTopology",
  "summaryStrip",
  "clientConfigPanel",
  "providerName",
  "clientBaseURL",
  "clientAPIKey",
  "clientDefaultModel",
  "clientWireAPI",
  "clientWebSockets",
  "clientConfigStatus",
  "toggleTokenButton",
  "copyBaseURLButton",
  "copyAPIKeyButton",
  "copyFullConfigButton",
  "importCCSwitchButton",
  "groupsMeta",
  "groupGrid",
  "routeCount",
  "routeSearch",
  "groupFilter",
  "routeStatusFilter",
  "routesBody",
  "routeModels",
  "resolveForm",
  "modelInput",
  "resolveButton",
  "resolveResult",
  "requestsMeta",
  "requestsBody",
  "settingsForm",
  "settingsUpstreamURL",
  "settingsUpstreamHint",
  "settingsGroups",
  "settingsPersistedBadge",
  "settingsStatus",
  "saveSettingsButton",
  "toastRegion",
];

const OPTIONAL_ELEMENT_IDS = [
  "themeSelect",
  "modelViewTabs",
  "requestMetrics",
  "clientSetupDetails",
];

const elements = {};
const state = {
  overview: null,
  requests: [],
  polling: false,
  pollQueued: false,
  pollPromise: null,
  refreshing: false,
  lastSuccessfulPoll: null,
  clientConfig: null,
  clientConfigStale: true,
  clientConfigLoading: false,
  clientConfigGeneration: 0,
  clientConfigReloadQueued: false,
  clientConfigFingerprint: null,
  clientTokenVisible: false,
  settings: null,
  settingsLoading: false,
  settingsSaving: false,
  pendingControls: new Set(),
  expandedGroups: new Set(),
  modelView: "published",
  resolveSequence: 0,
  explicitResolveSequence: 0,
  resolveTimer: 0,
  initialSectionAligned: false,
  theme: "auto",
};

const dateTimeFormatter = new Intl.DateTimeFormat("zh-CN", {
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
});

const timeFormatter = new Intl.DateTimeFormat("zh-CN", {
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
});

document.addEventListener("DOMContentLoaded", init);

function init() {
  if (!window.RouterIcons) throw new Error("Lucide icon registry is not available");
  window.RouterIcons.hydrate(document);
  cacheElements();
  orderSections();
  initTheme();
  bindEvents();
  syncSectionNavigation();
  void Promise.allSettled([updateDashboard(), loadSettings()]).then(alignInitialSection);
  window.setInterval(() => void updateDashboard(), POLL_INTERVAL_MS);
}

function orderSections() {
  const main = document.getElementById("main-content");
  if (!main) return;
  SECTION_ORDER.forEach((id) => {
    const section = document.getElementById(id);
    if (section?.parentElement === main) main.append(section);
  });
}

function cacheElements() {
  REQUIRED_ELEMENT_IDS.forEach((id) => {
    const element = document.getElementById(id);
    if (!element) throw new Error(`Missing required admin element: #${id}`);
    elements[id] = element;
  });
  OPTIONAL_ELEMENT_IDS.forEach((id) => {
    elements[id] = document.getElementById(id);
  });
}

function bindEvents() {
  elements.retryButton.addEventListener("click", () => void updateDashboard({ force: true }));
  elements.refreshButton.addEventListener("click", requestRefresh);
  elements.routeSearch.addEventListener("input", renderRoutes);
  elements.groupFilter.addEventListener("change", renderRoutes);
  elements.routeStatusFilter.addEventListener("change", renderRoutes);
  elements.resolveForm.addEventListener("submit", resolveRoute);
  elements.modelInput.addEventListener("input", scheduleResolvePreview);
  elements.resolveForm.addEventListener("change", scheduleResolvePreview);
  elements.toggleTokenButton.addEventListener("click", toggleClientToken);
  elements.copyBaseURLButton.addEventListener("click", () => copyClientValue("base_url", "Base URL"));
  elements.copyAPIKeyButton.addEventListener("click", () => copyClientValue("api_key", "Bridge Token"));
  elements.copyFullConfigButton.addEventListener("click", copyFullClientConfig);
  elements.importCCSwitchButton.addEventListener("click", importCCSwitchProvider);
  elements.settingsForm.addEventListener("submit", saveSettings);
  elements.settingsGroups.addEventListener("input", handleSettingsGroupInput);
  elements.settingsGroups.addEventListener("change", handleSettingsGroupInput);

  elements.modelViewTabs?.addEventListener("click", (event) => {
    const button = event.target.closest("[data-model-view]");
    if (!button) return;
    setModelView(button.dataset.modelView);
  });

  elements.themeSelect?.addEventListener("change", () => {
    setTheme(elements.themeSelect.value, true);
  });
  elements.themeControl.addEventListener("click", (event) => {
    const button = event.target.closest("[data-theme-option]");
    if (!button || !elements.themeControl.contains(button)) return;
    setTheme(button.dataset.themeOption, true);
  });

  const sectionNav = document.querySelector(".section-nav");
  sectionNav?.addEventListener("focusin", (event) => {
    const link = event.target.closest("[data-section-link]");
    if (!link || !sectionNav.contains(link)) return;
    link.scrollIntoView({ inline: "nearest", block: "nearest", behavior: "auto" });
  });
  sectionNav?.addEventListener("click", (event) => {
    const link = event.target.closest("[data-section-link]");
    if (!link || !sectionNav.contains(link)) return;
    const hash = link.getAttribute("href");
    const target = hash?.startsWith("#") ? document.getElementById(hash.slice(1)) : null;
    if (!target) return;
    event.preventDefault();
    if (window.location.hash !== hash) window.location.hash = hash;
    syncSectionNavigation(hash);
    requestAnimationFrame(() => scrollSectionIntoView(target, prefersReducedMotion() ? "auto" : "smooth"));
  });
  window.addEventListener("hashchange", () => syncSectionNavigation());

  document.querySelectorAll('[data-section-link][href="#client-setup"]').forEach((link) => {
    link.addEventListener("click", openClientSetup);
  });
  elements.clientSetupDetails?.addEventListener("toggle", () => {
    if (elements.clientSetupDetails.open) {
      void ensureClientConfig();
    } else {
      releaseClientConfig();
    }
  });

  if (window.location.hash === "#client-setup") openClientSetup();
}

function initTheme() {
  let saved = "auto";
  try {
    saved = window.localStorage.getItem(THEME_STORAGE_KEY) || "auto";
  } catch {
    saved = "auto";
  }
  setTheme(saved, false);
}

function setTheme(value, persist) {
  const theme = ["auto", "light", "dark"].includes(value) ? value : "auto";
  state.theme = theme;
  document.documentElement.dataset.theme = theme;
  document.documentElement.style.colorScheme = theme === "auto" ? "light dark" : theme;
  if (elements.themeSelect) elements.themeSelect.value = theme;
  elements.themeControl.querySelectorAll("[data-theme-option]").forEach((button) => {
    button.setAttribute("aria-pressed", String(button.dataset.themeOption === theme));
  });
  if (!persist) return;
  try {
    window.localStorage.setItem(THEME_STORAGE_KEY, theme);
  } catch {
    // Theme persistence is optional; the active theme still applies.
  }
}

function openClientSetup() {
  if (elements.clientSetupDetails) elements.clientSetupDetails.open = true;
  void ensureClientConfig();
}

function syncSectionNavigation(hash = window.location.hash || "#overview") {
  const links = Array.from(document.querySelectorAll("[data-section-link]"));
  const target = links.some((link) => link.getAttribute("href") === hash) ? hash : "#overview";
  links.forEach((link) => {
    if (link.getAttribute("href") === target) {
      link.setAttribute("aria-current", "location");
    } else {
      link.removeAttribute("aria-current");
    }
  });
}

function scrollSectionIntoView(target, behavior = "auto") {
  const scrollPadding = Number.parseFloat(getComputedStyle(document.documentElement).scrollPaddingTop) || 0;
  const top = window.scrollY + target.getBoundingClientRect().top - scrollPadding;
  window.scrollTo({ top: Math.max(0, top), behavior });
}

function alignInitialSection() {
  if (state.initialSectionAligned) return;
  const targetID = window.location.hash.slice(1);
  if (!targetID || targetID === "overview") {
    state.initialSectionAligned = true;
    return;
  }
  const target = document.getElementById(targetID);
  if (!target) return;
  state.initialSectionAligned = true;
  requestAnimationFrame(() => {
    requestAnimationFrame(() => {
      scrollSectionIntoView(target);
    });
  });
}

async function updateDashboard({ force = false } = {}) {
  if (state.polling) {
    if (force) state.pollQueued = true;
    return state.pollPromise;
  }

  state.pollPromise = runDashboardPoll();
  return state.pollPromise;
}

async function runDashboardPoll() {
  state.polling = true;
  setLiveState("updating");

  try {
    const [overviewResult, requestsResult] = await Promise.allSettled([
      getJSON(API.overview),
      getJSON(API.requests),
    ]);

    // A mutation completed while this snapshot was in flight. Do not render stale data.
    if (state.pollQueued) return;

    const failures = [];
    if (overviewResult.status === "fulfilled") {
      acceptOverview(overviewResult.value);
    } else {
      failures.push(`运行状态：${errorMessage(overviewResult.reason)}`);
    }

    if (requestsResult.status === "fulfilled") {
      const payload = requestsResult.value;
      state.requests = normalizeRequests(Array.isArray(payload?.data) ? payload.data : []);
    } else {
      failures.push(`请求记录：${errorMessage(requestsResult.reason)}`);
    }

    renderDashboard();

    if (failures.length === 0) {
      state.lastSuccessfulPoll = new Date();
      hideConnectionBanner();
      setLiveState("idle");
    } else {
      showConnectionBanner(failures.join("；"));
      setLiveState("offline");
    }
  } finally {
    state.polling = false;
    if (state.pollQueued) {
      state.pollQueued = false;
      await updateDashboard({ force: true });
    }
  }
}

function normalizeOverview(payload) {
  const overview = payload && typeof payload === "object" ? payload : {};
  return {
    ...overview,
    gateway: overview.gateway && typeof overview.gateway === "object" ? overview.gateway : {},
    catalog: overview.catalog && typeof overview.catalog === "object" ? overview.catalog : {},
    traffic: overview.traffic && typeof overview.traffic === "object" ? overview.traffic : {},
    groups: Array.isArray(overview.groups) ? overview.groups : [],
    routes: Array.isArray(overview.routes) ? overview.routes : [],
  };
}

function acceptOverview(payload) {
  const overview = normalizeOverview(payload);
  const fingerprint = clientConfigFingerprint(overview);
  const changed = state.clientConfigFingerprint !== null && state.clientConfigFingerprint !== fingerprint;
  state.overview = overview;
  state.clientConfigFingerprint = fingerprint;
  if (changed) invalidateClientConfig();
}

function clientConfigFingerprint(overview) {
  const groups = overview.groups.map((group) => [
    String(group.id ?? ""),
    String(group.name ?? ""),
    String(group.display_name ?? ""),
    String(group.platform ?? ""),
    Boolean(group.enabled),
  ]);
  const routes = overview.routes.map((route) => [
    String(route.group_id ?? ""),
    String(route.model ?? ""),
    String(route.group_name ?? ""),
    String(route.platform ?? ""),
    Boolean(route.group_enabled),
    Boolean(route.model_enabled),
    Boolean(route.published),
  ]);
  return JSON.stringify([groups, routes]);
}

function normalizeRequests(requests) {
  return requests.filter((item) => item && typeof item === "object");
}

function renderDashboard() {
  const metrics = requestMetrics(state.requests);
  if (state.overview) renderOverview(metrics);
  renderRequests(metrics);
}

async function getJSON(url) {
  const response = await fetch(url, {
    method: "GET",
    headers: { Accept: "application/json" },
    credentials: "same-origin",
    cache: "no-store",
  });
  return readResponse(response);
}

async function postJSON(url, body) {
  const response = await fetch(url, {
    method: "POST",
    headers: {
      Accept: "application/json",
      "Content-Type": "application/json",
      "X-Gateway-Admin": "dashboard",
    },
    body: JSON.stringify(body ?? {}),
    credentials: "same-origin",
    cache: "no-store",
  });
  return readResponse(response);
}

async function readResponse(response) {
  const contentType = response.headers.get("content-type") || "";
  let payload = null;
  if (contentType.includes("application/json")) {
    payload = await response.json().catch(() => null);
  } else {
    const text = await response.text().catch(() => "");
    payload = text ? { message: text } : null;
  }
  if (!response.ok) {
    throw new APIError(response.status, responseMessage(payload) || `HTTP ${response.status}`);
  }
  return payload ?? {};
}

class APIError extends Error {
  constructor(status, message) {
    super(message);
    this.name = "APIError";
    this.status = status;
  }
}

async function loadSettings() {
  if (state.settingsLoading || state.settingsSaving) return;
  state.settingsLoading = true;
  elements.saveSettingsButton.disabled = true;
  elements.settingsStatus.textContent = "正在读取上游设置";
  elements.settingsStatus.className = "settings-status";

  try {
    state.settings = normalizeSettings(await getJSON(API.settings));
    renderSettings();
    elements.settingsStatus.textContent = "修改后会保存到 Model Bridge，并立即刷新已启用通路的模型目录。";
  } catch (error) {
    state.settings = null;
    elements.settingsGroups.replaceChildren(compactEmptyState(`设置读取失败：${errorMessage(error)}`));
    elements.settingsPersistedBadge.textContent = "读取失败";
    elements.settingsPersistedBadge.className = "status-badge tone-danger";
    elements.settingsStatus.textContent = `读取失败：${errorMessage(error)}`;
    elements.settingsStatus.className = "settings-status tone-danger";
  } finally {
    state.settingsLoading = false;
    elements.saveSettingsButton.disabled = !state.settings;
  }
}

function normalizeSettings(payload) {
  const settings = payload && typeof payload === "object" ? payload : {};
  const groups = Array.isArray(settings.groups) ? settings.groups : [];
  return {
    upstream_url: String(settings.upstream_url || ""),
    persisted: Boolean(settings.persisted),
    groups: groups.map((group) => ({
      id: finiteNumber(group.id),
      name: String(group.name || ""),
      display_name: String(group.display_name || group.name || ""),
      platform: String(group.platform || ""),
      key_configured: Boolean(group.key_configured),
      key_source: String(group.key_source || "missing"),
    })),
  };
}

function renderSettings() {
  const settings = state.settings;
  if (!settings) return;
  elements.settingsUpstreamURL.value = settings.upstream_url;
  elements.settingsPersistedBadge.textContent = settings.persisted ? "已持久化" : "使用启动配置";
  elements.settingsPersistedBadge.className = `status-badge tone-${settings.persisted ? "success" : "neutral"}`;
  if (settings.groups.length === 0) {
    elements.settingsGroups.replaceChildren(compactEmptyState("router.json 中没有可配置的 Group"));
    return;
  }
  elements.settingsGroups.replaceChildren(...settings.groups.map(settingsGroupRow));
}

function settingsGroupRow(group) {
  const row = el("div", "settings-group-row");
  row.dataset.settingsGroupId = String(group.id);

  const source = settingsKeySourceMeta(group);
  const identity = node("div", "settings-group-identity", [
    node("div", "settings-group-title", [
      textEl("strong", "", group.display_name || group.name || `Group ${group.id}`),
      textEl("span", "group-id", `#${group.id}`),
    ]),
    textEl("span", "settings-group-platform", group.platform || "平台未设置"),
  ]);

  const status = textEl("span", `status-badge tone-${source.tone}`, source.label);
  status.title = source.detail;

  const keyInput = el("input", "settings-key-input");
  keyInput.id = `settings-key-${group.id}`;
  keyInput.type = "password";
  keyInput.autocomplete = "new-password";
  keyInput.spellcheck = false;
  keyInput.placeholder = group.key_configured ? "已配置；留空保持不变" : "输入此 Group 的 API key";
  keyInput.setAttribute("aria-label", `${group.display_name || group.name || `Group ${group.id}`} API key`);

  const clearInput = el("input");
  clearInput.id = `settings-clear-${group.id}`;
  clearInput.type = "checkbox";
  clearInput.dataset.settingsClear = "true";
  clearInput.disabled = !group.key_configured;
  const clearControl = el("label", "settings-clear-control");
  clearControl.htmlFor = clearInput.id;
  clearControl.append(clearInput, textEl("span", "", "清除"));

  row.append(node("div", "settings-group-row-inner", [
    identity,
    status,
    node("div", "settings-key-control", [keyInput, clearControl]),
  ]));
  return row;
}

function settingsKeySourceMeta(group) {
  if (!group.key_configured) return { label: "未配置", tone: "neutral", detail: "此 Group 当前没有 API key" };
  if (group.key_source === "settings") return { label: "Web 设置", tone: "success", detail: "密钥来自持久化 Web 设置" };
  if (group.key_source === "environment") return { label: "环境变量", tone: "success", detail: "密钥来自容器环境变量" };
  return { label: "已配置", tone: "success", detail: "此 Group 已有 API key" };
}

function handleSettingsGroupInput(event) {
  const row = event.target.closest("[data-settings-group-id]");
  if (!row) return;
  const keyInput = row.querySelector(".settings-key-input");
  const clearInput = row.querySelector("[data-settings-clear]");
  if (!keyInput || !clearInput) return;

  if (event.target === clearInput) {
    if (clearInput.checked) keyInput.value = "";
    keyInput.disabled = clearInput.checked;
    return;
  }
  if (event.target === keyInput && keyInput.value && clearInput.checked) {
    clearInput.checked = false;
    keyInput.disabled = false;
  }
}

async function saveSettings(event) {
  event.preventDefault();
  if (!state.settings || state.settingsSaving) return;

  const upstreamURL = elements.settingsUpstreamURL.value.trim();
  try {
    const parsed = new URL(upstreamURL);
    if (!["http:", "https:"].includes(parsed.protocol) || !parsed.host) throw new Error("unsupported URL");
  } catch {
    elements.settingsStatus.textContent = "请输入完整的 http(s) 地址，例如 http://sub2api:8080。";
    elements.settingsStatus.className = "settings-status tone-danger";
    elements.settingsUpstreamURL.focus();
    return;
  }

  const groups = state.settings.groups.map((group) => {
    const row = Array.from(elements.settingsGroups.querySelectorAll("[data-settings-group-id]"))
      .find((candidate) => candidate.dataset.settingsGroupId === String(group.id));
    return {
      id: group.id,
      key: row?.querySelector(".settings-key-input")?.value.trim() || "",
      clear_key: Boolean(row?.querySelector("[data-settings-clear]")?.checked),
    };
  });

  state.settingsSaving = true;
  setButtonBusy(elements.saveSettingsButton, true, "正在保存");
  elements.settingsForm.setAttribute("aria-busy", "true");
  elements.settingsStatus.textContent = "正在保存设置并刷新模型目录";
  elements.settingsStatus.className = "settings-status";

  try {
    const result = await postJSON(API.settings, { upstream_url: upstreamURL, groups });
    state.settings = normalizeSettings(result.settings);
    renderSettings();
    if (result.refresh_error) {
      elements.settingsStatus.textContent = `设置已保存；目录刷新未通过：${result.refresh_error}`;
      elements.settingsStatus.className = "settings-status tone-warning";
      showToast("设置已保存，部分通路需要检查", "warning");
    } else {
      const modelCount = finiteNumber(result.model_count);
      elements.settingsStatus.textContent = `设置已保存，当前目录发布 ${modelCount} 个模型。`;
      elements.settingsStatus.className = "settings-status tone-success";
      showToast("Sub2API 设置已保存", "success");
    }
    invalidateClientConfig({ resetFingerprint: true });
    await updateDashboard({ force: true });
  } catch (error) {
    elements.settingsStatus.textContent = `保存失败：${errorMessage(error)}`;
    elements.settingsStatus.className = "settings-status tone-danger";
    showToast(`设置保存失败：${errorMessage(error)}`, "danger");
  } finally {
    state.settingsSaving = false;
    elements.settingsForm.setAttribute("aria-busy", "false");
    setButtonBusy(elements.saveSettingsButton, false, "保存并刷新目录");
  }
}

function clientSetupIsOpen() {
  return !elements.clientSetupDetails || elements.clientSetupDetails.open;
}

function ensureClientConfig() {
  if (!clientSetupIsOpen() || (!state.clientConfigStale && state.clientConfig)) return;
  return loadClientConfig();
}

async function loadClientConfig({ force = false } = {}) {
  if (!clientSetupIsOpen()) return;
  if (state.clientConfigLoading) {
    if (force) state.clientConfigReloadQueued = true;
    return;
  }
  if (!force && !state.clientConfigStale && state.clientConfig) return;

  const generation = state.clientConfigGeneration;
  state.clientConfigLoading = true;
  elements.clientConfigPanel.setAttribute("aria-busy", "true");
  elements.clientConfigStatus.textContent = "正在读取 Model Bridge 客户端配置";
  elements.clientConfigStatus.className = "client-config-status";
  hideClientToken();

  try {
    const config = await postJSON(API.clientConfig, {});
    if (generation !== state.clientConfigGeneration) {
      state.clientConfigReloadQueued = true;
      return;
    }
    state.clientConfig = config;
    state.clientConfigStale = false;
    renderClientConfig();
  } catch (error) {
    if (generation !== state.clientConfigGeneration) {
      state.clientConfigReloadQueued = true;
      return;
    }
    state.clientConfig = null;
    state.clientConfigStale = true;
    clearClientConfigFields();
    elements.clientConfigPanel.setAttribute("aria-busy", "false");
    elements.clientConfigStatus.textContent = `读取失败：${errorMessage(error)}`;
    elements.clientConfigStatus.className = "client-config-status tone-danger";
    setClientConfigButtons(false);
  } finally {
    state.clientConfigLoading = false;
    const shouldReload = state.clientConfigReloadQueued;
    state.clientConfigReloadQueued = false;
    if (shouldReload && clientSetupIsOpen()) {
      await loadClientConfig({ force: true });
    } else if (shouldReload) {
      elements.clientConfigPanel.setAttribute("aria-busy", "false");
    }
  }
}

function invalidateClientConfig({ resetFingerprint = false } = {}) {
  state.clientConfigStale = true;
  state.clientConfigGeneration += 1;
  if (resetFingerprint) state.clientConfigFingerprint = null;
  state.clientConfig = null;
  clearClientConfigFields();
  setClientConfigButtons(false);
  elements.clientConfigPanel.setAttribute("aria-busy", "false");
  elements.clientConfigStatus.textContent = clientSetupIsOpen()
    ? "桥接配置已变更，正在重新读取"
    : "桥接配置已变更，展开后重新读取";
  elements.clientConfigStatus.className = "client-config-status";
  if (clientSetupIsOpen()) void loadClientConfig({ force: true });
}

function releaseClientConfig() {
  state.clientConfigStale = true;
  state.clientConfigGeneration += 1;
  state.clientConfigReloadQueued = false;
  state.clientConfig = null;
  clearClientConfigFields();
  setClientConfigButtons(false);
  elements.clientConfigPanel.setAttribute("aria-busy", "false");
  elements.clientConfigStatus.textContent = "展开后读取本机配置";
  elements.clientConfigStatus.className = "client-config-status";
}

function clearClientConfigFields() {
  elements.providerName.value = "—";
  elements.clientBaseURL.value = "—";
  elements.clientDefaultModel.value = "—";
  elements.clientWireAPI.value = "—";
  elements.clientWebSockets.value = "—";
  hideClientToken();
}

function renderClientConfig() {
  const config = state.clientConfig ?? {};
  elements.providerName.value = config.provider_name || "—";
  elements.clientBaseURL.value = config.base_url || "—";
  elements.clientDefaultModel.value = config.default_model || "—";
  elements.clientWireAPI.value = config.wire_api || "—";
  elements.clientWebSockets.value = String(Boolean(config.supports_websockets));
  hideClientToken();
  elements.clientConfigPanel.setAttribute("aria-busy", "false");
  elements.clientConfigStatus.textContent = "配置已就绪，可复制或导入为新 Provider";
  elements.clientConfigStatus.className = "client-config-status tone-success";
  setClientConfigButtons(Boolean(config.base_url && config.api_key));
}

function setClientConfigButtons(enabled) {
  [
    elements.toggleTokenButton,
    elements.copyBaseURLButton,
    elements.copyAPIKeyButton,
    elements.copyFullConfigButton,
    elements.importCCSwitchButton,
  ].forEach((button) => {
    button.disabled = !enabled;
  });
}

function toggleClientToken() {
  if (!state.clientConfig?.api_key) return;
  state.clientTokenVisible = !state.clientTokenVisible;
  if (state.clientTokenVisible) {
    elements.clientAPIKey.type = "text";
    elements.clientAPIKey.value = String(state.clientConfig.api_key);
    setTokenVisibilityButton(true);
    elements.toggleTokenButton.setAttribute("aria-pressed", "true");
    elements.toggleTokenButton.setAttribute("aria-label", "隐藏 Bridge Token");
  } else {
    hideClientToken();
  }
}

function hideClientToken() {
  state.clientTokenVisible = false;
  elements.clientAPIKey.type = "password";
  elements.clientAPIKey.value = state.clientConfig?.api_key ? CLIENT_TOKEN_MASK : "";
  setTokenVisibilityButton(false);
  elements.toggleTokenButton.setAttribute("aria-pressed", "false");
  elements.toggleTokenButton.setAttribute("aria-label", "显示 Bridge Token");
}

function setTokenVisibilityButton(visible) {
  const currentIcon = elements.toggleTokenButton.querySelector(".token-visibility-icon");
  currentIcon?.replaceWith(iconElement(visible ? "eye-off" : "eye", "token-visibility-icon"));
  const label = elements.toggleTokenButton.querySelector(".button-label");
  if (label) label.textContent = visible ? "隐藏" : "显示";
}

async function copyClientValue(key, label) {
  const value = String(state.clientConfig?.[key] || "");
  if (!value) return;
  try {
    await copyText(value);
    showToast(`${label} 已复制`, "success");
  } catch (error) {
    showToast(`${label} 复制失败：${errorMessage(error)}`, "danger");
  }
}

async function copyFullClientConfig() {
  const config = state.clientConfig;
  if (!config) return;
  const payload = {
    name: config.provider_name,
    base_url: config.base_url,
    api_key: config.api_key,
    default_model: config.default_model,
    wire_api: config.wire_api,
    supports_websockets: Boolean(config.supports_websockets),
  };
  try {
    await copyText(JSON.stringify(payload, null, 2));
    showToast("完整 CC Switch 配置已复制", "success");
  } catch (error) {
    showToast(`配置复制失败：${errorMessage(error)}`, "danger");
  }
}

function importCCSwitchProvider() {
  const config = state.clientConfig;
  if (!config) return;
  const query = new URLSearchParams({
    resource: "provider",
    app: "codex",
    name: config.provider_name || "Sub2API Bridge",
    endpoint: config.base_url || "",
    apiKey: config.api_key || "",
    model: config.default_model || "",
    enabled: "false",
  });
  showToast("正在打开 CC Switch，并新增一个未启用的 Provider", "info");
  window.location.assign(`ccswitch://v1/import?${query.toString()}`);
}

async function copyText(value) {
  if (navigator.clipboard?.writeText) {
    await navigator.clipboard.writeText(value);
    return;
  }
  const textarea = document.createElement("textarea");
  textarea.value = value;
  textarea.setAttribute("readonly", "");
  textarea.style.position = "fixed";
  textarea.style.left = "-9999px";
  document.body.append(textarea);
  textarea.select();
  const copied = document.execCommand("copy");
  textarea.remove();
  if (!copied) throw new Error("浏览器未授予剪贴板权限");
}

function renderOverview(metrics) {
  const overview = state.overview ?? normalizeOverview({});
  renderTopology(overview);
  renderSummary(overview, metrics);
  renderGroups(overview.groups);
  renderGroupFilter(overview.groups);
  renderRouteDatalist(overview.routes);
  renderRoutes();

  const generatedAt = formatDateTime(overview.generated_at);
  elements.overviewTimestamp.textContent = `状态生成于 ${generatedAt}`;
  elements.headerMeta.textContent = `${overview.gateway.upstream_url || "上游未报告"} · 更新 ${generatedAt}`;
  updateMonitorLink(overview.gateway.monitor_url);
}

function renderSummary(overview, metrics) {
  const gateway = overview.gateway;
  const catalog = overview.catalog;
  const groups = overview.groups;
  const activeGroups = groups.filter((group) => group.enabled && group.active);
  const availableGroups = activeGroups.filter((group) => groupIsAvailable(group));
  const publishedModels = publishedModelCount(overview);
  const activePartial = activeGroups.some((group) => !group.directory_fetch_ok && !group.cached_available);
  const gatewayState = gatewayStateMeta(gateway.status, gateway.ready, activeGroups, availableGroups);
  const catalogState = catalogStateMeta(catalog.state, activePartial);
  const groupsTone = activeGroups.length === 0
    ? "neutral"
    : availableGroups.length === activeGroups.length ? "success" : "warning";
  const successTone = metrics.sampleSize === 0
    ? "neutral"
    : metrics.failureCount === 0 ? "success" : metrics.successRate >= 90 ? "warning" : "danger";

  const latencyItem = summaryItem(
    "首字延迟",
    metrics.ttftMedian == null ? "暂无样本" : `${formatDuration(metrics.ttftMedian)} 中位数`,
    metrics.ttftMedian == null ? "neutral" : "info",
    metrics.ttftP95 == null ? `最近 ${metrics.sampleSize} 条请求` : `P95 ${formatDuration(metrics.ttftP95)} · ${metrics.ttftValues.length} 个有效样本`,
  );
  latencyItem.classList.add("summary-item-wide");
  latencyItem.append(ttftSparkline(state.requests));

  elements.summaryStrip.replaceChildren(
    summaryItem("Model Bridge", gatewayState.label, gatewayState.tone, gateway.upstream_url || "上游地址未报告"),
    summaryItem("模型目录", `${publishedModels} 个已发布`, catalogState.tone, `${catalogState.label} · 刷新 ${formatDateTime(catalog.refreshed_at)}`),
    summaryItem(
      "上游通路",
      `${availableGroups.length} / ${activeGroups.length}`,
      groupsTone,
      `可用 / 启用 · ${groups.length - activeGroups.length} 个未参与检测`,
    ),
    summaryItem("近期成功率", metrics.successRate == null ? "暂无请求" : `${metrics.successRate}%`, successTone, `最近 ${metrics.sampleSize} 条 · ${metrics.failureCount} 条失败`),
    latencyItem,
  );
}

function summaryItem(label, value, tone, detail) {
  const item = el("div", "summary-item");
  item.append(
    textEl("span", "summary-label", label),
    node("div", "summary-value-row", [el("span", `status-dot tone-${tone}`), textEl("span", "summary-value", value)]),
    textEl("span", "summary-detail", detail),
  );
  return item;
}

function publishedModelCount(overview) {
  const reported = Number(overview.catalog?.model_count);
  if (Number.isFinite(reported) && reported >= 0) return Math.trunc(reported);
  return new Set(overview.routes.filter((route) => route.published && route.model).map((route) => route.model)).size;
}

function renderTopology(overview) {
  const groups = overview.groups;
  const activeGroups = groups.filter((group) => group.enabled && group.active);
  const availableGroups = activeGroups.filter((group) => groupIsAvailable(group));
  const publishedModels = publishedModelCount(overview);
  const gatewayMeta = gatewayStateMeta(
    overview.gateway.status,
    overview.gateway.ready,
    activeGroups,
    availableGroups,
  );

  elements.routeTopology.classList.remove("is-loading");
  if (groups.length === 0) {
    elements.routeTopology.replaceChildren(compactEmptyState("尚未配置 Sub2API Group"));
    return;
  }

  const upstream = topologyUpstream(
    overview.gateway,
    groups,
    availableGroups.length,
    activeGroups.length,
  );

  const bridge = topologyBridge(
    gatewayMeta,
    publishedModels,
    availableGroups.length,
    activeGroups.length,
  );
  const client = topologyClient(publishedModels, overview.gateway.ready);

  elements.routeTopology.replaceChildren(node("div", "topology-fabric", [
    upstream,
    topologyFlow("汇入"),
    bridge,
    topologyFlow("发布"),
    client,
  ]));
}

function topologyUpstream(gateway, groups, availableGroups, activeGroups) {
  const cluster = el("div", "topology-upstream");
  const source = el("a", "topology-node topology-upstream-node topology-node-link");
  const sourceTone = availableGroups === activeGroups && activeGroups > 0 ? "success" : "warning";
  source.href = "#settings";
  source.title = "打开 Sub2API 配置";
  source.setAttribute("aria-label", `打开 Sub2API 配置，${availableGroups} / ${activeGroups} 个启用 Group 可用`);
  source.append(
    node("div", "topology-node-head", [
      iconElement("server", "topology-node-icon"),
      node("span", "topology-node-identity", [
        textEl("span", "topology-node-kicker", "UPSTREAM"),
        textEl("span", `topology-node-status tone-${sourceTone}`, `${availableGroups}/${activeGroups} 可用`),
      ]),
      iconElement("arrow-right", "topology-node-link-arrow"),
    ]),
    textEl("strong", "topology-node-name", "Sub2API"),
    textEl("span", "topology-node-detail", gateway.upstream_url || "上游未配置"),
  );
  source.addEventListener("click", () => syncSectionNavigation("#settings"));

  const sources = el("div", "topology-groups");
  sources.setAttribute("aria-label", "Sub2API Groups");
  groups.forEach((group, index) => sources.append(topologyGroup(group, index)));
  cluster.append(source, sources);
  return cluster;
}

function topologyBridge(meta, publishedModels, availableGroups, activeGroups) {
  const bridge = el("div", `topology-node topology-bridge is-tone-${meta.tone}`);
  bridge.append(
    node("div", "topology-node-head", [
      iconElement("shield-check", "topology-node-icon"),
      node("span", "topology-node-identity", [
        textEl("span", "topology-node-kicker", "MODEL BRIDGE"),
        textEl("span", `topology-node-status tone-${meta.tone}`, meta.label),
      ]),
    ]),
    textEl("strong", "topology-node-name topology-port", `:${window.location.port || "4000"}`),
    textEl("span", "topology-node-detail", "筛选 · 映射 · 发布"),
    node("dl", "topology-node-metrics", [
      topologyMetric("已发布", publishedModels),
      topologyMetric("上游可用", `${availableGroups}/${activeGroups}`),
    ]),
  );
  return bridge;
}

function topologyClient(publishedModels, bridgeReady) {
  const publishReady = Boolean(bridgeReady && publishedModels > 0);
  const client = el("a", "topology-node topology-client topology-node-link");
  client.href = "#client-setup";
  client.title = "打开 CC Switch 配置";
  client.setAttribute("aria-label", `打开 CC Switch 配置，${publishedModels} 个模型可拉取`);
  client.append(
    node("div", "topology-node-head", [
      iconElement("plug", "topology-node-icon"),
      node("span", "topology-node-identity", [
        textEl("span", "topology-node-kicker", "DOWNSTREAM"),
        textEl("span", `topology-node-status tone-${publishReady ? "success" : "warning"}`, publishReady ? "可供拉取" : "暂不可拉取"),
      ]),
      iconElement("arrow-right", "topology-node-link-arrow"),
    ]),
    textEl("strong", "topology-node-name", "CC Switch"),
    textEl("span", "topology-node-detail", "/v1 · Responses"),
    node("dl", "topology-node-metrics topology-node-metrics-single", [
      topologyMetric("可拉取模型", publishedModels),
    ]),
  );
  client.addEventListener("click", () => {
    openClientSetup();
    syncSectionNavigation("#client-setup");
  });
  return client;
}

function topologyFlow(label) {
  return node("div", "topology-flow", [
    textEl("span", "topology-flow-label", label),
    iconElement("arrow-right", "topology-flow-arrow"),
  ]);
}

function topologyMetric(label, value) {
  return node("div", "topology-node-metric", [
    textEl("dt", "", label),
    textEl("dd", "", String(value)),
  ]);
}

function topologyGroup(group, index) {
  const meta = groupStateMeta(group);
  const name = group.display_name || group.name || `Group ${group.id}`;
  const button = el("button", `topology-group is-tone-${meta.tone}`);
  button.type = "button";
  button.style.setProperty("--topology-index", String(index));
  button.classList.toggle("is-disabled", !group.enabled);
  button.setAttribute("aria-label", `${name}，${meta.label}，${finiteNumber(group.published_count)} 个已发布模型；查看模型`);
  button.append(
    node("span", "topology-group-status", [
      iconElement(topologyStatusIcon(group, meta), "topology-group-status-icon"),
      textEl("span", "", meta.label),
    ]),
    node("span", "topology-group-identity", [
      node("span", "topology-group-title", [
        textEl("strong", "", name),
        textEl("span", "group-id", `#${displayValue(group.id)}`),
      ]),
      textEl("span", "topology-group-platform", group.platform || "平台未报告"),
    ]),
    node("span", "topology-group-models", [
      textEl("strong", "", String(finiteNumber(group.published_count))),
      textEl("small", "", "已发布"),
    ]),
    iconElement("arrow-right", "topology-group-arrow"),
  );
  button.addEventListener("click", () => jumpToGroupModels(group));
  return button;
}

function topologyStatusIcon(group, meta) {
  if (!group.enabled) return "power";
  if (meta.tone === "success") return "circle-check-big";
  if (meta.tone === "danger") return "circle-x";
  if (meta.tone === "warning") return "triangle-alert";
  return "circle-dot";
}

function ttftSparkline(requests) {
  const samples = requests.slice(0, 24).reverse();
  const container = el("div", "ttft-sparkline");
  if (samples.length === 0) {
    container.append(textEl("span", "sparkline-empty", "等待请求样本"));
    return container;
  }

  const values = samples.map((request) => validMetric(request.ttft_ms));
  const numericValues = values.filter((value) => value != null);
  if (numericValues.length === 0) {
    container.append(textEl("span", "sparkline-empty", "暂无有效 TTFT"));
    return container;
  }

  const width = 240;
  const height = 64;
  const padding = 7;
  const min = Math.min(...numericValues);
  const max = Math.max(...numericValues);
  const range = Math.max(1, max - min);
  const xAt = (index) => samples.length === 1 ? width / 2 : padding + (index / (samples.length - 1)) * (width - padding * 2);
  const yAt = (value) => max === min
    ? height / 2
    : height - padding - ((value - min) / range) * (height - padding * 2);
  let pathData = "";
  let pathOpen = false;

  values.forEach((value, index) => {
    if (value == null) {
      pathOpen = false;
      return;
    }
    pathData += `${pathOpen ? " L" : "M"}${xAt(index).toFixed(1)} ${yAt(value).toFixed(1)}`;
    pathOpen = true;
  });

  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", `0 0 ${width} ${height}`);
  svg.setAttribute("preserveAspectRatio", "none");
  svg.setAttribute("role", "img");
  const failures = samples.filter((request) => !isRequestSuccess(request)).length;
  svg.setAttribute("aria-label", `最近 ${samples.length} 条请求的首字延迟趋势，${failures} 条失败`);
  if (pathData) appendSVG(svg, "path", { d: pathData, class: "sparkline-line", fill: "none" });

  samples.forEach((request, index) => {
    if (isRequestSuccess(request) && index !== samples.length - 1) return;
    const value = values[index];
    appendSVG(svg, "circle", {
      cx: xAt(index).toFixed(1),
      cy: (value == null ? height - padding : yAt(value)).toFixed(1),
      r: isRequestSuccess(request) ? "2.3" : "3.1",
      class: isRequestSuccess(request) ? "sparkline-point" : "sparkline-point is-failure",
    });
  });
  container.append(svg);
  return container;
}

function renderGroups(groups) {
  const active = groups.filter((group) => group.enabled && group.active).length;
  elements.groupsMeta.textContent = `${active} 个参与检测 / ${groups.length} 个静态 Group · #数字为 Sub2API Group ID`;
  if (groups.length === 0) {
    elements.groupGrid.replaceChildren(emptyState("暂无 Group 数据"));
    return;
  }
  elements.groupGrid.replaceChildren(...groups.map(groupRow));
}

function groupRow(group) {
  const meta = groupStateMeta(group);
  const groupKey = String(group.id);
  const row = el("article", "group-row");
  row.classList.toggle("is-disabled", !group.enabled);
  row.classList.toggle("is-inactive", Boolean(group.enabled && !group.active));

  const groupID = textEl("span", "group-id", `#${displayValue(group.id)}`);
  groupID.title = "Sub2API Group ID；模型请求会作为 X-Gateway-Group-ID 发送";
  const identity = node("div", "group-identity", [
    node("div", "group-title-row", [textEl("h3", "", group.display_name || group.name || "未命名 Group"), groupID]),
    textEl("span", "group-platform", group.platform || "平台未报告"),
  ]);

  const status = node("div", "group-row-status", [textEl("span", `status-badge tone-${meta.tone}`, meta.label)]);
  const publishedMetric = groupMetric("已发布模型", `${finiteNumber(group.published_count)} / ${finiteNumber(group.enabled_model_count)}`, "", "published");
  const refreshMetric = groupMetric("目录刷新", formatDateTime(group.last_success_at), "", "refresh");
  const requestMeta = requestOutcomeMeta(group.last_request);
  const requestMetric = groupMetric(
    "最近实测",
    group.last_request ? `HTTP ${displayValue(group.last_request.status)} · ${formatDuration(group.last_request.total_ms)}` : "暂无记录",
    requestMeta.tone,
    "request",
  );

  const viewModels = el("button", "button button-quiet group-model-link");
  viewModels.type = "button";
  viewModels.append(textEl("span", "", "查看模型"), iconElement("arrow-right"));
  viewModels.setAttribute("aria-label", `查看 ${group.display_name || group.name || `Group ${group.id}`} 的模型`);
  viewModels.addEventListener("click", () => jumpToGroupModels(group));

  const controlKey = groupControlKey(group.id);
  const groupSwitch = publishSwitch({
    checked: Boolean(group.enabled),
    pending: state.pendingControls.has(controlKey),
    label: `${group.display_name || group.name || `Group ${group.id}`} 通路`,
    onChange: (enabled) => updateGroupEnabled(group, enabled),
  });

  const main = node("div", "group-row-main", [
    identity,
    status,
    publishedMetric,
    refreshMetric,
    requestMetric,
    node("div", "group-actions", [viewModels, groupSwitch]),
  ]);

  const diagnostics = el("details", "group-diagnostics");
  diagnostics.open = state.expandedGroups.has(groupKey);
  const diagnosticsSummary = node("summary", "group-diagnostics-toggle", [
    textEl("span", "", "诊断详情"),
    iconElement("chevron-down", "disclosure-icon"),
  ]);
  const detailGrid = el("dl", "group-detail-grid");
  const discovered = finiteNumber(group.discovered_count);
  const whitelist = finiteNumber(group.whitelist_count);
  const enabledModels = finiteNumber(group.enabled_model_count);
  const requestOutcome = requestOutcomeMeta(group.last_request);
  detailGrid.append(
    detailRow("访问密钥", group.key_configured ? "已配置" : "未配置", group.key_configured ? "success" : "danger"),
    detailRow("模型配置", `${enabledModels} 启用 / ${whitelist} 白名单`),
    detailRow("上游发现", `${discovered} / ${whitelist}`),
    detailRow("目录状态", groupDirectoryStateText(group), meta.tone),
    detailRow("最近尝试", formatDateTime(group.last_attempt_at)),
    detailRow("最近成功", formatDateTime(group.last_success_at)),
    detailRow("最近实测", requestOutcome.label, requestOutcome.tone),
  );
  diagnostics.append(diagnosticsSummary, detailGrid);
  if (group.last_error) {
    const error = textEl("p", "group-error", groupErrorText(group.last_error));
    error.title = group.last_error;
    diagnostics.append(error);
  }
  diagnostics.append(groupLastRequest(group.last_request));
  diagnostics.addEventListener("toggle", () => {
    if (diagnostics.open) state.expandedGroups.add(groupKey);
    else state.expandedGroups.delete(groupKey);
  });

  row.append(main, diagnostics);
  return row;
}

function groupMetric(label, value, tone = "", kind = "") {
  const className = kind ? `group-metric group-metric-${kind}` : "group-metric";
  return node("div", className, [
    textEl("span", "group-metric-label", label),
    textEl("span", tone ? `group-metric-value tone-${tone}` : "group-metric-value", value),
  ]);
}

function jumpToGroupModels(group) {
  state.modelView = "all";
  elements.routeSearch.value = "";
  elements.groupFilter.value = String(group.id);
  elements.routeStatusFilter.value = "all";
  updateModelViewTabs();
  renderRoutes();
  const target = document.getElementById("models") || elements.routesBody.closest("section");
  target?.scrollIntoView({ behavior: prefersReducedMotion() ? "auto" : "smooth", block: "start" });
  window.setTimeout(() => elements.routeSearch.focus({ preventScroll: true }), prefersReducedMotion() ? 0 : 220);
}

function groupControlKey(id) {
  return `group:${id}`;
}

function modelControlKey(groupID, model) {
  return `model:${groupID}:${model}`;
}

function publishSwitch({ checked, pending, label, onChange }) {
  const button = el("button", "publish-switch");
  button.type = "button";
  button.setAttribute("role", "switch");
  button.setAttribute("aria-checked", String(Boolean(checked)));
  button.setAttribute("aria-label", `${label}：${checked ? "开启" : "关闭"}`);
  button.classList.toggle("is-on", Boolean(checked));
  button.classList.toggle("is-pending", Boolean(pending));
  button.disabled = Boolean(pending);
  const track = el("span", "toggle-track");
  track.setAttribute("aria-hidden", "true");
  track.append(el("span", "toggle-thumb"));
  button.append(track, textEl("span", "toggle-label", pending ? "保存中" : checked ? "开启" : "关闭"));
  button.addEventListener("click", () => onChange(!checked));
  return button;
}

async function updateGroupEnabled(group, enabled) {
  const controlKey = groupControlKey(group.id);
  if (state.pendingControls.has(controlKey)) return;
  state.pendingControls.add(controlKey);
  renderGroups(state.overview?.groups ?? []);
  try {
    const result = await postJSON(API.groupEnabled(group.id), { enabled });
    const name = group.display_name || group.name || `Group ${group.id}`;
    const action = enabled ? "开启" : "关闭";
    if (result.status === "applied_refresh_failed") {
      showToast(`${name} 已${action}，但目录刷新失败；已保存设置`, "warning");
    } else {
      showToast(`${name} 已${action}，当前发布 ${finiteNumber(result.model_count)} 个模型`, "success");
    }
    invalidateClientConfig({ resetFingerprint: true });
    await updateDashboard({ force: true });
  } catch (error) {
    showToast(`Group 设置保存失败：${errorMessage(error)}`, "danger");
  } finally {
    state.pendingControls.delete(controlKey);
    renderGroups(state.overview?.groups ?? []);
  }
}

async function updateModelEnabled(route, enabled) {
  const controlKey = modelControlKey(route.group_id, route.model);
  if (state.pendingControls.has(controlKey)) return;
  state.pendingControls.add(controlKey);
  renderRoutes();
  try {
    const result = await postJSON(API.modelEnabled, {
      group_id: route.group_id,
      model: route.model,
      enabled,
    });
    const action = enabled ? "发布" : "隐藏";
    if (result.status === "applied_refresh_failed") {
      showToast(`${route.model} 已${action}，但目录刷新失败；已保存设置`, "warning");
    } else {
      showToast(`${route.model} 已${action}，当前发布 ${finiteNumber(result.model_count)} 个模型`, "success");
    }
    invalidateClientConfig({ resetFingerprint: true });
    await updateDashboard({ force: true });
  } catch (error) {
    showToast(`模型设置保存失败：${errorMessage(error)}`, "danger");
  } finally {
    state.pendingControls.delete(controlKey);
    renderRoutes();
  }
}

function detailRow(label, value, tone = "", title = "") {
  const row = el("div", "group-detail-row");
  const valueNode = textEl("dd", tone ? `tone-${tone}` : "", value);
  if (title) valueNode.title = title;
  row.append(textEl("dt", "", label), valueNode);
  return row;
}

function groupLastRequest(request) {
  const footer = el("div", "group-last-request");
  if (!request) {
    footer.textContent = "最近推理：暂无记录";
    return footer;
  }
  footer.textContent = `最近推理：HTTP ${displayValue(request.status)} · ${request.model || "模型未报告"} · ${formatDuration(request.total_ms)} · ${formatDateTime(request.at)}`;
  return footer;
}

function renderGroupFilter(groups) {
  const previous = elements.groupFilter.value;
  const fragment = document.createDocumentFragment();
  fragment.append(option("all", "全部 Group"));
  groups.forEach((group) => {
    fragment.append(option(String(group.id), group.display_name || group.name || `Group ${group.id}`));
  });
  elements.groupFilter.replaceChildren(fragment);
  const values = Array.from(elements.groupFilter.options, (item) => item.value);
  elements.groupFilter.value = values.includes(previous) ? previous : "all";
}

function renderRouteDatalist(routes) {
  elements.routeModels.replaceChildren(...routes.map((route) => option(route.model || "", route.model || "")));
}

function setModelView(value) {
  state.modelView = ["published", "all", "issues"].includes(value) ? value : "published";
  updateModelViewTabs();
  renderRoutes();
}

function updateModelViewTabs() {
  if (!elements.modelViewTabs) return;
  elements.modelViewTabs.querySelectorAll("[data-model-view]").forEach((button) => {
    const active = button.dataset.modelView === state.modelView;
    button.classList.toggle("is-active", active);
    button.setAttribute("aria-pressed", String(active));
  });
}

function renderRoutes() {
  const routes = Array.isArray(state.overview?.routes) ? state.overview.routes : [];
  const groups = new Map((state.overview?.groups ?? []).map((group) => [String(group.id), group]));
  const query = elements.routeSearch.value.trim().toLocaleLowerCase("zh-CN");
  const groupID = elements.groupFilter.value;
  const status = elements.routeStatusFilter.value;

  updateModelViewTabs();
  const filtered = routes.filter((route) => {
    const group = groups.get(String(route.group_id));
    const routeState = routeStateMeta(route, group);
    const haystack = [route.model, route.group_name, route.platform].filter(Boolean).join(" ").toLocaleLowerCase("zh-CN");
    const matchesView = state.modelView === "all"
      || (state.modelView === "published" && route.published)
      || (state.modelView === "issues" && route.group_enabled && route.model_enabled && routeState.category !== "routable");
    return matchesView
      && (!query || haystack.includes(query))
      && (groupID === "all" || String(route.group_id) === groupID)
      && (status === "all" || routeState.category === status);
  });

  const viewLabel = state.modelView === "published" ? "已发布" : state.modelView === "issues" ? "异常" : "全部";
  elements.routeCount.textContent = `显示 ${filtered.length} / ${routes.length} 条映射 · ${viewLabel}视图`;
  if (filtered.length === 0) {
    const message = routes.length
      ? state.modelView === "published" ? "当前筛选下没有已发布模型" : "没有符合筛选条件的模型"
      : "暂无模型映射数据";
    elements.routesBody.replaceChildren(emptyTableRow(7, message));
    return;
  }
  elements.routesBody.replaceChildren(...filtered.map((route) => routeRow(route, groups.get(String(route.group_id)))));
}

function routeRow(route, group) {
  const row = el("tr");
  const routeState = routeStateMeta(route, group);
  const catalog = catalogStateMeta(route.catalog_state);
  const lastRequest = route.last_request;
  const controlKey = modelControlKey(route.group_id, route.model);
  const availabilityBadge = textEl("span", `status-badge tone-${routeState.tone}`, routeState.label);
  if (lastRequest?.at) availabilityBadge.title = `实测时间：${formatDateTime(lastRequest.at)}`;
  row.classList.toggle("is-hidden", !route.group_enabled || !route.model_enabled);
  row.classList.toggle("is-issue", route.group_enabled && route.model_enabled && routeState.category !== "routable");
  row.dataset.model = route.model || "";

  const createModelSwitch = () => publishSwitch({
    checked: Boolean(route.model_enabled),
    pending: state.pendingControls.has(controlKey),
    label: `${route.model} 模型`,
    onChange: (enabled) => updateModelEnabled(route, enabled),
  });
  const modelSwitch = createModelSwitch();
  const groupLabel = route.group_name || group?.display_name || group?.name || "—";
  const groupContext = !route.group_enabled ? "Group 已停用，当前未发布" : `#${displayValue(route.group_id)}`;
  const modelCell = node("div", "cell-content model-cell-content", [
    textEl("span", "model-name model-name-desktop", route.model || "—"),
    modelMobileCard(route, groupLabel, routeState, catalog, createModelSwitch()),
  ]);

  row.append(
    tableCell("模型", modelCell),
    tableCell("目标 Group", node("div", "cell-content", [textEl("span", "", groupLabel), textEl("span", "route-secondary", groupContext)])),
    tableCell("平台", node("div", "cell-content", [textEl("span", "platform-label", route.platform || "—")])),
    tableCell("发布", node("div", "cell-content", [modelSwitch])),
    tableCell("目录", node("div", "cell-content", [textEl("span", `status-badge tone-${catalog.tone}`, catalog.label)])),
    tableCell("可用性", node("div", "cell-content", [availabilityBadge])),
    tableCell("最近请求", routeRequestCell(lastRequest)),
  );
  return row;
}

function routeRequestCell(request) {
  if (!request) return node("div", "cell-content", [textEl("span", "route-secondary", "暂无记录")]);
  const status = statusMeta(request.status, request.error_code);
  return node("div", "cell-content", [
    node("div", "route-primary", [textEl("span", `http-status tone-${status.tone}`, status.label), textEl("span", "timing-value", formatDuration(request.total_ms))]),
    textEl("span", "route-secondary", formatDateTime(request.at)),
  ]);
}

function modelMobileCard(route, groupLabel, routeState, catalog, modelSwitch) {
  const card = el("div", "model-mobile-card");
  const publishState = route.published
    ? { label: "已发布", tone: "success" }
    : { label: "未发布", tone: "neutral" };
  const publishBadge = textEl("span", `status-badge tone-${publishState.tone}`, publishState.label);
  const identity = node("span", "model-mobile-title", [
    textEl("span", "model-name", route.model || "—"),
    textEl("span", "route-secondary", `${groupLabel} · #${displayValue(route.group_id)}`),
  ]);
  const controls = node("div", "model-mobile-controls", [publishBadge, modelSwitch]);
  const details = el("details", "model-mobile-details");
  const summary = node("summary", "model-mobile-summary", [
    textEl("span", "", "运行详情"),
    iconElement("chevron-down", "disclosure-icon"),
  ]);
  const grid = el("dl", "model-mobile-grid");
  grid.append(
    resolveDetail("平台", route.platform || "—"),
    resolveDetail("目录", catalog.label),
    resolveDetail("可用性", routeState.label),
    resolveDetail("最近请求", routeRequestSummary(route.last_request)),
  );
  if (route.last_request?.at) {
    grid.title = `最近实测：${formatDateTime(route.last_request.at)}`;
  }
  details.append(summary, grid);
  card.append(node("div", "model-mobile-head", [identity, controls]), details);
  return card;
}

function routeRequestSummary(request) {
  if (!request) return "暂无记录";
  const status = statusMeta(request.status, request.error_code);
  return `${status.label} · ${formatDuration(request.total_ms)}`;
}

function scheduleResolvePreview() {
  window.clearTimeout(state.resolveTimer);
  state.resolveSequence += 1;
  const model = elements.modelInput.value.trim();
  if (!model) {
    elements.resolveResult.replaceChildren(compactEmptyState("等待解析"));
    return;
  }
  const exact = state.overview?.routes?.some((route) => route.model === model);
  if (!exact) {
    elements.resolveResult.replaceChildren(compactEmptyState("输入精确模型 ID，或点击解析"));
    return;
  }
  state.resolveTimer = window.setTimeout(() => resolveCurrentRoute(false), 280);
}

function resolveRoute(event) {
  event.preventDefault();
  window.clearTimeout(state.resolveTimer);
  state.resolveTimer = 0;
  void resolveCurrentRoute(true);
}

async function resolveCurrentRoute(explicit) {
  const form = new FormData(elements.resolveForm);
  const model = String(form.get("model") || "").trim();
  const endpoint = String(form.get("endpoint") || "/v1/responses");
  if (!model) return;

  const sequence = ++state.resolveSequence;
  if (explicit) {
    state.explicitResolveSequence = sequence;
    setButtonBusy(elements.resolveButton, true, "解析中");
  }
  elements.resolveResult.replaceChildren(loadingState("正在解析模型映射"));
  try {
    const result = await postJSON(API.resolve, { model, endpoint });
    if (sequence === state.resolveSequence) renderResolveResult(result);
  } catch (error) {
    if (sequence === state.resolveSequence) elements.resolveResult.replaceChildren(errorState(errorMessage(error)));
  } finally {
    if (explicit && state.explicitResolveSequence === sequence) {
      state.explicitResolveSequence = 0;
      setButtonBusy(elements.resolveButton, false, "解析");
    }
  }
}

function renderResolveResult(result) {
  const meta = resolveStateMeta(result);
  const group = result.group ?? {};
  const header = el("div", "resolve-result-header");
  const title = el("div", "resolve-result-title");
  title.append(
    textEl("h3", "", JSON.stringify(String(result.model ?? elements.modelInput.value ?? ""))),
    textEl("p", "", endpointLabel(result.endpoint)),
  );
  header.append(title, textEl("span", `status-badge tone-${meta.tone}`, meta.label));

  const grid = el("dl", "resolve-grid");
  grid.append(
    resolveDetail("目标 Group", group.display_name || group.name || result.group_name || "—"),
    resolveDetail("Group ID", displayValue(group.id ?? result.group_id)),
    resolveDetail("上游路径", result.upstream_path || "—"),
    resolveDetail("平台", group.platform || result.platform || "—"),
    resolveDetail("访问密钥", result.matched ? (result.key_configured ? "已配置" : "未配置") : "不适用"),
    resolveDetail("模型目录", catalogStateMeta(result.catalog_state).label),
    resolveDetail("匹配结果", result.matched ? "精确匹配" : "未匹配"),
    resolveDetail("兼容性处理", compatibilityText(result.compatibility_filter)),
  );
  const children = [header, grid];
  if (result.reason) children.push(textEl("p", "resolve-reason", reasonText(result.reason)));
  elements.resolveResult.replaceChildren(...children);
}

function resolveDetail(label, value) {
  const item = el("div");
  item.append(textEl("dt", "", label), textEl("dd", "", value));
  return item;
}

function renderRequests(metrics) {
  const requests = state.requests;
  elements.requestsMeta.textContent = requests.length > 0 ? `最近 ${requests.length} 条内存记录` : "暂无内存请求记录";
  renderRequestMetrics(metrics);
  if (requests.length === 0) {
    elements.requestsBody.replaceChildren(emptyTableRow(8, "暂无请求记录"));
    return;
  }
  elements.requestsBody.replaceChildren(...requests.map((request) => requestRow(request, metrics)));
}

function renderRequestMetrics(metrics) {
  if (!elements.requestMetrics) return;
  const successValue = metrics.successRate == null ? "—" : `${metrics.successRate}%`;
  elements.requestMetrics.replaceChildren(
    requestMetric("成功率", successValue, `最近 ${metrics.sampleSize} 条`),
    requestMetric("TTFB 中位数", formatDuration(metrics.ttfbMedian), `${metrics.ttfbValues.length} 个有效样本`),
    requestMetric("TTFT 中位数", formatDuration(metrics.ttftMedian), metrics.ttftP95 == null ? "P95 —" : `P95 ${formatDuration(metrics.ttftP95)}`),
    requestMetric("总耗时中位数", formatDuration(metrics.totalMedian), `${metrics.totalValues.length} 个有效样本`),
  );
}

function requestMetric(label, value, detail) {
  return node("div", "request-metric", [
    textEl("span", "request-metric-label", label),
    textEl("strong", "request-metric-value", value),
    textEl("span", "request-metric-detail", detail),
  ]);
}

function requestRow(request, metrics) {
  const row = el("tr");
  const status = statusMeta(request.status, request.error_code);
  const hasGroup = Number.isFinite(Number(request.group_id)) && Number(request.group_id) > 0;
  const groupName = request.group_name || (hasGroup ? `Group ${request.group_id}` : "未路由");
  const groupReference = hasGroup ? `${request.platform || "—"} · #${request.group_id}` : "尚未选择上游 Group";
  const failed = !isRequestSuccess(request);
  const slow = metrics.ttftP95 != null
    && metrics.ttftValues.length >= 5
    && validMetric(request.ttft_ms) != null
    && Number(request.ttft_ms) >= metrics.ttftP95;
  row.classList.toggle("is-failure", failed);
  row.classList.toggle("is-slow", !failed && slow);

  const statusWrap = el("div", "cell-content");
  statusWrap.append(textEl("span", `http-status tone-${status.tone}`, status.label));
  const diagnostic = requestDiagnosticLabel(request);
  if (diagnostic) statusWrap.append(textEl("span", "request-secondary", diagnostic));
  if (request.error_code) statusWrap.append(textEl("span", "request-secondary", request.error_code));

  const firstCellContent = node("div", "cell-content", [
    textEl("span", "request-time", formatDateTime(request.at)),
    textEl("span", "request-id", `请求 ID · ${request.request_id || "—"}`),
    requestMobileDetails(request, groupName),
  ]);

  row.append(
    tableCell("时间 / 请求", firstCellContent),
    tableCell("端点 / 模型", node("div", "cell-content", [
      textEl("span", "request-model", request.model || "—"),
      textEl("span", "request-secondary", `${endpointLabel(request.endpoint)} · ${formatRequestBytes(request.request_bytes)}`),
    ])),
    tableCell("Group", node("div", "cell-content", [
      textEl("span", "", groupName),
      textEl("span", "request-secondary", groupReference),
    ])),
    tableCell("状态", statusWrap),
    tableCell("流式", node("div", "cell-content", [textEl("span", "stream-value", request.stream ? "是" : "否")])),
    tableCell("TTFB", node("div", "cell-content", [textEl("span", "timing-value", formatDuration(request.ttfb_ms))])),
    tableCell("TTFT", node("div", "cell-content", [textEl("span", "timing-value", formatDuration(request.ttft_ms))])),
    tableCell("总耗时", node("div", "cell-content", [textEl("span", "timing-value", formatDuration(request.total_ms))])),
  );
  return row;
}

function requestMobileDetails(request, groupName) {
  const details = el("details", "request-mobile-details");
  const status = statusMeta(request.status, request.error_code);
  const summary = node("summary", "request-mobile-summary", [
    node("span", "request-mobile-primary", [
      textEl("span", "request-model", request.model || "—"),
      textEl("span", "request-secondary", Number(request.group_id) > 0 ? `${groupName} · #${request.group_id}` : groupName),
    ]),
    textEl("span", `http-status tone-${status.tone}`, status.label),
    node("span", "request-mobile-timings", [
      textEl("span", "timing-value", `TTFT ${formatDuration(request.ttft_ms)}`),
      textEl("span", "request-secondary", `总计 ${formatDuration(request.total_ms)}`),
    ]),
    iconElement("chevron-down", "disclosure-icon"),
  ]);
  const grid = el("dl", "request-mobile-grid");
  grid.append(
    resolveDetail("模型", request.model || "—"),
    resolveDetail("TTFB", formatDuration(request.ttfb_ms)),
    resolveDetail("平台", request.platform || "—"),
    resolveDetail("端点", endpointLabel(request.endpoint)),
    resolveDetail("流式", request.stream ? "是" : "否"),
    resolveDetail("请求体", formatRequestBytes(request.request_bytes)),
    resolveDetail("错误定位", requestDiagnosticLabel(request) || "—"),
    resolveDetail("Request ID", request.request_id || "—"),
  );
  details.append(summary, grid);
  return details;
}

function requestDiagnosticLabel(request) {
  if (!request?.error_code) return "";
  const source = request.error_source || "gateway";
  const phase = request.error_phase || "proxy";
  return `${source} / ${phase}`;
}

function formatRequestBytes(value) {
  const bytes = Number(value);
  if (!Number.isFinite(bytes) || bytes < 0) return "—";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MiB`;
}

function requestMetrics(requests) {
  const sampleSize = requests.length;
  const successCount = requests.filter(isRequestSuccess).length;
  const failureCount = sampleSize - successCount;
  const ttfbValues = metricValues(requests, "ttfb_ms");
  const ttftValues = metricValues(requests, "ttft_ms");
  const totalValues = metricValues(requests, "total_ms");
  return {
    sampleSize,
    successCount,
    failureCount,
    successRate: sampleSize > 0 ? Math.round((successCount / sampleSize) * 100) : null,
    ttfbValues,
    ttftValues,
    totalValues,
    ttfbMedian: median(ttfbValues),
    ttftMedian: median(ttftValues),
    ttftP95: percentileNearestRank(ttftValues, 0.95),
    totalMedian: median(totalValues),
  };
}

function metricValues(requests, key) {
  return requests.map((request) => validMetric(request[key])).filter((value) => value != null);
}

function validMetric(value) {
  if (value == null || value === "") return null;
  const number = Number(value);
  return Number.isFinite(number) && number >= 0 ? number : null;
}

function median(values) {
  if (values.length === 0) return null;
  const sorted = [...values].sort((a, b) => a - b);
  const middle = Math.floor(sorted.length / 2);
  return sorted.length % 2 === 0 ? (sorted[middle - 1] + sorted[middle]) / 2 : sorted[middle];
}

function percentileNearestRank(values, percentile) {
  if (values.length === 0) return null;
  const sorted = [...values].sort((a, b) => a - b);
  const rank = Math.max(1, Math.ceil(percentile * sorted.length));
  return sorted[rank - 1];
}

function isRequestSuccess(request) {
  const status = Number(request?.status);
  return Number.isFinite(status) && status >= 200 && status < 300 && !request?.error_code;
}

function requestRefresh() {
  if (!state.refreshing) refreshCatalog();
}

async function refreshCatalog() {
  if (state.refreshing) return;
  state.refreshing = true;
  elements.routeTopology.classList.add("is-refreshing");
  setButtonBusy(elements.refreshButton, true, "刷新中");
  try {
    const result = await postJSON(API.refresh, {});
    const modelCount = finiteNumber(result.model_count);
    const failedGroups = Array.isArray(result.groups)
      ? result.groups.filter((group) => group.active && !group.directory_fetch_ok).length
      : 0;
    if (result.status === "partial") {
      showToast(`目录已刷新，共 ${modelCount} 个模型；${failedGroups} 个启用 Group 刷新失败或使用缓存`, "warning");
    } else if (result.status === "idle") {
      showToast("当前没有启用的通路", "info");
    } else {
      showToast(`目录刷新完成，共 ${modelCount} 个模型`, "success");
    }
    await updateDashboard({ force: true });
  } catch (error) {
    showToast(`目录刷新失败：${errorMessage(error)}`, "danger");
  } finally {
    state.refreshing = false;
    elements.routeTopology.classList.remove("is-refreshing");
    setButtonBusy(elements.refreshButton, false, "刷新目录");
  }
}

function setButtonBusy(button, busy, label) {
  button.disabled = busy;
  button.classList.toggle("is-busy", busy);
  button.setAttribute("aria-busy", String(busy));
  const labelNode = button.querySelector(".button-label") || button.querySelector("span");
  if (labelNode) labelNode.textContent = label;
}

function showConnectionBanner(message) {
  elements.connectionMessage.textContent = `${message}。当前显示上次数据。`;
  elements.connectionBanner.hidden = false;
}

function hideConnectionBanner() {
  elements.connectionBanner.hidden = true;
}

function setLiveState(mode) {
  elements.liveIndicator.classList.toggle("is-updating", mode === "updating");
  elements.liveIndicator.classList.toggle("is-offline", mode === "offline");
  const text = elements.liveIndicator.querySelector("span:last-child");
  if (text) text.textContent = mode === "updating" ? "正在更新" : mode === "offline" ? "更新中断" : "15 秒自动更新";
}

function showToast(message, tone = "info") {
  const toast = el("div", `toast tone-${tone}`);
  toast.setAttribute("role", tone === "danger" ? "alert" : "status");
  toast.append(iconForTone(tone), textEl("span", "", message));
  elements.toastRegion.append(toast);
  window.setTimeout(() => toast.remove(), 4_500);
}

function iconForTone(tone) {
  const names = {
    success: "circle-check-big",
    danger: "circle-x",
    warning: "triangle-alert",
    info: "info",
  };
  return iconElement(names[tone] || "info");
}

function gatewayStateMeta(status, ready, activeGroups = [], availableGroups = []) {
  if (activeGroups.length === 0) return { label: "当前没有启用的通路", tone: "neutral" };
  if (!ready || availableGroups.length === 0) return { label: "尚未就绪", tone: "danger" };
  if (availableGroups.length < activeGroups.length) return { label: "部分通路异常", tone: "warning" };
  const value = String(status || "").toLowerCase();
  if (["failed", "error", "unhealthy"].includes(value)) return { label: "运行异常", tone: "danger" };
  return { label: "运行正常", tone: "success" };
}

function catalogStateMeta(value, partial = false) {
  const stateValue = String(value || "").toLowerCase();
  if (partial || stateValue === "partial") return { label: "部分可用", tone: "warning" };
  if (["ready", "ok", "healthy", "fresh", "available"].includes(stateValue)) return { label: "目录正常", tone: "success" };
  if (["refreshing", "loading", "warming"].includes(stateValue)) return { label: "正在刷新", tone: "info" };
  if (stateValue === "disabled") return { label: "已关闭", tone: "neutral" };
  if (["inactive", "idle"].includes(stateValue)) return { label: "暂无发布模型", tone: "neutral" };
  if (["stale", "degraded", "retained", "expired"].includes(stateValue)) return { label: stateValue === "expired" ? "目录已过期" : "缓存可用", tone: "warning" };
  if (["failed", "error", "unavailable", "empty"].includes(stateValue)) return { label: "目录不可用", tone: "danger" };
  return { label: value || "状态未知", tone: "neutral" };
}

function groupIsAvailable(group) {
  return Boolean(group.enabled && group.active && group.key_configured && group.cached_available && finiteNumber(group.published_count) > 0);
}

function groupStateMeta(group) {
  if (!group.enabled) return { label: "已停用", tone: "neutral" };
  if (!group.active) return { label: "没有发布模型", tone: "neutral" };
  if (!group.key_configured) return { label: "缺少密钥", tone: "danger" };
  if (!group.cached_available) {
    if (group.last_error === "upstream_http_401") return { label: "上游已拒绝", tone: "danger" };
    return { label: "目录不可用", tone: "danger" };
  }
  const catalog = catalogStateMeta(group.catalog_state);
  if (catalog.tone === "danger") return { label: "通路异常", tone: "danger" };
  if (group.last_error || catalog.tone === "warning") return { label: "缓存可发布", tone: "warning" };
  if (catalog.tone === "info") return { label: "正在刷新", tone: "info" };
  if (finiteNumber(group.discovered_count) > 0) return { label: "目录可发布", tone: "success" };
  return { label: "等待目录", tone: "neutral" };
}

function groupDirectoryStateText(group) {
  if (!group.enabled) return "已停用，不参与目录刷新和健康统计";
  if (!group.active) return "没有启用的发布模型";
  if (group.retained_after_error) {
    return group.last_error === "upstream_http_401" ? "上游已拒绝 · 缓存保留" : "刷新失败 · 缓存保留";
  }
  if (group.last_error === "upstream_http_401") return "上游已拒绝";
  return catalogStateMeta(group.catalog_state).label;
}

function groupErrorText(value) {
  const labels = {
    upstream_http_401: "目录访问被拒绝（常见于分组停用或 Key 失效）",
    upstream_http_403: "目录访问被禁止（请检查分组权限与 Key）",
    upstream_timeout: "目录请求超时",
  };
  return labels[value] || value;
}

function routeStateMeta(route, group) {
  if (!route.group_enabled) return { label: "Group 已停用", tone: "neutral", category: "hidden" };
  if (!route.model_enabled) return { label: "已隐藏", tone: "neutral", category: "hidden" };
  if (!route.configured) return { label: "未配置", tone: "danger", category: "blocked" };
  if (!group || !group.key_configured) return { label: "缺少密钥", tone: "danger", category: "blocked" };
  if (!group.cached_available) return { label: "不可发布", tone: "danger", category: "blocked" };
  const catalog = catalogStateMeta(route.catalog_state);
  if (catalog.tone === "danger") return { label: "不可发布", tone: "danger", category: "blocked" };
  if (!route.discovered) return { label: "目录未发现", tone: "danger", category: "blocked" };
  const requestMeta = requestOutcomeMeta(route.last_request);
  if (requestMeta.category === "success") return { label: "实测可用", tone: "success", category: "routable" };
  if (["attention", "stale_success", "failed"].includes(requestMeta.category)) {
    return { label: requestMeta.label, tone: "warning", category: "attention" };
  }
  if (catalog.tone === "warning") return { label: "缓存可发布 · 待实测", tone: "warning", category: "attention" };
  if (catalog.tone === "info") return { label: "等待刷新", tone: "info", category: "attention" };
  return { label: "待实测", tone: "neutral", category: "attention" };
}

function resolveStateMeta(result) {
  if (result.routable) return { label: "映射可用", tone: "success" };
  if (result.matched) return { label: "映射暂不可用", tone: "warning" };
  return { label: "未匹配", tone: "danger" };
}

function statusMeta(value, errorCode = "") {
  const status = Number(value);
  if (!Number.isFinite(status) || status <= 0) return { label: displayValue(value), tone: "neutral" };
  if (errorCode) return { label: String(status), tone: "danger" };
  if (status >= 200 && status < 300) return { label: String(status), tone: "success" };
  if (status >= 300 && status < 400) return { label: String(status), tone: "warning" };
  if (status >= 400 && status < 500) return { label: String(status), tone: "warning" };
  return { label: String(status), tone: "danger" };
}

function requestOutcomeMeta(request) {
  if (!request) return { label: "未实测", tone: "neutral", category: "unknown" };
  const status = Number(request.status);
  const testedAt = Date.parse(request.at);
  const age = Number.isFinite(testedAt) ? Math.max(0, Date.now() - testedAt) : Infinity;
  const fresh = age <= REQUEST_TEST_FRESHNESS_MS;
  const redirected = !request.error_code && status >= 300 && status < 400;
  const succeeded = isRequestSuccess(request);
  if (redirected && fresh) return { label: `最近实测需关注 · HTTP ${status}`, tone: "warning", category: "attention" };
  if (redirected) return { label: "历史重定向 · 待复测", tone: "warning", category: "attention" };
  if (succeeded && fresh) return { label: `最近实测通过 · HTTP ${status}`, tone: "success", category: "success" };
  if (succeeded) return { label: "历史通过 · 待复测", tone: "warning", category: "stale_success" };
  if (fresh) return { label: `最近实测失败 · HTTP ${displayValue(request.status)}`, tone: "danger", category: "failed" };
  return { label: "历史失败 · 待复测", tone: "warning", category: "failed" };
}

function compatibilityText(value) {
  if (value == null || value === false || value === "") return "未应用";
  if (value === true) return "已应用";
  if (typeof value === "string") {
    if (value === "anthropic_hosted_search") return "移除不兼容的 Anthropic 托管搜索工具";
    return value;
  }
  if (typeof value === "object") {
    if (typeof value.label === "string") return value.label;
    if (typeof value.name === "string") return value.name;
    if (typeof value.applied === "boolean") return value.applied ? "已应用" : "未应用";
  }
  return String(value);
}

function endpointLabel(endpoint) {
  if (endpoint === "responses" || endpoint === "/v1/responses") return "Responses";
  if (endpoint === "chat_completions" || endpoint === "/v1/chat/completions") return "Chat Completions";
  return endpoint || "—";
}

function reasonText(reason) {
  const labels = {
    model_not_configured: "模型未配置映射",
    group_disabled: "目标 Group 已在 Model Bridge 中停用",
    model_disabled: "模型已在 Model Bridge 中隐藏",
    group_key_missing: "目标 Group 未配置访问密钥",
    model_not_in_catalog: "模型未出现在当前上游目录",
    group_unavailable: "目标 Group 当前不可用",
  };
  if (labels[reason]) return labels[reason];
  return /^[a-z0-9_]+$/.test(reason) ? "模型映射条件未满足" : reason;
}

function formatDateTime(value) {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime()) || date.getUTCFullYear() <= 1) return "—";
  return dateTimeFormatter.format(date);
}

function formatDuration(value) {
  const number = validMetric(value);
  if (number == null) return "—";
  return `${Math.round(number).toLocaleString("zh-CN")} ms`;
}

function finiteNumber(value) {
  const number = Number(value);
  return Number.isFinite(number) ? number : 0;
}

function displayValue(value) {
  return value == null || value === "" ? "—" : String(value);
}

function responseMessage(payload) {
  if (!payload || typeof payload !== "object") return "";
  if (typeof payload.message === "string") return payload.message;
  if (typeof payload.error === "string") return payload.error;
  if (typeof payload.error?.message === "string") return payload.error.message;
  return "";
}

function errorMessage(error) {
  if (error instanceof Error && error.message) return error.message;
  return "请求失败";
}

function prefersReducedMotion() {
  return window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false;
}

function el(tag, className = "") {
  const element = document.createElement(tag);
  if (className) element.className = className;
  return element;
}

function textEl(tag, className, text) {
  const element = el(tag, className);
  element.textContent = displayValue(text);
  return element;
}

function node(tag, className, children = []) {
  const element = el(tag, className);
  element.append(...children);
  return element;
}

function option(value, label) {
  const item = document.createElement("option");
  item.value = value;
  item.textContent = label;
  return item;
}

function tableCell(label, content) {
  const cell = el("td");
  cell.dataset.label = label;
  cell.append(textEl("span", "mobile-cell-label", label), content);
  return cell;
}

function updateMonitorLink(value) {
  try {
    const href = String(value ?? "").trim();
    if (!href) throw new Error("missing URL");
    const target = new URL(href, window.location.origin);
    if (!["http:", "https:"].includes(target.protocol)) throw new Error("unsupported protocol");
    elements.monitorLink.href = target.href;
    elements.monitorLink.hidden = false;
  } catch {
    elements.monitorLink.removeAttribute("href");
    elements.monitorLink.hidden = true;
  }
}

function emptyTableRow(colspan, message) {
  const row = el("tr", "empty-row");
  const cell = el("td");
  cell.colSpan = colspan;
  cell.textContent = message;
  row.append(cell);
  return row;
}

function emptyState(message) {
  const stateNode = el("div", "empty-state");
  stateNode.append(textEl("p", "", message));
  return stateNode;
}

function compactEmptyState(message) {
  const stateNode = emptyState(message);
  stateNode.classList.add("compact-empty");
  return stateNode;
}

function loadingState(message) {
  const stateNode = el("div", "empty-state");
  stateNode.append(el("span", "spinner"), textEl("p", "", message));
  return stateNode;
}

function errorState(message) {
  const stateNode = el("div", "empty-state");
  stateNode.append(iconForTone("danger"), textEl("p", "", `解析失败：${message}`));
  return stateNode;
}

function iconElement(name, className = "") {
  return window.RouterIcons.create(name, { className });
}

function appendSVG(svg, tag, attributes) {
  const item = document.createElementNS("http://www.w3.org/2000/svg", tag);
  Object.entries(attributes).forEach(([key, value]) => item.setAttribute(key, value));
  svg.append(item);
  return item;
}
