package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const responsesToolNameMaxLen = 64

var anthropicHostedSearchToolTypes = map[string]struct{}{
	"google_search":       {},
	"web_search":          {},
	"web_search_20250305": {},
}

// namespacedToolName maps a flattened tool name back to Codex namespace identity.
type namespacedToolName struct {
	Namespace string
	Name      string
}

type preparedUpstreamBody struct {
	Body           []byte
	NamespaceNames map[string]namespacedToolName
}

func prepareUpstreamBody(body []byte, platform, requestPath string, limits *outputLimitCatalog) (preparedUpstreamBody, error) {
	prepared := preparedUpstreamBody{Body: body}
	if requestPath != "/v1/responses" || !strings.EqualFold(strings.TrimSpace(platform), "anthropic") {
		return prepared, nil
	}

	bounded, err := ensureAnthropicMaxOutputTokens(body, limits)
	if err != nil {
		return preparedUpstreamBody{}, err
	}
	filtered, err := filterAnthropicHostedSearchTools(bounded)
	if err != nil {
		return preparedUpstreamBody{}, err
	}
	flattened, names, err := flattenAnthropicResponsesNamespaces(filtered)
	if err != nil {
		return preparedUpstreamBody{}, err
	}
	prepared.Body = flattened
	prepared.NamespaceNames = names
	return prepared, nil
}

// ensureAnthropicMaxOutputTokens 补齐 Anthropic 必填的输出上限。
//
// Codex CLI 不发送 max_output_tokens，而 Anthropic 协议要求该字段，上游只能
// 使用自己的兜底默认值；一旦默认值低于模型真实能力，长回答会在中途以
// max_output_tokens 停止，客户端表现为流中断并反复重连。
//
// 上限取自随上游同步的模型目录，因此新模型无需改代码。客户端已显式传值时
// 不覆盖，仅在超过模型真实上限时收敛，避免上游因超限直接拒绝请求。
func ensureAnthropicMaxOutputTokens(body []byte, limits *outputLimitCatalog) ([]byte, error) {
	if limits == nil {
		return body, nil
	}
	var request map[string]json.RawMessage
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, err
	}

	model, err := decodeModelName(request["model"])
	if err != nil || model == "" {
		return body, nil
	}
	limit := limits.Limit(model)
	if limit <= 0 {
		return body, nil
	}

	requested, present := decodeMaxOutputTokens(request["max_output_tokens"])
	switch {
	case !present:
		// 缺失：补为模型真实上限。
	case requested > limit:
		// 超限：收敛到模型真实上限，否则上游会直接拒绝。
	default:
		return body, nil
	}

	encoded, err := json.Marshal(limit)
	if err != nil {
		return nil, err
	}
	request["max_output_tokens"] = encoded
	return json.Marshal(request)
}

func decodeModelName(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	var model string
	if err := json.Unmarshal(raw, &model); err != nil {
		return "", err
	}
	return strings.TrimSpace(model), nil
}

// decodeMaxOutputTokens 区分"字段缺失"与"字段存在但无效"。null 与非数值
// 视为缺失，交由目录补齐。
func decodeMaxOutputTokens(raw json.RawMessage) (int, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var value *int
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return 0, false
	}
	return *value, true
}

func filterAnthropicHostedSearchTools(body []byte) ([]byte, error) {
	var request map[string]json.RawMessage
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, err
	}

	rawTools, ok := request["tools"]
	if !ok {
		return body, nil
	}
	var tools []json.RawMessage
	if err := json.Unmarshal(rawTools, &tools); err != nil {
		return body, nil
	}

	filtered := make([]json.RawMessage, 0, len(tools))
	retainedNames := make(map[string]struct{}, len(tools))
	removedSearch := false
	for _, rawTool := range tools {
		toolType, toolName, valid := toolIdentity(rawTool)
		if valid && isAnthropicHostedSearchTool(toolType) {
			removedSearch = true
			continue
		}
		filtered = append(filtered, rawTool)
		if toolName != "" {
			retainedNames[toolName] = struct{}{}
		}
	}
	if !removedSearch {
		return body, nil
	}

	if len(filtered) == 0 {
		delete(request, "tools")
		delete(request, "tool_choice")
	} else {
		rawFiltered, err := json.Marshal(filtered)
		if err != nil {
			return nil, err
		}
		request["tools"] = rawFiltered
		if toolChoiceTargetsRemovedSearch(request["tool_choice"], retainedNames) {
			delete(request, "tool_choice")
		}
	}

	return json.Marshal(request)
}

