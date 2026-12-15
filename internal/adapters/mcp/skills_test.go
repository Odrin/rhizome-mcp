package mcp_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"testing"
	"testing/fstest"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	mcpadapter "rhizome-mcp/internal/adapters/mcp"
)

type testSkillsListParams struct {
	sdkmcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

type testSkillsListResult struct {
	sdkmcp.ResultBase
	sdkmcp.Cacheable
	ResultType string             `json:"resultType"`
	Skills     []mcpadapter.Skill `json:"skills"`
}

type testSkillsGetParams struct {
	sdkmcp.ParamsBase
	URI string `json:"uri"`
}

type testSkillsGetResult struct {
	sdkmcp.ResultBase
	sdkmcp.Cacheable
	ResultType string           `json:"resultType"`
	Skill      mcpadapter.Skill `json:"skill"`
}

func skillTestConnection(t *testing.T, options mcpadapter.Options, protocol string, impl *sdkmcp.Implementation) (*sdkmcp.ClientSession, func()) {
	t.Helper()
	server, err := mcpadapter.NewServer(options)
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	if impl == nil {
		impl = &sdkmcp.Implementation{Name: "skill-test-client", Version: "test"}
	}
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx, serverTransport) }()

	client := sdkmcp.NewClient(impl, nil)
	if err := sdkmcp.AddSendingCustomMethod[*testSkillsListParams, *testSkillsListResult](client, "skills/list"); err != nil {
		t.Fatal(err)
	}
	if err := sdkmcp.AddSendingCustomMethod[*testSkillsGetParams, *testSkillsGetResult](client, "skills/get"); err != nil {
		t.Fatal(err)
	}
	sessionOptions := &sdkmcp.ClientSessionOptions{}
	if protocol != "" {
		sessionOptions.ProtocolVersion = protocol
	}
	session, err := client.Connect(context.Background(), clientTransport, sessionOptions)
	if err != nil {
		cancel()
		t.Fatalf("client.Connect() error = %v", err)
	}
	cleanup := func() {
		_ = session.Close()
		cancel()
		<-done
	}
	return session, cleanup
}

func skillTestFixture() fstest.MapFS {
	return fstest.MapFS{
		"rhizome-task-workflow/SKILL.md":                          &fstest.MapFile{Data: []byte("---\nname: rhizome-task-workflow\ndescription: \"Task workflow\"\nargument-hint: \"Describe the task\"\n---\n")},
		"rhizome-task-workflow/references/agent-workflow.md":      &fstest.MapFile{Data: []byte("# Agent\n")},
		"rhizome-task-workflow/references/issue-lifecycle.md":     &fstest.MapFile{Data: []byte("# Lifecycle\n")},
		"rhizome-task-workflow/references/multi-agent-handoff.md": &fstest.MapFile{Data: []byte("# Handoff\n")},
		"rhizome-execution-plan/SKILL.md":                         &fstest.MapFile{Data: []byte("---\nname: rhizome-execution-plan\ndescription: \"Execution plan\"\nargument-hint: \"Plan scope\"\n---\n")},
		"rhizome-execution-plan/references/execution-note.md":     &fstest.MapFile{Data: []byte("# Notes\n")},
		"rhizome-execution-plan/references/plan-map.md":           &fstest.MapFile{Data: []byte("# Map\n")},
		"rhizome-execution-plan/references/routing.md":            &fstest.MapFile{Data: []byte("# Routing\n")},
		"rhizome-execution-plan/scripts/plan_snapshot.py":         &fstest.MapFile{Data: []byte("#!/usr/bin/env python3\n")},
	}
}

func skillRPCErrorCode(t *testing.T, err error) int64 {
	t.Helper()
	var rpcErr *jsonrpc.Error
	if !errors.As(err, &rpcErr) {
		t.Fatalf("error = %T %v, want *jsonrpc.Error", err, err)
	}
	return rpcErr.Code
}

