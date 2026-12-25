//go:build integration

package integration_test

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
)

func TestIntegrationHTTPMCPConformanceMatrix(t *testing.T) {
	env := newIntegrationEnvironment(t)
	server := launchIntegrationHTTPServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationHTTPServer(t, server) })
	endpoint := "http://" + server.waitForEndpoint(t) + "/mcp"

	httpClient := &http.Client{Timeout: integrationTimeout}
	discoverResult, err := postJSONRPCWithProtocolVersion(httpClient, endpoint, "", 1, "2026-07-28", "server/discover", map[string]any{})
	if err != nil {
		t.Fatalf("server/discover failed: %v", err)
	}
	if discoverResult.sessionID != "" {
		t.Fatalf("modern discovery returned session header = %q, want empty", discoverResult.sessionID)
	}
	var discoverPayload map[string]any
	if err := json.Unmarshal(discoverResult.result, &discoverPayload); err != nil {
		t.Fatalf("decode discover result: %v", err)
	}
	serverInfoFound := false
	if _, ok := discoverPayload["serverInfo"]; ok {
		serverInfoFound = true
	} else if meta, ok := discoverPayload["_meta"].(map[string]any); ok {
		_, serverInfoFound = meta["io.modelcontextprotocol/serverInfo"]
	}
	if !serverInfoFound {
		t.Fatalf("discover result missing serverInfo: %#v", discoverPayload)
	}

	toolsResult, err := postJSONRPCWithProtocolVersion(httpClient, endpoint, "", 2, "2026-07-28", "tools/list", map[string]any{})
	if err != nil {
		t.Fatalf("tools/list failed: %v", err)
	}
	if toolsResult.sessionID != "" {
		t.Fatalf("tools/list returned session header = %q, want empty", toolsResult.sessionID)
	}

	callResult, err := postJSONRPCWithProtocolVersion(httpClient, endpoint, "", 3, "2026-07-28", "tools/call", map[string]any{
		"name":      "get_project",
		"arguments": map[string]any{},
		"_meta":     map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"},
	})
	if err != nil {
		t.Fatalf("tools/call failed: %v", err)
	}
	if callResult.sessionID != "" {
		t.Fatalf("tools/call returned session header = %q, want empty", callResult.sessionID)
	}

	legacyInitialize, err := postJSONRPCWithProtocolVersion(httpClient, endpoint, "", 4, "2025-11-25", "initialize", map[string]any{
		"protocolVersion": "2025-11-25",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "in-process-client", "version": "1.0"},
	})
	if err != nil {
		t.Fatalf("legacy initialize failed: %v", err)
	}
	if legacyInitialize.sessionID != "" {
		t.Fatalf("legacy initialize returned session header = %q, want empty", legacyInitialize.sessionID)
	}
	if _, err := postNotificationWithProtocolVersion(httpClient, endpoint, "", "2025-11-25", "notifications/initialized", map[string]any{}); err != nil {
		t.Fatalf("legacy initialized notification failed: %v", err)
	}

	legacyTools, err := postJSONRPCWithProtocolVersion(httpClient, endpoint, "", 6, "2025-11-25", "tools/list", map[string]any{})
	if err != nil {
		t.Fatalf("legacy tools/list failed: %v", err)
	}
	if legacyTools.sessionID != "" {
		t.Fatalf("legacy tools/list returned session header = %q, want empty", legacyTools.sessionID)
	}

	createSession, err := postJSONRPCWithProtocolVersion(httpClient, endpoint, "", 7, "2026-07-28", "tools/call", map[string]any{
		"name": "create_agent_session",
		"arguments": map[string]any{
			"client_name": "http-conformance",
		},
		"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"},
	})
	if err != nil {
		t.Fatalf("create_agent_session failed: %v", err)
	}
	var createdSession struct {
		StructuredContent struct {
			Handle string `json:"agent_session_handle"`
		} `json:"structuredContent"`
	}
	if err := json.Unmarshal(createSession.result, &createdSession); err != nil {
		t.Fatalf("decode create_agent_session result: %v", err)
	}
	if createdSession.StructuredContent.Handle == "" {
		t.Fatal("create_agent_session returned empty handle")
	}

	omittedHandle, err := postJSONRPCWithProtocolVersion(httpClient, endpoint, "", 8, "2026-07-28", "tools/call", map[string]any{
		"name":      "create_issue",
		"arguments": map[string]any{"type": "task", "title": "omitted-handle"},
		"_meta":     map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"},
	})
	if err != nil {
		t.Fatalf("create_issue without handle failed: %v", err)
	}
	if omittedHandle.sessionID != "" {
		t.Fatalf("create_issue without handle returned session header = %q, want empty", omittedHandle.sessionID)
	}

	explicitHandle, err := postJSONRPCWithProtocolVersion(httpClient, endpoint, "", 9, "2026-07-28", "tools/call", map[string]any{
		"name": "create_issue",
		"arguments": map[string]any{
			"type":                 "task",
			"title":                "explicit-handle",
			"agent_session_handle": createdSession.StructuredContent.Handle,
		},
		"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"},
	})
	if err != nil {
		t.Fatalf("create_issue with handle failed: %v", err)
	}
	if explicitHandle.sessionID != "" {
		t.Fatalf("create_issue with handle returned session header = %q, want empty", explicitHandle.sessionID)
	}

	invalidHandle, err := postJSONRPCWithProtocolVersion(httpClient, endpoint, "", 10, "2026-07-28", "tools/call", map[string]any{
		"name": "create_issue",
		"arguments": map[string]any{
			"type":                 "task",
			"title":                "invalid-handle",
			"agent_session_handle": "does-not-exist",
		},
		"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"},
	})
	if err != nil {
		t.Fatalf("create_issue with invalid handle failed: %v", err)
	}
	if invalidHandle.sessionID != "" {
		t.Fatalf("invalid handle request returned session header = %q, want empty", invalidHandle.sessionID)
	}
	if invalidHandle.result == nil || len(invalidHandle.result) == 0 {
		t.Fatal("invalid handle request did not return a JSON-RPC error envelope")
	}
}

