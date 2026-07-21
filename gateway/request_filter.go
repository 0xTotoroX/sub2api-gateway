package main

import (
	"encoding/json"
	"strings"
)

var anthropicHostedSearchToolTypes = map[string]struct{}{
	"google_search":       {},
	"web_search":          {},
	"web_search_20250305": {},
}

func prepareUpstreamBody(body []byte, platform, requestPath string) ([]byte, error) {
	if requestPath != "/v1/responses" || !strings.EqualFold(strings.TrimSpace(platform), "anthropic") {
		return body, nil
	}
	return filterAnthropicHostedSearchTools(body)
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