func TestSkillModernCatalogAndResourceRead(t *testing.T) {
	db, fakeSource := openDatabase(t, filepath.Join(t.TempDir(), "skills.db"))
	defer db.Close(context.Background())
	options := composeServices(t, db, fakeSource)
	options.SkillsFS = skillTestFixture()

	client, cleanup := skillTestConnection(t, options, "2026-07-28", nil)
	defer cleanup()
	ctx := context.Background()

	discover, err := client.Discover(ctx, &sdkmcp.DiscoverParams{})
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	if discover.Capabilities == nil || discover.Capabilities.Resources == nil {
		t.Fatalf("discover capabilities = %#v, want resources", discover.Capabilities)
	}
	settings, ok := discover.Capabilities.Extensions[skillsExtensionNameForTest]
	if !ok {
		t.Fatalf("discover extensions = %#v, missing Skills", discover.Capabilities.Extensions)
	}
	object, ok := settings.(map[string]any)
	if !ok || len(object) != 0 {
		t.Fatalf("Skills settings = %#v, want empty object", settings)
	}

	getURI := "skill://rhizome-task-workflow/SKILL.md"
	gotGet, err := sdkmcp.CallCustomMethod[*testSkillsGetParams, *testSkillsGetResult](ctx, client, "skills/get", &testSkillsGetParams{URI: getURI})
	if err != nil {
		t.Fatalf("skills/get before list error = %v", err)
	}
	if gotGet.ResultType != "complete" || gotGet.TTLMs != 0 || gotGet.CacheScope != "public" {
		t.Fatalf("skills/get cache/result = type %q ttl %d scope %q", gotGet.ResultType, gotGet.TTLMs, gotGet.CacheScope)
	}

	gotList, err := sdkmcp.CallCustomMethod[*testSkillsListParams, *testSkillsListResult](ctx, client, "skills/list", &testSkillsListParams{})
	if err != nil {
		t.Fatalf("skills/list error = %v", err)
	}
	if gotList.ResultType != "complete" || gotList.TTLMs != 0 || gotList.CacheScope != "public" {
		t.Fatalf("skills/list cache/result = type %q ttl %d scope %q", gotList.ResultType, gotList.TTLMs, gotList.CacheScope)
	}
	if len(gotList.Skills) != 2 {
		t.Fatalf("skills/list returned %d skills, want 2", len(gotList.Skills))
	}
	if gotList.Skills[0].URI >= gotList.Skills[1].URI {
		t.Fatalf("skills/list is not sorted: %q then %q", gotList.Skills[0].URI, gotList.Skills[1].URI)
	}
	var listedGet *mcpadapter.Skill
	for i := range gotList.Skills {
		if gotList.Skills[i].URI == getURI {
			listedGet = &gotList.Skills[i]
			break
		}
	}
	if listedGet == nil {
		t.Fatalf("skills/list missing %q", getURI)
	}
	if !reflect.DeepEqual(*listedGet, gotGet.Skill) {
		t.Fatalf("list/get entries differ:\nlist=%#v\nget=%#v", *listedGet, gotGet.Skill)
	}

	knownURI := "skill://rhizome-task-workflow/references/agent-workflow.md"
	read, err := client.ReadResource(ctx, &sdkmcp.ReadResourceParams{URI: knownURI})
	if err != nil {
		t.Fatalf("ReadResource(%q) error = %v", knownURI, err)
	}
	if read.TTLMs != 0 || read.CacheScope != "public" {
		t.Fatalf("read cache = ttl %d scope %q", read.TTLMs, read.CacheScope)
	}
	if len(read.Contents) != 1 {
		t.Fatalf("read contents = %d, want 1", len(read.Contents))
	}
	content := read.Contents[0]
	if content.URI != knownURI || content.MIMEType != "text/markdown" || content.Text != "# Agent\n" {
		t.Fatalf("read content = %#v", content)
	}

	for _, params := range []*testSkillsGetParams{
		{URI: "skill://rhizome-task-workflow/references/agent-workflow.md"},
		{URI: "skill://rhizome-task-workflow/SKILL.md/extra"},
		{URI: "skill://rhizome-task-workflow/../rhizome-task-workflow/SKILL.md"},
		{URI: "skill://rhizome-task-workflow/%53KILL.md"},
		{URI: "skill://"},
	} {
		_, err := sdkmcp.CallCustomMethod[*testSkillsGetParams, *testSkillsGetResult](ctx, client, "skills/get", params)
		if code := skillRPCErrorCode(t, err); code != jsonrpc.CodeInvalidParams {
			t.Errorf("skills/get %q code = %d, want %d", params.URI, code, jsonrpc.CodeInvalidParams)
		}
	}

	_, err = sdkmcp.CallCustomMethod[*testSkillsListParams, *testSkillsListResult](ctx, client, "skills/list", &testSkillsListParams{Cursor: "next"})
	if code := skillRPCErrorCode(t, err); code != jsonrpc.CodeInvalidParams {
		t.Errorf("skills/list cursor code = %d, want %d", code, jsonrpc.CodeInvalidParams)
	}

	for _, uri := range []string{
		"skill://rhizome-task-workflow/references/unknown.md",
		"skill://rhizome-task-workflow/SKILL.md/extra",
		"skill://rhizome-task-workflow/../rhizome-task-workflow/SKILL.md",
		"skill://rhizome-task-workflow/%53KILL.md",
		"skill://",
	} {
		_, err := client.ReadResource(ctx, &sdkmcp.ReadResourceParams{URI: uri})
		if code := skillRPCErrorCode(t, err); code != jsonrpc.CodeInvalidParams {
			t.Errorf("ReadResource(%q) code = %d, want %d", uri, code, jsonrpc.CodeInvalidParams)
		}
	}

	resources, err := client.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("ListResources() error = %v", err)
	}
	if len(resources.Resources) != 3 {
		t.Fatalf("ListResources() returned %d resources, want 3", len(resources.Resources))
	}
	templates, err := client.ListResourceTemplates(ctx, nil)
	if err != nil {
		t.Fatalf("ListResourceTemplates() error = %v", err)
	}
	if len(templates.ResourceTemplates) != 3 {
		t.Fatalf("ListResourceTemplates() returned %d templates, want 3", len(templates.ResourceTemplates))
	}
	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	if len(tools.Tools) == 0 {
		t.Fatal("ListTools() returned no tools")
	}
}