func TestIntegrationHTTPTransportIsolatesSessions(t *testing.T) {
	env := newIntegrationEnvironment(t)
	server := launchIntegrationHTTPServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationHTTPServer(t, server) })
	endpoint := "http://" + server.waitForEndpoint(t) + "/mcp"

	results := make(chan struct {
		clientName string
		result     map[string]any
		sessionID  string
		toolName   string
		err        error
	}, 2)
	var wg sync.WaitGroup
	for _, clientName := range []string{"client-a", "client-b"} {
		clientName := clientName
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, sessionID, err := communicateThroughHTTP(t, endpoint, clientName)
			if err != nil {
				results <- struct {
					clientName string
					result     map[string]any
					sessionID  string
					toolName   string
					err        error
				}{clientName: clientName, err: err}
				return
			}
			results <- struct {
				clientName string
				result     map[string]any
				sessionID  string
				toolName   string
				err        error
			}{clientName: clientName, result: result, sessionID: sessionID}
		}()
	}
	wg.Wait()
	close(results)

	var seen []struct {
		clientName string
		result     map[string]any
		sessionID  string
		toolName   string
		err        error
	}
	for item := range results {
		seen = append(seen, item)
	}
	if len(seen) != 2 {
		t.Fatalf("expected 2 client results, got %d", len(seen))
	}
	for _, item := range seen {
		if item.err != nil {
			t.Fatalf("client %s failed: %v", item.clientName, item.err)
		}
		if _, ok := item.result["project"]; !ok {
			t.Fatalf("client %s get_project result missing project payload: %#v", item.clientName, item.result)
		}
	}

	if _, _, err := communicateThroughHTTP(t, endpoint, "client-c"); err != nil {
		t.Fatalf("later HTTP connection failed: %v", err)
	}

	if err := assertDistinctHTTPAgentSessions(t, env.repository, env.dataRoot, 0); err != nil {
		t.Fatalf("assert no automatic HTTP agent sessions: %v", err)
	}
}
