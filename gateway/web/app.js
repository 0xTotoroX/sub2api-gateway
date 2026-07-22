"use strict";

const POLL_INTERVAL_MS = 15_000;
const REQUEST_TEST_FRESHNESS_MS = 60 * 60 * 1000;

const API = Object.freeze({
  overview: "/admin/api/overview",
  requests: "/admin/api/requests?limit=100",
  resolve: "/admin/api/resolve",
  refresh: "/admin/api/refresh",
  clientConfig: "/admin/api/client-config",
  groupEnabled: (id) => `/admin/api/groups/${encodeURIComponent(id)}/enabled`,
  modelEnabled: "/admin/api/models/enabled",
});

const elements = {};
const state = {
  overview: null,
  requests: [],
  polling: false,
  refreshing: false,
  resolving: false,
  lastSuccessfulPoll: null,
  clientConfig: null,
  pendingControls: new Set(),
};

const dateTimeFormatter = new Intl.DateTimeFormat("zh-CN", {
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
});

document.addEventListener("DOMContentLoaded", init);

function init() {
  cacheElements();
  bindEvents();
  loadClientConfig();
  updateDashboard();
  window.setInterval(updateDashboard, POLL_INTERVAL_MS);
}

function cacheElements() {
  [
    "headerMeta",
    "monitorLink",
    "connectionBanner",
    "connectionMessage",
    "retryButton",
    "refreshButton",
    "overviewTimestamp",
    "liveIndicator",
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
    "toastRegion",
  ].forEach((id) => {
    elements[id] = document.getElementById(id);
  });
}

function bindEvents() {
  elements.retryButton.addEventListener("click", updateDashboard);
  elements.refreshButton.addEventListener("click", requestRefresh);
  elements.routeSearch.addEventListener("input", renderRoutes);
  elements.groupFilter.addEventListener("change", renderRoutes);
  elements.routeStatusFilter.addEventListener("change", renderRoutes);
  elements.resolveForm.addEventListener("submit", resolveRoute);
  elements.toggleTokenButton.addEventListener("click", toggleClientToken);
  elements.copyBaseURLButton.addEventListener("click", () => copyClientValue("base_url", "Base URL"));
  elements.copyAPIKeyButton.addEventListener("click", () => copyClientValue("api_key", "API Key"));
  elements.copyFullConfigButton.addEventListener("click", copyFullClientConfig);
  elements.importCCSwitchButton.addEventListener("click", importCCSwitchProvider);
}