const skillsExtensionNameForTest = "io.modelcontextprotocol/skills"

func TestSkillLegacyInitializeAndMethods(t *testing.T) {
	db, fakeSource := openDatabase(t, filepath.Join(t.TempDir(), "skills-legacy.db"))
	defer db.Close(context.Background())
	options := composeServices(t, db, fakeSource)
	options.SkillsFS = skillTestFixture()

	client, cleanup := skillTestConnection(t, options, "2025-11-25", &sdkmcp.Implementation{Name: "legacy-client", Version: "test"})
	defer cleanup()
	ctx := context.Background()

	init := client.InitializeResult()
	if init == nil || init.Capabilities == nil {
		t.Fatal("legacy InitializeResult missing capabilities")
	}
	if _, ok := init.Capabilities.Extensions[skillsExtensionNameForTest]; ok {
		t.Fatalf("legacy capabilities include Skills: %#v", init.Capabilities.Extensions)
	}

	_, err := sdkmcp.CallCustomMethod[*testSkillsListParams, *testSkillsListResult](ctx, client, "skills/list", &testSkillsListParams{})
	if code := skillRPCErrorCode(t, err); code != jsonrpc.CodeMethodNotFound {
		t.Errorf("legacy skills/list code = %d, want %d", code, jsonrpc.CodeMethodNotFound)
	}
	_, err = sdkmcp.CallCustomMethod[*testSkillsGetParams, *testSkillsGetResult](ctx, client, "skills/get", &testSkillsGetParams{URI: "skill://rhizome-task-workflow/SKILL.md"})
	if code := skillRPCErrorCode(t, err); code != jsonrpc.CodeMethodNotFound {
		t.Errorf("legacy skills/get code = %d, want %d", code, jsonrpc.CodeMethodNotFound)
	}
	_, err = client.ReadResource(ctx, &sdkmcp.ReadResourceParams{URI: "skill://rhizome-task-workflow/SKILL.md"})
	if code := skillRPCErrorCode(t, err); code != jsonrpc.CodeInvalidParams {
		t.Errorf("legacy skill read code = %d, want %d", code, jsonrpc.CodeInvalidParams)
	}
}