// flattenAnthropicResponsesNamespaces converts Codex private namespace tool
// declarations into top-level function tools for Anthropic-compatible upstreams.
// Empty namespaces are dropped. The returned map restores flattened function
// call names on the response path.
func flattenAnthropicResponsesNamespaces(body []byte) ([]byte, map[string]namespacedToolName, error) {
	if !bytes.Contains(body, []byte(`"namespace"`)) {
		return body, nil, nil
	}

	var request map[string]any
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, nil, err
	}
	tools, ok := request["tools"].([]any)
	if !ok || len(tools) == 0 {
		return body, nil, nil
	}

	topLevel := make(map[string]bool)
	for _, raw := range tools {
		tool, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		typ := strings.TrimSpace(anyString(tool["type"]))
		name := strings.TrimSpace(anyString(tool["name"]))
		if (typ == "function" || typ == "custom") && name != "" {
			topLevel[name] = true
		}
	}

	names := make(map[string]namespacedToolName)
	hasNamespace := false
	for _, raw := range tools {
		tool, ok := raw.(map[string]any)
		if !ok || strings.TrimSpace(anyString(tool["type"])) != "namespace" {
			continue
		}
		hasNamespace = true
		namespace := strings.TrimSpace(anyString(tool["name"]))
		if namespace == "" {
			continue
		}
		for _, rawChild := range namespaceChildren(tool) {
			child, ok := rawChild.(map[string]any)
			if !ok || strings.TrimSpace(anyString(child["type"])) != "function" {
				continue
			}
			name := strings.TrimSpace(anyString(child["name"]))
			if name == "" {
				continue
			}
			flat := flattenNamespaceToolName(namespace, name)
			entry := namespacedToolName{Namespace: namespace, Name: name}
			if topLevel[flat] {
				return nil, nil, fmt.Errorf("namespace tool %q/%q flattens to %q which conflicts with a top-level tool", namespace, name, flat)
			}
			if prev, exists := names[flat]; exists && prev != entry {
				return nil, nil, fmt.Errorf("namespace tools %q/%q and %q/%q both flatten to %q", prev.Namespace, prev.Name, namespace, name, flat)
			}
			names[flat] = entry
		}
	}
	if !hasNamespace {
		return body, nil, nil
	}

	flattened := make([]any, 0, len(tools)+len(names))
	seen := make(map[string]bool)
	for _, raw := range tools {
		tool, ok := raw.(map[string]any)
		if !ok || strings.TrimSpace(anyString(tool["type"])) != "namespace" {
			flattened = append(flattened, raw)
			continue
		}
		namespace := strings.TrimSpace(anyString(tool["name"]))
		for _, rawChild := range namespaceChildren(tool) {
			child, ok := rawChild.(map[string]any)
			if !ok || strings.TrimSpace(anyString(child["type"])) != "function" {
				continue
			}
			name := strings.TrimSpace(anyString(child["name"]))
			flat := flattenNamespaceToolName(namespace, name)
			if name == "" || seen[flat] {
				continue
			}
			seen[flat] = true
			flatChild := make(map[string]any, len(child))
			for key, value := range child {
				flatChild[key] = value
			}
			flatChild["name"] = flat
			flattened = append(flattened, flatChild)
		}
	}
	request["tools"] = flattened
	rewriteNamespaceQualifiedCalls(request["input"], names)
	if choice, ok := request["tool_choice"].(map[string]any); ok {
		if strings.TrimSpace(anyString(choice["type"])) == "namespace" {
			request["tool_choice"] = "auto"
		} else {
			rewriteNamespaceQualifiedCall(choice, names)
		}
	}

	out, err := json.Marshal(request)
	if err != nil {
		return nil, nil, err
	}
	if len(names) == 0 {
		return out, nil, nil
	}
	return out, names, nil
}

func restoreResponsesNamespacePayload(payload []byte, names map[string]namespacedToolName) ([]byte, bool, error) {
	if len(payload) == 0 || len(names) == 0 {
		return payload, false, nil
	}
	var value any
	if err := json.Unmarshal(payload, &value); err != nil {
		return payload, false, err
	}
	if !restoreResponsesNamespaceValue(value, names) {
		return payload, false, nil
	}
	var rebuilt bytes.Buffer
	encoder := json.NewEncoder(&rebuilt)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return payload, false, err
	}
	return bytes.TrimSuffix(rebuilt.Bytes(), []byte("\n")), true, nil
}

func restoreNamespaceSSE(payload []byte, names map[string]namespacedToolName) ([]byte, bool, error) {
	if len(payload) == 0 || len(names) == 0 {
		return payload, false, nil
	}
	changed := false
	frames := bytes.SplitAfter(payload, []byte("\n\n"))
	// SplitAfter keeps trailing incomplete chunk without delimiter as last piece.
	var out bytes.Buffer
	for _, frame := range frames {
		if len(frame) == 0 {
			continue
		}
		rewritten, frameChanged, err := restoreNamespaceSSEFrame(frame, names)
		if err != nil {
			return payload, false, err
		}
		if frameChanged {
			changed = true
		}
		out.Write(rewritten)
	}
	if !changed {
		return payload, false, nil
	}
	return out.Bytes(), true, nil
}