async function updateDashboard() {
  if (state.polling) return;
  state.polling = true;
  setLiveState("updating");

  const [overviewResult, requestsResult] = await Promise.allSettled([
    getJSON(API.overview),
    getJSON(API.requests),
  ]);

  const failures = [];
  if (overviewResult.status === "fulfilled") {
    state.overview = overviewResult.value;
    renderOverview();
  } else {
    failures.push(`运行状态：${errorMessage(overviewResult.reason)}`);
  }

  if (requestsResult.status === "fulfilled") {
    const payload = requestsResult.value;
    state.requests = Array.isArray(payload?.data) ? payload.data : [];
    renderRequests();
  } else {
    failures.push(`请求记录：${errorMessage(requestsResult.reason)}`);
  }

  if (failures.length === 0) {
    state.lastSuccessfulPoll = new Date();
    hideConnectionBanner();
    setLiveState("idle");
  } else {
    showConnectionBanner(failures.join("；"));
    setLiveState("offline");
  }

  state.polling = false;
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
  const headers = {
    Accept: "application/json",
    "Content-Type": "application/json",
    "X-Gateway-Admin": "dashboard",
  };

  const response = await fetch(url, {
    method: "POST",
    headers,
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

async function loadClientConfig() {
  elements.clientConfigPanel.setAttribute("aria-busy", "true");
  elements.clientConfigStatus.textContent = "正在读取 Gateway 客户端配置";
  elements.clientConfigStatus.className = "client-config-status";

  try {
    state.clientConfig = await postJSON(API.clientConfig, {});
    renderClientConfig();
  } catch (error) {
    state.clientConfig = null;
    elements.clientConfigPanel.setAttribute("aria-busy", "false");
    elements.clientConfigStatus.textContent = `读取失败：${errorMessage(error)}`;
    elements.clientConfigStatus.className = "client-config-status tone-danger";
    setClientConfigButtons(false);
  }
}

function renderClientConfig() {
  const config = state.clientConfig ?? {};
  elements.providerName.value = config.provider_name || "—";
  elements.clientBaseURL.value = config.base_url || "—";
  elements.clientAPIKey.type = "password";
  elements.clientAPIKey.value = config.api_key || "";
  elements.clientDefaultModel.value = config.default_model || "—";
  elements.clientWireAPI.value = config.wire_api || "—";
  elements.clientWebSockets.value = String(Boolean(config.supports_websockets));
  elements.toggleTokenButton.textContent = "显示";
  elements.toggleTokenButton.setAttribute("aria-pressed", "false");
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
  const showing = elements.clientAPIKey.type === "text";
  elements.clientAPIKey.type = showing ? "password" : "text";
  elements.toggleTokenButton.textContent = showing ? "显示" : "隐藏";
  elements.toggleTokenButton.setAttribute("aria-pressed", String(!showing));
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
    name: config.provider_name || "Sub2API Router",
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

function renderOverview() {
  const overview = state.overview ?? {};
  renderSummary(overview);
  renderGroups(Array.isArray(overview.groups) ? overview.groups : []);
  renderGroupFilter(Array.isArray(overview.groups) ? overview.groups : []);
  renderRouteDatalist(Array.isArray(overview.routes) ? overview.routes : []);
  renderRoutes();

  const generatedAt = formatDateTime(overview.generated_at);
  elements.overviewTimestamp.textContent = `状态生成于 ${generatedAt}`;
  elements.headerMeta.textContent = `${overview.gateway?.upstream_url || "上游未报告"} · 更新 ${generatedAt}`;
  updateMonitorLink(overview.gateway?.monitor_url);
}

function renderSummary(overview) {
  const gateway = overview.gateway ?? {};
  const catalog = overview.catalog ?? {};
  const traffic = overview.traffic ?? {};
  const gatewayState = gatewayStateMeta(gateway.status, gateway.ready);
  const catalogState = catalogStateMeta(catalog.state, catalog.partial);
  const sampleSize = finiteNumber(traffic.sample_size);
  const successCount = finiteNumber(traffic.success_count);
  const errorCount = finiteNumber(traffic.error_count);
  const successRate = sampleSize > 0 ? Math.round((successCount / sampleSize) * 100) : null;
  const activeGroups = finiteNumber(gateway.active_groups);
  const availableGroups = finiteNumber(gateway.available_groups);
  const disabledGroups = finiteNumber(gateway.disabled_groups);
  const groupsTone = activeGroups === 0 ? "neutral" : availableGroups === activeGroups ? "success" : "warning";
  const trafficTone = sampleSize === 0 ? "neutral" : errorCount > 0 ? "warning" : "success";

  elements.summaryStrip.replaceChildren(
    summaryItem("Gateway", gatewayState.label, gatewayState.tone, gateway.upstream_url || "上游地址未报告"),
    summaryItem("模型目录", `${finiteNumber(catalog.model_count)} 个模型`, catalogState.tone, `${catalogState.label} · 刷新 ${formatDateTime(catalog.refreshed_at)}`),
    summaryItem("Group", `${availableGroups} / ${activeGroups}`, groupsTone, `可用 / 当前发布 · ${disabledGroups} 个已关闭`),
    summaryItem("请求样本", successRate === null ? "暂无请求" : `${successRate}% 成功`, trafficTone, `${sampleSize} 条 · ${errorCount} 条错误`),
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

function renderGroups(groups) {
  const enabled = groups.filter((group) => group.enabled).length;
  elements.groupsMeta.textContent = `${enabled} 个开启 / ${groups.length} 个静态 Group · #数字为 Sub2API Group ID`;
  if (groups.length === 0) {
    elements.groupGrid.replaceChildren(emptyState("暂无 Group 数据"));
    return;
  }
  elements.groupGrid.replaceChildren(...groups.map(groupCard));
}

function groupCard(group) {
  const meta = groupStateMeta(group);
  const card = el("article", "group-card");
  card.classList.toggle("is-disabled", !group.enabled);
  card.classList.toggle("is-inactive", Boolean(group.enabled && !group.active));
  const title = el("div", "group-card-title");
  const groupID = textEl("span", "group-id", `#${displayValue(group.id)}`);
  groupID.title = "Sub2API Group ID；路由请求会作为 X-Gateway-Group-ID 发送";
  title.append(
    node("div", "group-title-row", [
      textEl("h3", "", group.display_name || group.name || "未命名 Group"),
      groupID,
    ]),
    textEl("span", "group-platform", group.platform || "平台未报告"),
  );

  const badge = textEl("span", `status-badge tone-${meta.tone}`, meta.label);
  const controlKey = groupControlKey(group.id);
  const groupSwitch = publishSwitch({
    checked: Boolean(group.enabled),
    pending: state.pendingControls.has(controlKey),
    label: `${group.display_name || group.name || `Group ${group.id}`} 通路`,
    onChange: (enabled) => updateGroupEnabled(group, enabled),
  });
  const headerActions = node("div", "group-card-actions", [badge, groupSwitch]);
  const header = node("div", "group-card-header", [title, headerActions]);
  const details = el("dl", "group-details");
  const discovered = finiteNumber(group.discovered_count);
  const whitelist = finiteNumber(group.whitelist_count);
  const enabledModels = finiteNumber(group.enabled_model_count);
  const publishedModels = finiteNumber(group.published_count);
  const coverageTone = whitelist > 0 && discovered === whitelist ? "success" : discovered > 0 ? "warning" : "danger";
  const enabledTone = enabledModels > 0 ? "success" : "warning";
  const publishedTone = publishedModels === enabledModels && publishedModels > 0 ? "success" : publishedModels > 0 ? "warning" : "neutral";
  const requestMeta = requestOutcomeMeta(group.last_request);
  details.append(
    detailRow("访问密钥", group.key_configured ? "已配置" : "未配置", group.key_configured ? "success" : "danger"),
    detailRow("已启用模型", `${enabledModels} / ${whitelist}`, enabledTone),
    detailRow("已发布模型", `${publishedModels} / ${whitelist}`, publishedTone),
    detailRow("上游已发现", `${discovered} / ${whitelist}`, coverageTone),
    detailRow("目录状态", groupDirectoryStateText(group), meta.tone),
    detailRow("目录最近刷新", formatDateTime(group.last_success_at), ""),
    detailRow(
      "最近实测",
      requestMeta.label,
      requestMeta.tone,
      group.last_request?.at ? `实测时间：${formatDateTime(group.last_request.at)}` : "",
    ),
  );

  card.append(header, details);
  if (group.last_error) {
    const error = textEl("p", "group-error", groupErrorText(group.last_error));
    error.title = group.last_error;
    card.append(error);
  }
  card.append(groupLastRequest(group.last_request));
  return card;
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
    await updateDashboard();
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
    await updateDashboard();
  } catch (error) {
    showToast(`模型设置保存失败：${errorMessage(error)}`, "danger");
  } finally {
    state.pendingControls.delete(controlKey);
    renderRoutes();
  }
}

function detailRow(label, value, tone, title = "") {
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
  const status = displayValue(request.status);
  const model = request.model || "模型未报告";
  footer.textContent = `最近推理：${status} · ${model} · ${formatDuration(request.total_ms)} · ${formatDateTime(request.at)}`;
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

function renderRoutes() {
  const routes = Array.isArray(state.overview?.routes) ? state.overview.routes : [];
  const groups = new Map((state.overview?.groups ?? []).map((group) => [String(group.id), group]));
  const query = elements.routeSearch.value.trim().toLocaleLowerCase("zh-CN");
  const groupID = elements.groupFilter.value;
  const status = elements.routeStatusFilter.value;

  const filtered = routes.filter((route) => {
    const group = groups.get(String(route.group_id));
    const routeState = routeStateMeta(route, group);
    const haystack = [route.model, route.group_name, route.platform].filter(Boolean).join(" ").toLocaleLowerCase("zh-CN");
    return (!query || haystack.includes(query))
      && (groupID === "all" || String(route.group_id) === groupID)
      && (status === "all" || routeState.category === status);
  });

  elements.routeCount.textContent = routes.length === filtered.length
    ? `共 ${routes.length} 条精确模型路由`
    : `显示 ${filtered.length} / ${routes.length} 条路由`;

  if (filtered.length === 0) {
    elements.routesBody.replaceChildren(emptyTableRow(7, routes.length ? "没有符合筛选条件的路由" : "暂无路由数据"));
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

  const modelSwitch = publishSwitch({
    checked: Boolean(route.model_enabled),
    pending: state.pendingControls.has(controlKey),
    label: `${route.model} 模型`,
    onChange: (enabled) => updateModelEnabled(route, enabled),
  });

  row.append(
    tableCell("模型", node("div", "cell-content", [textEl("span", "model-name", route.model || "—")])),
    tableCell("目标 Group", node("div", "cell-content", [
      textEl("span", "", route.group_name || group?.display_name || group?.name || "—"),
      textEl("span", "route-secondary", `#${displayValue(route.group_id)}`),
    ])),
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

async function resolveRoute(event) {
  event.preventDefault();
  if (state.resolving) return;

  const form = new FormData(elements.resolveForm);
  const model = String(form.get("model") || "");
  const endpoint = String(form.get("endpoint") || "/v1/responses");
  if (!model.trim()) return;

  state.resolving = true;
  setButtonBusy(elements.resolveButton, true, "解析中");
  elements.resolveResult.replaceChildren(loadingState("正在解析路由"));

  try {
    const result = await postJSON(API.resolve, { model, endpoint });
    renderResolveResult(result);
  } catch (error) {
    elements.resolveResult.replaceChildren(errorState(errorMessage(error)));
  } finally {
    state.resolving = false;
    setButtonBusy(elements.resolveButton, false, "解析路由");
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

function renderRequests() {
  const requests = state.requests;
  elements.requestsMeta.textContent = requests.length > 0 ? `最近 ${requests.length} 条内存记录` : "暂无内存请求记录";

  if (requests.length === 0) {
    elements.requestsBody.replaceChildren(emptyTableRow(8, "暂无请求记录"));
    return;
  }

  elements.requestsBody.replaceChildren(...requests.map(requestRow));
}

function requestRow(request) {
  const row = el("tr");
  const status = statusMeta(request.status, request.error_code);
  const groupName = request.group_name || (request.group_id == null ? "—" : `Group ${request.group_id}`);
  const statusWrap = el("div", "cell-content");
  statusWrap.append(textEl("span", `http-status tone-${status.tone}`, status.label));
  if (request.error_code) statusWrap.append(textEl("span", "request-secondary", request.error_code));

  row.append(
    tableCell("时间 / 请求", node("div", "cell-content", [
      textEl("span", "request-time", formatDateTime(request.at)),
      textEl("span", "request-id", `请求 ID · ${request.request_id || "—"}`),
    ])),
    tableCell("端点 / 模型", node("div", "cell-content", [
      textEl("span", "request-model", request.model || "—"),
      textEl("span", "request-secondary", endpointLabel(request.endpoint)),
    ])),
    tableCell("Group", node("div", "cell-content", [
      textEl("span", "", groupName),
      textEl("span", "request-secondary", `${request.platform || "—"} · #${displayValue(request.group_id)}`),
    ])),
    tableCell("状态", statusWrap),
    tableCell("流式", node("div", "cell-content", [textEl("span", "stream-value", request.stream ? "是" : "否")])),
    tableCell("TTFB", node("div", "cell-content", [textEl("span", "timing-value", formatDuration(request.ttfb_ms))])),
    tableCell("TTFT", node("div", "cell-content", [textEl("span", "timing-value", formatDuration(request.ttft_ms))])),
    tableCell("总耗时", node("div", "cell-content", [textEl("span", "timing-value", formatDuration(request.total_ms))])),
  );
  return row;
}

function requestRefresh() {
  if (state.refreshing) return;
  refreshCatalog();
}

async function refreshCatalog() {
  if (state.refreshing) return;
  state.refreshing = true;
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
    await updateDashboard();
  } catch (error) {
    showToast(`目录刷新失败：${errorMessage(error)}`, "danger");
  } finally {
    state.refreshing = false;
    setButtonBusy(elements.refreshButton, false, "刷新目录");
  }
}

function setButtonBusy(button, busy, label) {
  button.disabled = busy;
  button.classList.toggle("is-busy", busy);
  const labelNode = button.querySelector("span");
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
  if (text) {
    text.textContent = mode === "updating" ? "正在更新" : mode === "offline" ? "更新中断" : "15 秒自动更新";
  }
}

function showToast(message, tone = "info") {
  const toast = el("div", `toast tone-${tone}`);
  toast.setAttribute("role", "status");
  toast.append(iconForTone(tone), textEl("span", "", message));
  elements.toastRegion.append(toast);
  window.setTimeout(() => toast.remove(), 4_500);
}

function iconForTone(tone) {
  const svg = svgEl();
  if (tone === "success") {
    appendSVG(svg, "circle", { cx: "12", cy: "12", r: "10" });
    appendSVG(svg, "path", { d: "m9 12 2 2 4-4" });
  } else if (tone === "danger" || tone === "warning") {
    appendSVG(svg, "circle", { cx: "12", cy: "12", r: "10" });
    appendSVG(svg, "path", { d: "M12 8v4" });
    appendSVG(svg, "path", { d: "M12 16h.01" });
  } else {
    appendSVG(svg, "circle", { cx: "12", cy: "12", r: "10" });
    appendSVG(svg, "path", { d: "M12 16v-4" });
    appendSVG(svg, "path", { d: "M12 8h.01" });
  }
  return svg;
}

function gatewayStateMeta(status, ready) {
  const value = String(status || "").toLowerCase();
  if (value === "idle") return { label: "当前没有启用的通路", tone: "neutral" };
  if ((value === "ok" || value === "healthy" || value === "ready") && ready !== false) return { label: "运行正常", tone: "success" };
  if (value === "failed" || value === "error" || value === "unhealthy") return { label: "运行异常", tone: "danger" };
  if (!ready) return { label: "尚未就绪", tone: "warning" };
  if (value === "degraded" || value === "partial") return { label: "降级运行", tone: "warning" };
  return { label: status || "状态未知", tone: "neutral" };
}

function catalogStateMeta(value, partial = false) {
  const stateValue = String(value || "").toLowerCase();
  if (partial || stateValue === "partial") return { label: "部分可用", tone: "warning" };
  if (["ready", "ok", "healthy", "fresh", "available"].includes(stateValue)) return { label: "目录正常", tone: "success" };
  if (["refreshing", "loading", "warming"].includes(stateValue)) return { label: "正在刷新", tone: "info" };
  if (stateValue === "disabled") return { label: "已关闭", tone: "neutral" };
  if (["inactive", "idle"].includes(stateValue)) return { label: "暂无发布模型", tone: "neutral" };
  if (["stale", "degraded", "retained", "expired"].includes(stateValue)) return { label: stateValue === "expired" ? "目录已过期" : "缓存保留", tone: "warning" };
  if (["failed", "error", "unavailable", "unconfigured", "not_configured"].includes(stateValue)) return { label: stateValue === "unconfigured" || stateValue === "not_configured" ? "目录未配置" : "目录异常", tone: "danger" };
  if (["empty", "missing", "uninitialized", "unknown", ""].includes(stateValue)) return { label: "尚无目录", tone: "neutral" };
  return { label: value, tone: "neutral" };
}

function groupStateMeta(group) {
  if (!group.enabled) return { label: "已关闭", tone: "neutral" };
  if (!group.active) return { label: "未发布模型", tone: "neutral" };
  if (!group.key_configured) return { label: "缺少密钥", tone: "danger" };
  if (group.retained_after_error) {
    return group.last_error === "upstream_http_401"
      ? { label: "上游已拒绝 · 缓存保留", tone: "warning" }
      : { label: "刷新失败 · 缓存保留", tone: "warning" };
  }
  if (!group.cached_available) {
    if (group.last_error === "upstream_http_401") return { label: "上游已拒绝", tone: "danger" };
    return group.directory_fetch_ok
      ? { label: "无可用模型", tone: "danger" }
      : { label: "目录不可用", tone: "danger" };
  }
  const catalog = catalogStateMeta(group.catalog_state);
  if (catalog.tone === "danger") return { label: "通路异常", tone: "danger" };
  if (group.last_error || catalog.tone === "warning") return { label: "缓存可路由", tone: "warning" };
  if (catalog.tone === "info") return { label: "正在刷新", tone: "info" };
  if (finiteNumber(group.discovered_count) > 0) return { label: "目录可路由", tone: "success" };
  return { label: "等待目录", tone: "neutral" };
}

function groupDirectoryStateText(group) {
  if (!group.enabled) return "已关闭，不刷新上游目录";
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
  if (!route.group_enabled) return { label: "随 Group 隐藏", tone: "neutral", category: "hidden" };
  if (!route.model_enabled) return { label: "已隐藏", tone: "neutral", category: "hidden" };
  if (!route.configured) return { label: "未配置", tone: "danger", category: "blocked" };
  if (!group || !group.key_configured) return { label: "缺少密钥", tone: "danger", category: "blocked" };
  if (!group.cached_available) return { label: "不可路由", tone: "danger", category: "blocked" };
  const catalog = catalogStateMeta(route.catalog_state);
  if (catalog.tone === "danger") return { label: "不可路由", tone: "danger", category: "blocked" };
  if (!route.discovered) return { label: "目录未发现", tone: "danger", category: "blocked" };
  const requestMeta = requestOutcomeMeta(route.last_request);
  if (requestMeta.category === "success") return { label: "实测可用", tone: "success", category: "routable" };
  if (requestMeta.category === "stale_success") return { label: requestMeta.label, tone: "warning", category: "attention" };
  if (requestMeta.category === "failed") return { label: requestMeta.label, tone: "warning", category: "attention" };
  if (catalog.tone === "warning") return { label: "缓存可路由 · 待实测", tone: "warning", category: "attention" };
  if (catalog.tone === "info") return { label: "等待刷新", tone: "info", category: "attention" };
  return { label: "待实测", tone: "neutral", category: "attention" };
}

function resolveStateMeta(result) {
  if (result.routable) return { label: "可路由", tone: "success" };
  if (result.matched) return { label: "暂不可路由", tone: "warning" };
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
  const succeeded = status >= 200 && status < 300 && !request.error_code;
  if (succeeded && fresh) {
    return { label: `最近实测通过 · HTTP ${status}`, tone: "success", category: "success" };
  }
  if (succeeded) {
    return { label: "历史通过 · 待复测", tone: "warning", category: "stale_success" };
  }
  if (fresh) {
    return { label: `最近实测失败 · HTTP ${displayValue(request.status)}`, tone: "danger", category: "failed" };
  }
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
    model_not_configured: "模型未配置路由",
    group_disabled: "目标 Group 已在 Gateway 中关闭",
    model_disabled: "模型已在 Gateway 中隐藏",
    group_key_missing: "目标 Group 未配置访问密钥",
    model_not_in_catalog: "模型未出现在当前上游目录",
    group_unavailable: "目标 Group 当前不可用",
  };
  if (labels[reason]) return labels[reason];
  return /^[a-z0-9_]+$/.test(reason) ? "路由条件未满足" : reason;
}

function formatDateTime(value) {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime()) || date.getUTCFullYear() <= 1) return "—";
  return dateTimeFormatter.format(date);
}

function formatDuration(value) {
  if (value == null || value === "") return "—";
  const number = Number(value);
  if (!Number.isFinite(number) || number < 0) return "—";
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
    if (target.protocol !== "http:" && target.protocol !== "https:") throw new Error("unsupported protocol");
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

function svgEl() {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  return svg;
}

function appendSVG(svg, tag, attributes) {
  const item = document.createElementNS("http://www.w3.org/2000/svg", tag);
  Object.entries(attributes).forEach(([key, value]) => item.setAttribute(key, value));
  svg.append(item);
}