func TestSkillLegacyRawParamDispatch(t *testing.T) {
	db, fakeSource := openDatabase(t, filepath.Join(t.TempDir(), "skills-legacy-raw.db"))
	defer db.Close(context.Background())
	options := composeServices(t, db, fakeSource)
	options.SkillsFS = skillTestFixture()

	server, err := mcpadapter.NewServer(options)
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server {
		return server.SDKServer()
	}, &sdkmcp.StreamableHTTPOptions{JSONResponse: true})
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	var sessionID string
	post := func(t *testing.T, payload map[string]any) map[string]any {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		request, err := http.NewRequest(http.MethodPost, httpServer.URL, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		request.Header.Set("Mcp-Protocol-Version", "2025-11-25")
		if method, ok := payload["method"].(string); ok {
			request.Header.Set("Mcp-Method", method)
		}
		if sessionID != "" {
			request.Header.Set("Mcp-Session-Id", sessionID)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if id := response.Header.Get("Mcp-Session-Id"); id != "" {
			sessionID = id
		}
		if len(raw) == 0 {
			if response.StatusCode != http.StatusAccepted {
				t.Fatalf("HTTP status = %d, empty body", response.StatusCode)
			}
			return nil
		}
		if response.StatusCode != http.StatusOK {
			t.Fatalf("HTTP status = %d, body = %s", response.StatusCode, raw)
		}
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("decode response: %v; body = %s", err, raw)
		}
		return decoded
	}

	initialized := post(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-11-25",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "legacy-raw-client", "version": "test"},
		},
	})
	if initialized["result"] == nil {
		t.Fatalf("initialize result = %#v", initialized)
	}
	post(t, map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
		"params":  map[string]any{},
	})

	assertMethodNotFound := func(t *testing.T, method string, params map[string]any) {
		t.Helper()
		payload := map[string]any{"jsonrpc": "2.0", "id": 200, "method": method}
		for key, value := range params {
			payload[key] = value
		}
		response := post(t, payload)
		if result, ok := response["result"]; ok && result != nil {
			t.Fatalf("legacy %s params = %#v, unexpectedly returned data = %#v", method, params, result)
		}
		rpcError, ok := response["error"].(map[string]any)
		if !ok || rpcError["code"] != float64(jsonrpc.CodeMethodNotFound) {
			t.Fatalf("legacy %s params = %#v, result = %#v", method, params, response)
		}
	}

	for _, method := range []string{"skills/list", "skills/get"} {
		assertMethodNotFound(t, method, nil)
		assertMethodNotFound(t, method, map[string]any{"params": nil})
	}

	modernMeta := map[string]any{
		sdkmcp.MetaKeyProtocolVersion:    "2026-07-28",
		sdkmcp.MetaKeyClientCapabilities: map[string]any{},
	}
	for _, method := range []string{"skills/list", "skills/get"} {
		for _, key := range []string{"_META", "_Meta"} {
			assertMethodNotFound(t, method, map[string]any{
				"params": map[string]any{key: modernMeta, "uri": "skill://rhizome-task-workflow/SKILL.md"},
			})
		}
		for _, meta := range []any{
			float64(42),
			true,
			"modern",
			[]any{"modern"},
			nil,
		} {
			assertMethodNotFound(t, method, map[string]any{
				"params": map[string]any{"_meta": meta},
			})
		}
	}

	resourceRead := post(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      202,
		"method":  "resources/read",
		"params": map[string]any{
			"_META": modernMeta,
			"uri":   "skill://rhizome-task-workflow/SKILL.md",
		},
	})
	rpcError, ok := resourceRead["error"].(map[string]any)
	if !ok || rpcError["code"] != float64(jsonrpc.CodeInvalidParams) {
		t.Fatalf("legacy resources/read with aliased metadata result = %#v", resourceRead)
	}

	for _, cursor := range []any{float64(1), true, map[string]any{"next": "page"}, []any{"next"}} {
		assertMethodNotFound(t, "skills/list", map[string]any{"params": map[string]any{"cursor": cursor}})
	}
	for _, uri := range []any{float64(1), true, map[string]any{"uri": "skill://rhizome-task-workflow/SKILL.md"}, []any{"skill://rhizome-task-workflow/SKILL.md"}} {
		assertMethodNotFound(t, "skills/get", map[string]any{"params": map[string]any{"uri": uri}})
	}
	for _, params := range []any{float64(1), true, []any{"skills"}} {
		for _, method := range []string{"skills/list", "skills/get"} {
			assertMethodNotFound(t, method, map[string]any{"params": params})
		}
	}

	ping := post(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      201,
		"method":  "ping",
		"params":  map[string]any{},
	})
	if ping["result"] == nil {
		t.Fatalf("legacy ping after skill calls = %#v", ping)
	}
}