func restoreNamespaceSSEFrame(frame []byte, names map[string]namespacedToolName) ([]byte, bool, error) {
	// Preserve exact trailing delimiter behavior for incomplete final chunks.
	hasDelimiter := bytes.HasSuffix(frame, []byte("\n\n"))
	core := frame
	if hasDelimiter {
		core = frame[:len(frame)-2]
	}
	if !bytes.Contains(core, []byte("data:")) {
		return frame, false, nil
	}

	lines := bytes.Split(core, []byte("\n"))
	changed := false
	for i, line := range lines {
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
			continue
		}
		restored, ok, err := restoreResponsesNamespacePayload(data, names)
		if err != nil {
			// Keep non-JSON data lines intact.
			continue
		}
		if !ok {
			continue
		}
		lines[i] = append([]byte("data: "), restored...)
		changed = true
	}
	if !changed {
		return frame, false, nil
	}
	rewritten := bytes.Join(lines, []byte("\n"))
	if hasDelimiter {
		rewritten = append(rewritten, '\n', '\n')
	}
	return rewritten, true, nil
}

func toolIdentity(raw json.RawMessage) (string, string, bool) {
	var tool struct {
		Type     string `json:"type"`
		Name     string `json:"name"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal(raw, &tool); err != nil {
		return "", "", false
	}
	name := strings.TrimSpace(tool.Name)
	if name == "" {
		name = strings.TrimSpace(tool.Function.Name)
	}
	return strings.TrimSpace(tool.Type), name, true
}

func toolChoiceTargetsRemovedSearch(raw json.RawMessage, retainedNames map[string]struct{}) bool {
	if len(raw) == 0 {
		return false
	}
	var choice string
	if err := json.Unmarshal(raw, &choice); err == nil {
		return isAnthropicHostedSearchTool(strings.TrimSpace(choice))
	}

	choiceType, choiceName, valid := toolIdentity(raw)
	if !valid {
		return false
	}
	if isAnthropicHostedSearchTool(choiceType) {
		return true
	}
	if choiceType != "function" && choiceType != "tool" {
		return false
	}
	if _, retained := retainedNames[choiceName]; retained {
		return false
	}
	return isAnthropicHostedSearchTool(choiceName)
}

func isAnthropicHostedSearchTool(toolType string) bool {
	_, blocked := anthropicHostedSearchToolTypes[toolType]
	return blocked
}

func namespaceChildren(tool map[string]any) []any {
	if children, ok := tool["tools"].([]any); ok && len(children) > 0 {
		return children
	}
	children, _ := tool["children"].([]any)
	return children
}

func flattenNamespaceToolName(namespace, name string) string {
	full := namespace + "__" + name
	if len(full) <= responsesToolNameMaxLen {
		return full
	}
	sum := sha256.Sum256([]byte(full))
	suffix := "__" + hex.EncodeToString(sum[:4])
	prefixLen := responsesToolNameMaxLen - len(suffix)
	if prefixLen < 1 {
		return full[:responsesToolNameMaxLen]
	}
	var prefix strings.Builder
	for _, ch := range full {
		if prefix.Len()+len(string(ch)) > prefixLen {
			break
		}
		_, _ = prefix.WriteRune(ch)
	}
	return prefix.String() + suffix
}

func rewriteNamespaceQualifiedCalls(value any, names map[string]namespacedToolName) {
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			rewriteNamespaceQualifiedCalls(item, names)
		}
	case map[string]any:
		if strings.TrimSpace(anyString(typed["type"])) == "function_call" {
			rewriteNamespaceQualifiedCall(typed, names)
		}
		for _, child := range typed {
			rewriteNamespaceQualifiedCalls(child, names)
		}
	}
}

func rewriteNamespaceQualifiedCall(item map[string]any, names map[string]namespacedToolName) bool {
	namespace := strings.TrimSpace(anyString(item["namespace"]))
	name := strings.TrimSpace(anyString(item["name"]))
	if namespace == "" || name == "" {
		return false
	}
	flat := flattenNamespaceToolName(namespace, name)
	entry, ok := names[flat]
	if !ok || entry.Namespace != namespace || entry.Name != name {
		return false
	}
	item["name"] = flat
	delete(item, "namespace")
	return true
}

func restoreResponsesNamespaceValue(value any, names map[string]namespacedToolName) bool {
	changed := false
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			changed = restoreResponsesNamespaceValue(item, names) || changed
		}
	case map[string]any:
		if strings.TrimSpace(anyString(typed["type"])) == "function_call" {
			if entry, ok := names[strings.TrimSpace(anyString(typed["name"]))]; ok {
				typed["name"] = entry.Name
				typed["namespace"] = entry.Namespace
				changed = true
			}
		}
		for _, child := range typed {
			changed = restoreResponsesNamespaceValue(child, names) || changed
		}
	}
	return changed
}

func anyString(value any) string {
	text, _ := value.(string)
	return text
}