func TestSkillDuplicateMetaRawWire(t *testing.T) {
	db, fakeSource := openDatabase(t, filepath.Join(t.TempDir(), "skills-duplicate-meta.db"))
	defer db.Close(context.Background())
	options := composeServices(t, db, fakeSource)
	options.SkillsFS = skillTestFixture()

	server, err := mcpadapter.NewServer(options)
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	clientToServerReader, clientToServerWriter := io.Pipe()
	serverToClientReader, serverToClientWriter := io.Pipe()
	serverTransport := &sdkmcp.IOTransport{
		Reader: clientToServerReader,
		Writer: serverToClientWriter,
	}
	done := make(chan error, 1)
	go func() {
		done <- server.Run(ctx, serverTransport)
	}()
	t.Cleanup(func() {
		_ = clientToServerWriter.Close()
		_ = serverToClientReader.Close()
		cancel()
		<-done
	})

	responseReader := bufio.NewReader(serverToClientReader)
	writeLine := func(t *testing.T, line string) {
		t.Helper()
		if _, err := io.WriteString(clientToServerWriter, line+"\n"); err != nil {
			t.Fatalf("write raw JSON line: %v", err)
		}
	}
	readResponse := func(t *testing.T) map[string]any {
		t.Helper()
		line, err := responseReader.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read raw JSON line: %v", err)
		}
		var response map[string]any
		if err := json.Unmarshal(line, &response); err != nil {
			t.Fatalf("decode raw JSON response %q: %v", line, err)
		}
		return response
	}

	writeLine(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"legacy-duplicate-meta","version":"test"}}}`)
	initialized := readResponse(t)
	if initialized["result"] == nil {
		t.Fatalf("initialize result = %#v", initialized)
	}
	writeLine(t, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`)

	assertMethodNotFound := func(t *testing.T, response map[string]any, method string) {
		t.Helper()
		if result, ok := response["result"]; ok && result != nil {
			t.Fatalf("%s unexpectedly returned data = %#v", method, result)
		}
		rpcError, ok := response["error"].(map[string]any)
		if !ok || rpcError["code"] != float64(jsonrpc.CodeMethodNotFound) {
			t.Fatalf("%s result = %#v", method, response)
		}
	}

	assertModernList := func(t *testing.T, response map[string]any) {
		t.Helper()
		result, ok := response["result"].(map[string]any)
		if !ok || result["resultType"] != "complete" || result["ttlMs"] != float64(0) || result["cacheScope"] != "public" {
			t.Fatalf("modern skills/list result = %#v", response)
		}
	}
	assertModernGet := func(t *testing.T, response map[string]any) {
		t.Helper()
		result, ok := response["result"].(map[string]any)
		if !ok || result["resultType"] != "complete" || result["ttlMs"] != float64(0) || result["cacheScope"] != "public" {
			t.Fatalf("modern skills/get result = %#v", response)
		}
	}
	assertLegacyResourceRead := func(t *testing.T, response map[string]any) {
		t.Helper()
		rpcError, ok := response["error"].(map[string]any)
		if !ok || rpcError["code"] != float64(jsonrpc.CodeInvalidParams) {
			t.Fatalf("legacy resources/read result = %#v", response)
		}
	}
	assertModernResourceRead := func(t *testing.T, response map[string]any) {
		t.Helper()
		result, ok := response["result"].(map[string]any)
		if !ok || result["resultType"] != "complete" || result["ttlMs"] != float64(0) || result["cacheScope"] != "public" {
			t.Fatalf("modern resources/read result = %#v", response)
		}
	}

	tests := []struct {
		name       string
		listParams string
		getParams  string
		readParams string
		wantModern bool
	}{
		{
			name:       "false_then_modern",
			listParams: `"_meta":false,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`,
			getParams:  `"_meta":false,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}},"uri":"skill://rhizome-task-workflow/SKILL.md"`,
			readParams: `"_meta":false,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}},"uri":"skill://rhizome-task-workflow/references/agent-workflow.md"`,
		},
		{
			name:       "split_across_duplicate_objects",
			listParams: `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"},"_meta":{"io.modelcontextprotocol/clientCapabilities":{}}`,
			getParams:  `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"},"_meta":{"io.modelcontextprotocol/clientCapabilities":{}},"uri":"skill://rhizome-task-workflow/SKILL.md"`,
			readParams: `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"},"_meta":{"io.modelcontextprotocol/clientCapabilities":{}},"uri":"skill://rhizome-task-workflow/references/agent-workflow.md"`,
			wantModern: true,
		},
		{
			name:       "modern_then_empty",
			listParams: `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}},"_meta":{}`,
			getParams:  `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}},"_meta":{},"uri":"skill://rhizome-task-workflow/SKILL.md"`,
			readParams: `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}},"_meta":{},"uri":"skill://rhizome-task-workflow/references/agent-workflow.md"`,
			wantModern: true,
		},
		{
			name:       "modern_then_false",
			listParams: `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}},"_meta":false`,
			getParams:  `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}},"_meta":false,"uri":"skill://rhizome-task-workflow/SKILL.md"`,
			readParams: `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}},"_meta":false,"uri":"skill://rhizome-task-workflow/references/agent-workflow.md"`,
		},
	}

	id := 100
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			id++
			writeLine(t, `{"jsonrpc":"2.0","id":`+strconv.Itoa(id)+`,"method":"skills/list","params":{`+test.listParams+`}}`)
			listResponse := readResponse(t)
			id++
			writeLine(t, `{"jsonrpc":"2.0","id":`+strconv.Itoa(id)+`,"method":"skills/get","params":{`+test.getParams+`}}`)
			getResponse := readResponse(t)
			id++
			writeLine(t, `{"jsonrpc":"2.0","id":`+strconv.Itoa(id)+`,"method":"resources/read","params":{`+test.readParams+`}}`)
			readResponseForTest := readResponse(t)

			if test.wantModern {
				assertModernList(t, listResponse)
				assertModernGet(t, getResponse)
				assertModernResourceRead(t, readResponseForTest)
			} else {
				assertMethodNotFound(t, listResponse, "skills/list")
				assertMethodNotFound(t, getResponse, "skills/get")
				assertLegacyResourceRead(t, readResponseForTest)
			}
		})
	}

	writeLine(t, `{"jsonrpc":"2.0","id":999,"method":"ping","params":{}}`)
	ping := readResponse(t)
	if ping["result"] == nil {
		t.Fatalf("ping after duplicate _meta calls = %#v", ping)
	}
}

func TestSkillProfileDoesNotGrantDisabledTools(t *testing.T) {
	db, fakeSource := openDatabase(t, filepath.Join(t.TempDir(), "skills-profile.db"))
	defer db.Close(context.Background())
	for _, test := range []struct {
		name, profile, toolsets, disabledTool string
	}{
		{name: "full"},
		{name: "read-only", profile: "read-only", disabledTool: "create_issue"},
		{name: "issues toolset", toolsets: "issues", disabledTool: "get_changes"},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := composeServices(t, db, fakeSource)
			options.ToolProfile = test.profile
			options.Toolsets = test.toolsets
			baseline, stopBaseline := skillTestConnection(t, options, "2026-07-28", nil)
			defer stopBaseline()
			options.SkillsFS = skillTestFixture()
			client, cleanup := skillTestConnection(t, options, "2026-07-28", nil)
			defer cleanup()
			ctx := context.Background()

			list, err := sdkmcp.CallCustomMethod[*testSkillsListParams, *testSkillsListResult](ctx, client, "skills/list", &testSkillsListParams{})
			if err != nil || len(list.Skills) != 2 {
				t.Fatalf("skills/list = %#v, error = %v", list, err)
			}
			if got, want := skillTestInventory(t, client), skillTestInventory(t, baseline); !reflect.DeepEqual(got, want) {
				t.Fatalf("Skills changed tools or resource inventory:\ngot %v\nwant %v", got, want)
			}
			if test.disabledTool != "" {
				_, err := client.CallTool(ctx, &sdkmcp.CallToolParams{Name: test.disabledTool, Arguments: map[string]any{}})
				if err == nil {
					t.Fatalf("disabled tool %q is callable", test.disabledTool)
				}
			}
		})
	}
}

func skillTestInventory(t *testing.T, client *sdkmcp.ClientSession) []string {
	t.Helper()
	ctx := context.Background()
	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	resources, err := client.ListResources(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	templates, err := client.ListResourceTemplates(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var inventory []string
	for _, tool := range tools.Tools {
		inventory = append(inventory, "tool:"+tool.Name)
	}
	for _, resource := range resources.Resources {
		inventory = append(inventory, "resource:"+resource.URI)
	}
	for _, template := range templates.ResourceTemplates {
		inventory = append(inventory, "template:"+template.URITemplate)
	}
	sort.Strings(inventory)
	return inventory
}

func TestSkillSuppliedInvalidFSFailsConstruction(t *testing.T) {
	db, fakeSource := openDatabase(t, filepath.Join(t.TempDir(), "skills-invalid.db"))
	defer db.Close(context.Background())
	options := composeServices(t, db, fakeSource)
	options.SkillsFS = fstest.MapFS{
		"rhizome-task-workflow/SKILL.md": &fstest.MapFile{Data: []byte("missing approved assets")},
	}
	if _, err := mcpadapter.NewServer(options); err == nil {
		t.Fatal("NewServer() accepted invalid SkillsFS")
	}
}

func TestSkillModernRawMetadataWithoutClientInfo(t *testing.T) {
	db, fakeSource := openDatabase(t, filepath.Join(t.TempDir(), "skills-raw.db"))
	defer db.Close(context.Background())
	options := composeServices(t, db, fakeSource)
	options.SkillsFS = skillTestFixture()

	server, err := mcpadapter.NewServer(options)
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server {
		return server.SDKServer()
	}, &sdkmcp.StreamableHTTPOptions{JSONResponse: true, Stateless: true})
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	post := func(t *testing.T, payload map[string]any, allowError ...bool) map[string]any {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		request, err := http.NewRequest(http.MethodPost, httpServer.URL, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		request.Header.Set("Mcp-Protocol-Version", "2026-07-28")
		if method, ok := payload["method"].(string); ok {
			request.Header.Set("Mcp-Method", method)
			if method == "resources/read" {
				if params, ok := payload["params"].(map[string]any); ok {
					if uri, ok := params["uri"].(string); ok {
						request.Header.Set("Mcp-Name", uri)
					}
				}
			}
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK && !(len(allowError) > 0 && allowError[0] &&
			(response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusNotFound)) {
			t.Fatalf("HTTP status = %d, body = %s", response.StatusCode, raw)
		}
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("decode response: %v; body = %s", err, raw)
		}
		if rpcError, ok := decoded["error"]; ok && (len(allowError) == 0 || !allowError[0]) {
			t.Fatalf("JSON-RPC error = %#v", rpcError)
		}
		return decoded
	}

	modernMeta := map[string]any{
		sdkmcp.MetaKeyProtocolVersion:    "2026-07-28",
		sdkmcp.MetaKeyClientCapabilities: map[string]any{},
	}

	for _, cursor := range []any{float64(1), true, map[string]any{"next": "page"}, []any{"next"}, nil} {
		invalid := post(t, map[string]any{
			"jsonrpc": "2.0",
			"id":      100,
			"method":  "skills/list",
			"params":  map[string]any{"_meta": modernMeta, "cursor": cursor},
		}, true)
		rpcError, ok := invalid["error"].(map[string]any)
		if !ok || rpcError["code"] != float64(jsonrpc.CodeInvalidParams) {
			t.Fatalf("modern malformed skills/list cursor = %#v, result = %#v", cursor, invalid)
		}
	}
	for _, uri := range []any{float64(1), true, map[string]any{"uri": "skill://rhizome-task-workflow/SKILL.md"}, []any{"skill://rhizome-task-workflow/SKILL.md"}, nil} {
		invalid := post(t, map[string]any{
			"jsonrpc": "2.0",
			"id":      101,
			"method":  "skills/get",
			"params":  map[string]any{"_meta": modernMeta, "uri": uri},
		}, true)
		rpcError, ok := invalid["error"].(map[string]any)
		if !ok || rpcError["code"] != float64(jsonrpc.CodeInvalidParams) {
			t.Fatalf("modern malformed skills/get uri = %#v, result = %#v", uri, invalid)
		}
	}
	for _, params := range []any{float64(1), true, []any{"skills"}} {
		for _, method := range []string{"skills/list", "skills/get"} {
			invalid := post(t, map[string]any{
				"jsonrpc": "2.0",
				"id":      102,
				"method":  method,
				"params":  params,
			}, true)
			rpcError, ok := invalid["error"].(map[string]any)
			if !ok || rpcError["code"] != float64(jsonrpc.CodeInvalidParams) {
				t.Fatalf("modern %s top-level params without metadata = %#v, result = %#v", method, params, invalid)
			}
		}
	}

	discovered := post(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "server/discover",
		"params":  map[string]any{"_meta": modernMeta},
	})
	discoverResult, ok := discovered["result"].(map[string]any)
	if !ok {
		t.Fatalf("server/discover result = %#v", discovered)
	}
	capabilities, ok := discoverResult["capabilities"].(map[string]any)
	if !ok {
		t.Fatalf("server/discover capabilities = %#v", discoverResult["capabilities"])
	}
	if capabilities["resources"] == nil {
		t.Fatalf("server/discover capabilities = %#v, missing resources", capabilities)
	}
	extensions, ok := capabilities["extensions"].(map[string]any)
	if !ok {
		t.Fatalf("server/discover extensions = %#v", capabilities["extensions"])
	}
	skillsSettings, ok := extensions[skillsExtensionNameForTest].(map[string]any)
	if !ok || len(skillsSettings) != 0 {
		t.Fatalf("server/discover Skills settings = %#v", extensions[skillsExtensionNameForTest])
	}

	directGet := post(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "skills/get",
		"params":  map[string]any{"_meta": modernMeta, "uri": "skill://rhizome-task-workflow/SKILL.md"},
	})
	getResult, ok := directGet["result"].(map[string]any)
	if !ok || getResult["resultType"] != "complete" || getResult["ttlMs"] != float64(0) || getResult["cacheScope"] != "public" {
		t.Fatalf("skills/get result = %#v", directGet)
	}

	listed := post(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "skills/list",
		"params":  map[string]any{"_meta": modernMeta, "cursor": ""},
	})
	listResult, ok := listed["result"].(map[string]any)
	if !ok {
		t.Fatalf("skills/list result = %#v", listed)
	}
	if listResult["resultType"] != "complete" || listResult["ttlMs"] != float64(0) || listResult["cacheScope"] != "public" {
		t.Fatalf("skills/list cache/result = %#v", listResult)
	}
	if _, ok := listResult["nextCursor"]; ok {
		t.Fatalf("skills/list unexpectedly returned nextCursor: %#v", listResult)
	}
	skills, ok := listResult["skills"].([]any)
	if !ok || len(skills) != 2 || !reflect.DeepEqual(skills[1], getResult["skill"]) {
		t.Fatalf("skills/list and direct get differ: list=%#v get=%#v", listResult, getResult)
	}

	listedAbsent := post(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "skills/list",
		"params":  map[string]any{"_meta": modernMeta},
	})
	if _, ok := listedAbsent["result"].(map[string]any); !ok {
		t.Fatalf("skills/list with absent cursor result = %#v", listedAbsent)
	}

	listedAliasedCursor := post(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      8,
		"method":  "skills/list",
		"params":  map[string]any{"_meta": modernMeta, "Cursor": "next"},
	})
	if _, ok := listedAliasedCursor["result"].(map[string]any); !ok {
		t.Fatalf("skills/list with aliased cursor result = %#v", listedAliasedCursor)
	}

	aliasedURI := post(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      9,
		"method":  "skills/get",
		"params": map[string]any{
			"_meta": modernMeta,
			"URI":   "skill://rhizome-task-workflow/SKILL.md",
		},
	}, true)
	rpcError, ok := aliasedURI["error"].(map[string]any)
	if !ok || rpcError["code"] != float64(jsonrpc.CodeInvalidParams) {
		t.Fatalf("modern skills/get with aliased URI result = %#v", aliasedURI)
	}

	unknownGet := post(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "skills/get",
		"params":  map[string]any{"_meta": modernMeta, "uri": "skill://unknown/SKILL.md"},
	}, true)
	rpcError, ok = unknownGet["error"].(map[string]any)
	if !ok || rpcError["code"] != float64(jsonrpc.CodeInvalidParams) {
		t.Fatalf("modern unknown skills/get result = %#v", unknownGet)
	}

	read := post(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "resources/read",
		"params": map[string]any{
			"_meta": modernMeta,
			"uri":   "skill://rhizome-task-workflow/references/agent-workflow.md",
		},
	})
	readResult, ok := read["result"].(map[string]any)
	if !ok {
		t.Fatalf("resources/read result = %#v", read)
	}
	if readResult["resultType"] != "complete" || readResult["ttlMs"] != float64(0) || readResult["cacheScope"] != "public" {
		t.Fatalf("resources/read cache/result = %#v", readResult)
	}
	contents, ok := readResult["contents"].([]any)
	if !ok || len(contents) != 1 {
		t.Fatalf("resources/read contents = %#v", readResult["contents"])
	}
	content, ok := contents[0].(map[string]any)
	if !ok || content["uri"] != "skill://rhizome-task-workflow/references/agent-workflow.md" ||
		content["mimeType"] != "text/markdown" || content["text"] != "# Agent\n" {
		t.Fatalf("resources/read content = %#v", content)
	}

	directory := post(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "resources/directory/read",
		"params":  map[string]any{"_meta": modernMeta, "uri": "skill://rhizome-task-workflow"},
	}, true)
	directoryError, directoryOK := directory["error"].(map[string]any)
	if !directoryOK || directoryError["code"] != float64(jsonrpc.CodeMethodNotFound) {
		t.Fatalf("unsupported directory read result = %#v", directory)
	}
}
