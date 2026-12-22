//go:build integration

package integration_test

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

const modernSkillsProtocol = "2026-07-28"

type skillsRPCError struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type skillsRPCEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *skillsRPCError `json:"error,omitempty"`
	RawBody []byte          `json:"-"`
}

type skillsTransport interface {
	call(method string, params map[string]any) (*skillsRPCEnvelope, int, http.Header)
}

type skillsHTTPTransport struct {
	t        *testing.T
	endpoint string
	protocol string
}

func (t skillsHTTPTransport) call(method string, params map[string]any) (*skillsRPCEnvelope, int, http.Header) {
	protocol := t.protocol
	if protocol == "" {
		protocol = modernSkillsProtocol
	}
	return postSkillsHTTP(t.t, t.endpoint, protocol, "", method, params)
}

type skillsStdioTransport struct {
	t         *testing.T
	cmd       *exec.Cmd
	stdin     ioWriteCloser
	lines     chan skillsStdioLine
	stderr    *capturedOutput
	wait      chan error
	closeOnce sync.Once
	nextID    int64
}

type ioWriteCloser interface {
	Write(p []byte) (n int, err error)
	Close() error
}

type skillsStdioLine struct {
	data []byte
	err  error
}

func startSkillsStdio(t *testing.T, env integrationEnvironment, consumerDir string, extraArgs ...string) *skillsStdioTransport {
	t.Helper()
	args := append([]string{"--data-root", env.dataRoot, "serve"}, extraArgs...)
	cmd := exec.Command(integrationBinary, args...)
	cmd.Dir = consumerDir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("open stdio stdin: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("open stdio stdout: %v", err)
	}
	stderrReader, stderrWriter := io.Pipe()
	stderr := &capturedOutput{}
	cmd.Stderr = stderrWriter
	if err := cmd.Start(); err != nil {
		t.Fatalf("start production stdio server: %v", err)
	}
	var stderrWG sync.WaitGroup
	stderrWG.Add(1)
	go func() {
		defer stderrWG.Done()
		scanner := bufio.NewScanner(stderrReader)
		for scanner.Scan() {
			stderr.WriteString(scanner.Text() + "\n")
		}
		_ = stderrReader.Close()
	}()

	lines := make(chan skillsStdioLine, 16)
	go func() {
		reader := bufio.NewReader(stdout)
		for {
			line, err := reader.ReadBytes('\n')
			if len(line) > 0 {
				lines <- skillsStdioLine{data: line}
			}
			if err != nil {
				lines <- skillsStdioLine{err: err}
				return
			}
		}
	}()
	wait := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		_ = stderrWriter.Close()
		stderrWG.Wait()
		wait <- err
	}()

	session := &skillsStdioTransport{t: t, cmd: cmd, stdin: stdin, lines: lines, stderr: stderr, wait: wait}
	t.Cleanup(func() { session.close() })
	return session
}

func (s *skillsStdioTransport) close() {
	s.closeOnce.Do(func() {
		_ = s.stdin.Close()
		select {
		case <-s.wait:
		case <-time.After(integrationTimeout):
			if s.cmd.Process != nil {
				_ = s.cmd.Process.Kill()
			}
			<-s.wait
		}
	})
}

func (s *skillsStdioTransport) call(method string, params map[string]any) (*skillsRPCEnvelope, int, http.Header) {
	s.nextID++
	payload := map[string]any{"jsonrpc": "2.0", "id": s.nextID, "method": method, "params": params}
	data, err := json.Marshal(payload)
	if err != nil {
		s.t.Fatalf("marshal %s request: %v", method, err)
	}
	data = append(data, '\n')
	if _, err := s.stdin.Write(data); err != nil {
		s.t.Fatalf("write %s request: %v\nstderr:\n%s", method, err, s.stderr.String())
	}
	select {
	case line := <-s.lines:
		if line.err != nil {
			s.t.Fatalf("read %s response: %v\nstderr:\n%s", method, line.err, s.stderr.String())
		}
		var envelope skillsRPCEnvelope
		if err := json.Unmarshal(bytes.TrimSpace(line.data), &envelope); err != nil {
			s.t.Fatalf("decode %s response %q: %v", method, bytes.TrimSpace(line.data), err)
		}
		return &envelope, 200, nil
	case <-time.After(integrationTimeout):
		s.t.Fatalf("timed out waiting for %s\nstderr:\n%s", method, s.stderr.String())
		return nil, 0, nil
	}
}

func postSkillsHTTP(t *testing.T, endpoint, protocolVersion, sessionID, method string, params map[string]any) (*skillsRPCEnvelope, int, http.Header) {
	t.Helper()
	payloadParams := params
	payload := map[string]any{"jsonrpc": "2.0", "id": "skills-conformance", "method": method, "params": payloadParams}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s request: %v", method, err)
	}
	request, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		t.Fatalf("create %s request: %v", method, err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Mcp-Protocol-Version", protocolVersion)
	request.Header.Set("Mcp-Method", method)
	if sessionID != "" {
		request.Header.Set("Mcp-Session-Id", sessionID)
	}
	if method == "tools/call" {
		if name, _ := payloadParams["name"].(string); name != "" {
			request.Header.Set("Mcp-Name", name)
		}
	}
	if method == "resources/read" {
		if uri, _ := payloadParams["uri"].(string); uri != "" {
			request.Header.Set("Mcp-Name", uri)
		}
	}
	client := &http.Client{Timeout: integrationTimeout}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("send %s request: %v", method, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read %s response: %v", method, err)
	}
	var envelope skillsRPCEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode %s response %q: %v", method, bytes.TrimSpace(body), err)
	}
	envelope.RawBody = body
	return &envelope, response.StatusCode, response.Header
}

type skillsCanonicalFile struct {
	URI      string
	Relative string
	Data     []byte
	Size     int
	SHA256   string
	MIME     string
	Front    map[string]any
}

func modernSkillsParams(extra map[string]any) map[string]any {
	params := map[string]any{}
	for key, value := range extra {
		params[key] = value
	}
	params["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    modernSkillsProtocol,
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	return params
}

func skillsCanonicalFiles(t *testing.T) []skillsCanonicalFile {
	t.Helper()
	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve integration source path")
	}
	repository := filepath.Clean(filepath.Join(filepath.Dir(sourceFile), ".."))
	specs := []struct {
		relative string
		uri      string
	}{
		{"rhizome-execution-plan/SKILL.md", "skill://rhizome-execution-plan/SKILL.md"},
		{"rhizome-execution-plan/references/execution-note.md", "skill://rhizome-execution-plan/references/execution-note.md"},
		{"rhizome-execution-plan/references/plan-map.md", "skill://rhizome-execution-plan/references/plan-map.md"},
		{"rhizome-execution-plan/references/routing.md", "skill://rhizome-execution-plan/references/routing.md"},
		{"rhizome-execution-plan/scripts/plan_snapshot.py", "skill://rhizome-execution-plan/scripts/plan_snapshot.py"},
		{"rhizome-task-workflow/SKILL.md", "skill://rhizome-task-workflow/SKILL.md"},
		{"rhizome-task-workflow/references/agent-workflow.md", "skill://rhizome-task-workflow/references/agent-workflow.md"},
		{"rhizome-task-workflow/references/issue-lifecycle.md", "skill://rhizome-task-workflow/references/issue-lifecycle.md"},
		{"rhizome-task-workflow/references/multi-agent-handoff.md", "skill://rhizome-task-workflow/references/multi-agent-handoff.md"},
	}
	files := make([]skillsCanonicalFile, 0, len(specs))
	for _, spec := range specs {
		path := filepath.Join(repository, ".github", "skills", filepath.FromSlash(spec.relative))
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read canonical skill file %s: %v", spec.relative, err)
		}
		sum := sha256.Sum256(data)
		mime := "text/markdown"
		if strings.HasSuffix(spec.uri, ".py") {
			mime = "text/x-python"
		}
		front := map[string]any{}
		if strings.HasSuffix(spec.relative, "SKILL.md") {
			front = parseSkillsFrontmatter(t, spec.relative, data)
		}
		files = append(files, skillsCanonicalFile{
			URI: spec.uri, Relative: spec.relative, Data: data, Size: len(data),
			SHA256: "sha256:" + hex.EncodeToString(sum[:]), MIME: mime, Front: front,
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].URI < files[j].URI })
	return files
}

func parseSkillsFrontmatter(t *testing.T, relative string, data []byte) map[string]any {
	t.Helper()
	text := string(data)
	if !strings.HasPrefix(text, "---\n") {
		t.Fatalf("canonical %s does not start with YAML frontmatter", relative)
	}
	rest := text[len("---\n"):]
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		t.Fatalf("canonical %s has unterminated YAML frontmatter", relative)
	}
	var front map[string]any
	if err := yaml.Unmarshal([]byte(rest[:end]), &front); err != nil {
		t.Fatalf("parse canonical %s frontmatter: %v", relative, err)
	}
	return front
}

func decodeSkillsResult(t *testing.T, envelope *skillsRPCEnvelope) map[string]any {
	t.Helper()
	if envelope.Error != nil {
		t.Fatalf("unexpected JSON-RPC error code=%d message=%q", envelope.Error.Code, envelope.Error.Message)
	}
	var result map[string]any
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return result
}

func assertSkillsCache(t *testing.T, result map[string]any) {
	t.Helper()
	if result["resultType"] != "complete" {
		t.Fatalf("resultType = %#v, want complete", result["resultType"])
	}
	if ttl, ok := result["ttlMs"].(float64); !ok || ttl != 0 {
		t.Fatalf("ttlMs = %#v, want 0", result["ttlMs"])
	}
	if result["cacheScope"] != "public" {
		t.Fatalf("cacheScope = %#v, want public", result["cacheScope"])
	}
}

func assertSkillsRPCCode(t *testing.T, envelope *skillsRPCEnvelope, want int64) {
	t.Helper()
	if envelope.Error == nil {
		t.Fatalf("missing JSON-RPC error, result=%s", string(envelope.Result))
	}
	if envelope.Error.Code != want {
		t.Fatalf("JSON-RPC code = %d, want %d (message=%q)", envelope.Error.Code, want, envelope.Error.Message)
	}
}

func assertSkillsFrontmatter(t *testing.T, canonical skillsCanonicalFile, entry map[string]any) {
	t.Helper()
	if len(canonical.Front) == 0 {
		t.Fatalf("canonical %s has no frontmatter", canonical.URI)
	}
	frontmatter, ok := entry["frontmatter"].(map[string]any)
	if !ok {
		t.Fatalf("serialized skill %s missing frontmatter object: %#v", canonical.URI, entry)
	}
	if !reflect.DeepEqual(frontmatter, canonical.Front) {
		t.Fatalf("serialized skill %s frontmatter = %#v, want exact canonical decoded YAML %#v", canonical.URI, frontmatter, canonical.Front)
	}
}

func rawResultTools(t *testing.T, transport skillsTransport) []string {
	t.Helper()
	envelope, _, _ := transport.call("tools/list", modernSkillsParams(map[string]any{}))
	result := decodeSkillsResult(t, envelope)
	tools, _ := result["tools"].([]any)
	names := make([]string, 0, len(tools))
	for _, item := range tools {
		tool, _ := item.(map[string]any)
		if name, _ := tool["name"].(string); name != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func rawResultResources(t *testing.T, transport skillsTransport) ([]string, []string) {
	t.Helper()
	list, _, _ := transport.call("resources/list", modernSkillsParams(map[string]any{}))
	listResult := decodeSkillsResult(t, list)
	resources, _ := listResult["resources"].([]any)
	resourceURIs := make([]string, 0, len(resources))
	for _, item := range resources {
		resource, _ := item.(map[string]any)
		if uri, _ := resource["uri"].(string); uri != "" {
			resourceURIs = append(resourceURIs, uri)
		}
	}
	sort.Strings(resourceURIs)

	templates, _, _ := transport.call("resources/templates/list", modernSkillsParams(map[string]any{}))
	templateResult := decodeSkillsResult(t, templates)
	templateItems, _ := templateResult["resourceTemplates"].([]any)
	templateURIs := make([]string, 0, len(templateItems))
	for _, item := range templateItems {
		template, _ := item.(map[string]any)
		if uri, _ := template["uriTemplate"].(string); uri != "" {
			templateURIs = append(templateURIs, uri)
		}
	}
	sort.Strings(templateURIs)
	return resourceURIs, templateURIs
}

func assertStaticGuidesAndTemplates(t *testing.T, transport skillsTransport) {
	t.Helper()
	resources, templates := rawResultResources(t, transport)
	wantResources := []string{
		"rhizome://guides/agent-workflow",
		"rhizome://guides/issue-lifecycle",
		"rhizome://guides/multi-agent-handoff",
	}
	wantTemplates := []string{
		"rhizome://issues/{issue_id}/brief",
		"rhizome://projects/{project_ref}/brief",
		"rhizome://projects/{project_ref}/issues/{issue_id}/brief",
	}
	sort.Strings(wantResources)
	sort.Strings(wantTemplates)
	if !reflect.DeepEqual(resources, wantResources) {
		t.Fatalf("static guide resources = %v, want %v", resources, wantResources)
	}
	if !reflect.DeepEqual(templates, wantTemplates) {
		t.Fatalf("resource templates = %v, want %v", templates, wantTemplates)
	}
}

func assertSkillsDiscovery(t *testing.T, transport skillsTransport) {
	t.Helper()
	envelope, _, _ := transport.call("server/discover", modernSkillsParams(map[string]any{}))
	result := decodeSkillsResult(t, envelope)
	capabilities, _ := result["capabilities"].(map[string]any)
	if _, ok := capabilities["resources"].(map[string]any); !ok {
		t.Fatalf("server/discover capabilities.resources is not an object: %#v", capabilities["resources"])
	}
	extensions, _ := capabilities["extensions"].(map[string]any)
	settings, ok := extensions["io.modelcontextprotocol/skills"].(map[string]any)
	if !ok {
		t.Fatalf("server/discover missing skills extension: %#v", result)
	}
	if len(settings) != 0 {
		t.Fatalf("skills extension settings = %#v, want empty object", settings)
	}
}

func exerciseModernSkillsTransport(t *testing.T, transport skillsTransport) {
	t.Helper()
	assertSkillsDiscovery(t, transport)
	toolsBefore := rawResultTools(t, transport)

	canonical := skillsCanonicalFiles(t)
	entryURIs := []string{
		"skill://rhizome-execution-plan/SKILL.md",
		"skill://rhizome-task-workflow/SKILL.md",
	}
	getEntries := make(map[string]map[string]any)
	for _, uri := range entryURIs {
		envelope, _, _ := transport.call("skills/get", modernSkillsParams(map[string]any{"uri": uri}))
		result := decodeSkillsResult(t, envelope)
		assertSkillsCache(t, result)
		skill, ok := result["skill"].(map[string]any)
		if !ok {
			t.Fatalf("skills/get %s missing skill object: %#v", uri, result)
		}
		getEntries[uri] = skill
	}

	listEnvelope, _, _ := transport.call("skills/list", modernSkillsParams(map[string]any{}))
	listResult := decodeSkillsResult(t, listEnvelope)
	assertSkillsCache(t, listResult)
	if _, exists := listResult["nextCursor"]; exists {
		t.Fatalf("skills/list unexpectedly returned nextCursor: %#v", listResult["nextCursor"])
	}
	skills, ok := listResult["skills"].([]any)
	if !ok {
		t.Fatalf("skills/list missing skills array: %#v", listResult)
	}
	if len(skills) != 2 {
		t.Fatalf("skills/list returned %d entries, want 2", len(skills))
	}
	listEntries := make(map[string]map[string]any)
	gotURIs := make([]string, 0, 2)
	for _, item := range skills {
		entry, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("skills/list entry is %T, want object", item)
		}
		uri, _ := entry["uri"].(string)
		gotURIs = append(gotURIs, uri)
		listEntries[uri] = entry
	}
	if !reflect.DeepEqual(gotURIs, entryURIs) {
		t.Fatalf("skills/list URI order = %v, want %v", gotURIs, entryURIs)
	}
	for _, uri := range entryURIs {
		if !reflect.DeepEqual(getEntries[uri], listEntries[uri]) {
			t.Fatalf("skills/get and skills/list differ for %s\nget=%#v\nlist=%#v", uri, getEntries[uri], listEntries[uri])
		}
	}

	manifestSeen := make(map[string]int)
	for _, skillURI := range entryURIs {
		entry := listEntries[skillURI]
		resources, ok := entry["resources"].([]any)
		if !ok {
			t.Fatalf("skill %s missing resources array", skillURI)
		}
		last := ""
		for _, item := range resources {
			resource, ok := item.(map[string]any)
			if !ok {
				t.Fatalf("skill %s manifest resource is %T", skillURI, item)
			}
			uri, _ := resource["uri"].(string)
			if uri == "" {
				t.Fatalf("skill %s manifest resource missing uri: %#v", skillURI, resource)
			}
			if last != "" && uri < last {
				t.Fatalf("skill %s resources are not URI-sorted: %q before %q", skillURI, last, uri)
			}
			last = uri
			manifestSeen[uri]++
		}
	}
	if len(manifestSeen) != len(canonical) {
		t.Fatalf("manifest unique URI count = %d, want %d", len(manifestSeen), len(canonical))
	}
	for uri, count := range manifestSeen {
		if count != 1 {
			t.Fatalf("manifest URI %s occurrence count = %d, want 1", uri, count)
		}
	}

	for _, file := range canonical {
		entryURI := ""
		if strings.HasPrefix(file.URI, "skill://rhizome-execution-plan/") {
			entryURI = "skill://rhizome-execution-plan/SKILL.md"
		} else {
			entryURI = "skill://rhizome-task-workflow/SKILL.md"
		}
		entry := listEntries[entryURI]
		resources, _ := entry["resources"].([]any)
		found := 0
		for _, item := range resources {
			resource, _ := item.(map[string]any)
			if resource["uri"] != file.URI {
				continue
			}
			found++
			size, ok := resource["size"].(float64)
			if !ok || size != float64(file.Size) {
				t.Fatalf("manifest %s size = %#v, want %d", file.URI, resource["size"], file.Size)
			}
			digest, digestExists := resource["digest"].(string)
			if !digestExists {
				t.Fatalf("manifest %s missing required digest field: %#v", file.URI, resource)
			}
			if _, hasLegacySHA := resource["sha256"]; hasLegacySHA {
				t.Fatalf("manifest %s unexpectedly contains sha256 fallback: %#v", file.URI, resource)
			}
			if digest != file.SHA256 {
				t.Fatalf("manifest %s digest = %q, want %q", file.URI, digest, file.SHA256)
			}
		}
		if found != 1 {
			t.Fatalf("manifest %s occurrence count = %d, want 1", file.URI, found)
		}
	}

	for _, uri := range entryURIs {
		entry := listEntries[uri]
		skillFrontURI, _ := entry["uri"].(string)
		for _, file := range canonical {
			if file.URI == skillFrontURI {
				assertSkillsFrontmatter(t, file, entry)
			}
		}
	}

	for _, file := range canonical {
		envelope, _, _ := transport.call("resources/read", modernSkillsParams(map[string]any{"uri": file.URI}))
		result := decodeSkillsResult(t, envelope)
		assertSkillsCache(t, result)
		contents, ok := result["contents"].([]any)
		if !ok || len(contents) != 1 {
			t.Fatalf("resources/read %s contents = %#v, want exactly one", file.URI, result["contents"])
		}
		content, ok := contents[0].(map[string]any)
		if !ok {
			t.Fatalf("resources/read %s content is %T", file.URI, contents[0])
		}
		if content["uri"] != file.URI {
			t.Fatalf("resources/read %s URI = %#v", file.URI, content["uri"])
		}
		if content["mimeType"] != file.MIME {
			t.Fatalf("resources/read %s MIME = %#v, want %q", file.URI, content["mimeType"], file.MIME)
		}
		text, _ := content["text"].(string)
		if !utf8.ValidString(text) {
			t.Fatalf("resources/read %s returned invalid UTF-8", file.URI)
		}
		if !bytes.Equal([]byte(text), file.Data) {
			t.Fatalf("resources/read %s raw bytes differ from canonical file", file.URI)
		}
		if len([]byte(text)) != file.Size {
			t.Fatalf("resources/read %s byte size = %d, want %d", file.URI, len([]byte(text)), file.Size)
		}
	}

	assertSkillsRPCCode(t, mustSkillsCall(t, transport, "skills/list", modernSkillsParams(map[string]any{"cursor": "unsupported"})), -32602)
	assertSkillsRPCCode(t, mustSkillsCall(t, transport, "skills/get", modernSkillsParams(map[string]any{"uri": "skill://unknown/SKILL.md"})), -32602)
	assertSkillsRPCCode(t, mustSkillsCall(t, transport, "skills/get", modernSkillsParams(map[string]any{"uri": "skill://rhizome-task-workflow/references/issue-lifecycle.md"})), -32602)
	assertSkillsRPCCode(t, mustSkillsCall(t, transport, "skills/get", modernSkillsParams(map[string]any{"uri": "skill://rhizome-task-workflow/../rhizome-task-workflow/SKILL.md"})), -32602)
	assertSkillsRPCCode(t, mustSkillsCall(t, transport, "skills/get", modernSkillsParams(map[string]any{"uri": "skill://rhizome-task-workflow/%53KILL.md"})), -32602)

	for _, uri := range []string{
		"skill://rhizome-task-workflow/../rhizome-task-workflow/SKILL.md",
		"skill://rhizome-task-workflow/%53KILL.md",
		"skill://rhizome-task-workflow/references/../references/agent-workflow.md",
		"rhizome://skills/rhizome-task-workflow/SKILL.md",
		"skill://rhizome-task-workflow/references/unapproved.md",
		"skill://rhizome-release/SKILL.md",
	} {
		assertSkillsRPCCode(t, mustSkillsCall(t, transport, "resources/read", modernSkillsParams(map[string]any{"uri": uri})), -32602)
	}
	assertSkillsRPCCode(t, mustSkillsCall(t, transport, "resources/directory/read", modernSkillsParams(map[string]any{"uri": "skill://rhizome-task-workflow"})), -32601)

	assertStaticGuidesAndTemplates(t, transport)

	for _, tc := range []struct {
		name   string
		params map[string]any
	}{
		{"missing-capabilities", map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": modernSkillsProtocol}}},
		{"malformed-capabilities", modernSkillsParams(map[string]any{})},
		{"unsupported-version", map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "2025-11-24", "io.modelcontextprotocol/clientCapabilities": map[string]any{}}}},
		{"malformed-client-info", map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": modernSkillsProtocol, "io.modelcontextprotocol/clientCapabilities": map[string]any{}, "io.modelcontextprotocol/clientInfo": "not-an-object"}}},
	} {
		params := tc.params
		if tc.name == "malformed-capabilities" {
			params["_meta"].(map[string]any)["io.modelcontextprotocol/clientCapabilities"] = "not-an-object"
		}
		envelope, _, _ := transport.call("tools/list", params)
		wantCode := int64(-32602)
		if tc.name == "unsupported-version" {
			switch transport.(type) {
			case *skillsStdioTransport:
				wantCode = -32022
			case skillsHTTPTransport:
				wantCode = -32020
			default:
				t.Fatalf("unsupported transport type %T", transport)
			}
		}
		assertSkillsRPCCode(t, envelope, wantCode)
	}

	toolsAfter := rawResultTools(t, transport)
	if !reflect.DeepEqual(toolsBefore, toolsAfter) {
		t.Fatalf("tool inventory changed after Skills operations\nbefore=%v\nafter=%v", toolsBefore, toolsAfter)
	}
}

func mustSkillsCall(t *testing.T, transport skillsTransport, method string, params map[string]any) *skillsRPCEnvelope {
	t.Helper()
	envelope, _, _ := transport.call(method, params)
	return envelope
}

func legacySkillsHTTP(t *testing.T, env integrationEnvironment, endpoint string) {
	envelope, status, _ := postSkillsHTTP(t, endpoint, "2025-11-25", "", "initialize", map[string]any{
		"protocolVersion": "2025-11-25",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "legacy-skills-client", "version": "1.0"},
	})
	if status < 200 || status >= 300 || envelope.Error != nil {
		t.Fatalf("legacy initialize failed: status=%d envelope=%#v", status, envelope)
	}
	assertLegacyInitializeOmitsSkills(t, envelope)

	assertLegacyInventoryAndSkills(t, env, skillsHTTPTransport{t: t, endpoint: endpoint, protocol: "2025-11-25"}, "2025-11-25")
}

func legacySkillsStdio(t *testing.T, env integrationEnvironment, session *skillsStdioTransport) {
	envelope, _, _ := session.call("initialize", map[string]any{
		"protocolVersion": "2025-11-25",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "legacy-skills-client", "version": "1.0"},
	})
	if envelope.Error != nil {
		t.Fatalf("legacy initialize failed: %#v", envelope.Error)
	}
	assertLegacyInitializeOmitsSkills(t, envelope)
	payload := map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized", "params": map[string]any{}}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal initialized notification: %v", err)
	}
	data = append(data, '\n')
	if _, err := session.stdin.Write(data); err != nil {
		t.Fatalf("write initialized notification: %v", err)
	}
	assertLegacyInventoryAndSkills(t, env, session, "2025-11-25")
}

func assertLegacyInitializeOmitsSkills(t *testing.T, envelope *skillsRPCEnvelope) {
	t.Helper()
	if envelope.Error != nil {
		t.Fatalf("legacy initialize returned JSON-RPC error: %#v", envelope.Error)
	}
	var result map[string]any
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		t.Fatalf("decode legacy initialize result: %v", err)
	}
	capabilities, ok := result["capabilities"].(map[string]any)
	if !ok {
		t.Fatalf("legacy initialize result missing capabilities object: %#v", result)
	}
	if extensions, ok := capabilities["extensions"].(map[string]any); ok {
		if _, present := extensions["io.modelcontextprotocol/skills"]; present {
			t.Fatalf("legacy initialize unexpectedly advertises Skills extension: %#v", extensions)
		}
	}
}

func assertLegacyInventoryAndSkills(t *testing.T, env integrationEnvironment, transport skillsTransport, protocol string) {
	t.Helper()
	listParams := map[string]any{}
	skillsList, status, _ := transport.call("skills/list", listParams)
	if status < 200 || status >= 300 {
		t.Fatalf("legacy skills/list HTTP status = %d envelope=%#v body=%q", status, skillsList, skillsList.RawBody)
	}
	assertSkillsRPCCode(t, skillsList, -32601)
	skillsGet, _, _ := transport.call("skills/get", map[string]any{"uri": "skill://rhizome-task-workflow/SKILL.md"})
	assertSkillsRPCCode(t, skillsGet, -32601)
	skillRead, _, _ := transport.call("resources/read", map[string]any{"uri": "skill://rhizome-task-workflow/SKILL.md"})
	assertSkillsRPCCode(t, skillRead, -32602)

	resources, templates := rawLegacyResources(t, transport)
	wantResources := []string{
		"rhizome://guides/agent-workflow",
		"rhizome://guides/issue-lifecycle",
		"rhizome://guides/multi-agent-handoff",
	}
	wantTemplates := []string{
		"rhizome://issues/{issue_id}/brief",
		"rhizome://projects/{project_ref}/brief",
		"rhizome://projects/{project_ref}/issues/{issue_id}/brief",
	}
	sort.Strings(wantResources)
	sort.Strings(wantTemplates)
	if !reflect.DeepEqual(resources, wantResources) {
		t.Fatalf("legacy static guides = %v, want %v", resources, wantResources)
	}
	if !reflect.DeepEqual(templates, wantTemplates) {
		t.Fatalf("legacy templates = %v, want %v", templates, wantTemplates)
	}

	envelope, _, _ := transport.call("resources/read", map[string]any{"uri": "rhizome://guides/agent-workflow"})
	result := decodeSkillsResult(t, envelope)
	contents, ok := result["contents"].([]any)
	if !ok || len(contents) != 1 {
		t.Fatalf("legacy guide read contents = %#v", result)
	}

	envelope, _, _ = transport.call("tools/list", map[string]any{})
	toolsResult := decodeSkillsResult(t, envelope)
	tools, _ := toolsResult["tools"].([]any)
	names := make([]string, 0, len(tools))
	for _, item := range tools {
		tool, _ := item.(map[string]any)
		if name, _ := tool["name"].(string); name != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, required := range []string{"get_project", "create_issue", "claim_issue", "finish_attempt"} {
		found := false
		for _, name := range names {
			if name == required {
				found = true
			}
		}
		if !found {
			t.Fatalf("legacy tools/list missing %q: %v", required, names)
		}
	}

	openEnvelope, _, _ := transport.call("tools/call", map[string]any{
		"name":      "open_project",
		"arguments": map[string]any{"project_root": env.repository},
	})
	openResult := decodeSkillsResult(t, openEnvelope)
	if isError, ok := openResult["isError"].(bool); ok && isError {
		t.Fatalf("legacy open_project returned isError=true: %#v", openResult)
	}
	openStructured, ok := openResult["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("legacy open_project missing structuredContent: %#v", openResult)
	}
	projectRef, ok := openStructured["project_ref"].(string)
	if !ok || projectRef == "" {
		t.Fatalf("legacy open_project missing project_ref: %#v", openStructured)
	}

	getEnvelope, _, _ := transport.call("tools/call", map[string]any{
		"name":      "get_project",
		"arguments": map[string]any{"project_ref": projectRef},
	})
	getResult := decodeSkillsResult(t, getEnvelope)
	if isError, ok := getResult["isError"].(bool); ok && isError {
		t.Fatalf("legacy get_project returned isError=true: %#v", getResult)
	}
	getStructured, ok := getResult["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("legacy get_project missing structuredContent: %#v", getResult)
	}
	gotRef, ok := getStructured["project_ref"].(string)
	if !ok || gotRef != projectRef {
		t.Fatalf("legacy get_project project_ref = %q, want exact opened ref %q (structured=%#v)", gotRef, projectRef, getStructured)
	}

	projectBriefURI := "rhizome://projects/" + projectRef + "/brief"
	briefEnvelope, _, _ := transport.call("resources/read", map[string]any{"uri": projectBriefURI})
	briefResult := decodeSkillsResult(t, briefEnvelope)
	briefContents, ok := briefResult["contents"].([]any)
	if !ok || len(briefContents) != 1 {
		t.Fatalf("legacy project brief contents = %#v, want exactly one", briefResult["contents"])
	}
	briefContent, ok := briefContents[0].(map[string]any)
	if !ok {
		t.Fatalf("legacy project brief content is %T, want object", briefContents[0])
	}
	if gotURI, _ := briefContent["uri"].(string); gotURI != projectBriefURI {
		t.Fatalf("legacy project brief uri = %q, want %q", gotURI, projectBriefURI)
	}
	text, ok := briefContent["text"].(string)
	if !ok || strings.TrimSpace(text) == "" {
		t.Fatalf("legacy project brief text is empty or missing: %#v", briefContent)
	}
}

func rawLegacyResources(t *testing.T, transport skillsTransport) ([]string, []string) {
	t.Helper()
	list, _, _ := transport.call("resources/list", map[string]any{})
	result := decodeSkillsResult(t, list)
	items, _ := result["resources"].([]any)
	resources := make([]string, 0, len(items))
	for _, item := range items {
		resource, _ := item.(map[string]any)
		if uri, _ := resource["uri"].(string); uri != "" {
			resources = append(resources, uri)
		}
	}
	sort.Strings(resources)

	templateList, _, _ := transport.call("resources/templates/list", map[string]any{})
	templateResult := decodeSkillsResult(t, templateList)
	templateItems, _ := templateResult["resourceTemplates"].([]any)
	templates := make([]string, 0, len(templateItems))
	for _, item := range templateItems {
		template, _ := item.(map[string]any)
		if uri, _ := template["uriTemplate"].(string); uri != "" {
			templates = append(templates, uri)
		}
	}
	sort.Strings(templates)
	return resources, templates
}

func TestIntegrationSkillsStdio(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	consumer := filepath.Join(t.TempDir(), "empty-consumer")
	if err := os.Mkdir(consumer, 0o755); err != nil {
		t.Fatalf("create empty stdio consumer: %v", err)
	}
	session := startSkillsStdio(t, env, consumer)
	control := env.connect(t)
	before := latestEventIDViaTool(t, control, "")
	t.Cleanup(func() { _ = control.Close() })
	exerciseModernSkillsTransport(t, session)
	after := latestEventIDViaTool(t, control, "")
	if before != after {
		t.Fatalf("stdio Skills operations changed latest_event_id: before=%d after=%d", before, after)
	}

	legacySession := startSkillsStdio(t, env, consumer)
	legacySkillsStdio(t, env, legacySession)
}

func TestIntegrationSkillsHTTP(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	consumer := filepath.Join(t.TempDir(), "empty-consumer")
	if err := os.Mkdir(consumer, 0o755); err != nil {
		t.Fatalf("create empty HTTP consumer: %v", err)
	}
	server := launchIntegrationHTTPServerInDir(t, env, consumer, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationHTTPServer(t, server) })
	endpoint := "http://" + server.waitForEndpoint(t) + "/mcp"
	transport := skillsHTTPTransport{t: t, endpoint: endpoint}

	controlServer := launchIntegrationHTTPServer(t, env, "127.0.0.1:0")
	t.Cleanup(func() { stopIntegrationHTTPServer(t, controlServer) })
	controlEndpoint := "http://" + controlServer.waitForEndpoint(t) + "/mcp"
	before, afterEnvelope := skillsHTTPLatestEvent(t, controlEndpoint)
	_ = afterEnvelope
	exerciseModernSkillsTransport(t, transport)
	after := skillsHTTPLatestEventRead(t, controlEndpoint)
	if before != after {
		t.Fatalf("HTTP Skills operations changed latest_event_id: before=%d after=%d", before, after)
	}

	legacySkillsHTTP(t, env, endpoint)
}

func skillsHTTPLatestEvent(t *testing.T, endpoint string) (int64, *skillsRPCEnvelope) {
	t.Helper()
	envelope, status, _ := postSkillsHTTP(t, endpoint, modernSkillsProtocol, "", "tools/call", modernSkillsParams(map[string]any{
		"name":      "get_changes",
		"arguments": map[string]any{"since_event_id": 0, "limit": 1},
	}))
	if status < 200 || status >= 300 || envelope.Error != nil {
		t.Fatalf("control get_changes failed: status=%d envelope=%#v", status, envelope)
	}
	result := decodeSkillsResult(t, envelope)
	if isError, ok := result["isError"].(bool); ok && isError {
		t.Fatalf("control get_changes returned isError=true: %#v", result)
	}
	structured, ok := result["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("control get_changes missing structuredContent: %#v", result)
	}
	latestRaw, ok := structured["latest_event_id"]
	if !ok {
		t.Fatalf("control get_changes structuredContent missing latest_event_id: %#v", structured)
	}
	latest, ok := latestRaw.(float64)
	if !ok {
		t.Fatalf("control get_changes latest_event_id = %T(%v), want JSON number", latestRaw, latestRaw)
	}
	if latest != float64(int64(latest)) {
		t.Fatalf("control get_changes latest_event_id = %v, want integer JSON number", latest)
	}
	return int64(latest), envelope
}

func skillsHTTPLatestEventRead(t *testing.T, endpoint string) int64 {
	latest, _ := skillsHTTPLatestEvent(t, endpoint)
	return latest
}

func TestIntegrationSkillsProfilesStdio(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	consumer := filepath.Join(t.TempDir(), "empty-consumer")
	if err := os.Mkdir(consumer, 0o755); err != nil {
		t.Fatalf("create empty stdio consumer: %v", err)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"read-only", []string{"--profile", "read-only"}},
		{"issues-only", []string{"--toolsets", "issues"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := startSkillsStdio(t, env, consumer, tc.args...)
			exerciseProfileSkillsSession(t, session, tc.name)
		})
	}
}

func TestIntegrationSkillsProfilesHTTP(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	consumer := filepath.Join(t.TempDir(), "empty-consumer")
	if err := os.Mkdir(consumer, 0o755); err != nil {
		t.Fatalf("create empty HTTP consumer: %v", err)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"read-only", []string{"--profile", "read-only"}},
		{"issues-only", []string{"--toolsets", "issues"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := launchIntegrationHTTPServerInDir(t, env, consumer, "127.0.0.1:0", tc.args...)
			t.Cleanup(func() { stopIntegrationHTTPServer(t, server) })
			endpoint := "http://" + server.waitForEndpoint(t) + "/mcp"
			transport := skillsHTTPTransport{t: t, endpoint: endpoint}
			exerciseProfileSkillsSession(t, transport, tc.name)
		})
	}
}

func exerciseProfileSkillsSession(t *testing.T, transport skillsTransport, profile string) {
	t.Helper()
	assertSkillsDiscovery(t, transport)
	before := rawResultTools(t, transport)
	envelope, _, _ := transport.call("skills/list", modernSkillsParams(map[string]any{}))
	result := decodeSkillsResult(t, envelope)
	assertSkillsCache(t, result)
	skills, _ := result["skills"].([]any)
	if len(skills) != 2 {
		t.Fatalf("%s profile Skills catalog count = %d, want 2", profile, len(skills))
	}
	assertStaticGuidesAndTemplates(t, transport)

	if profile == "read-only" {
		for _, name := range before {
			if name == "create_issue" {
				t.Fatalf("read-only profile unexpectedly advertises create_issue")
			}
		}
		call, _, _ := transport.call("tools/call", modernSkillsParams(map[string]any{
			"name": "create_issue", "arguments": map[string]any{"type": "task", "title": "must be rejected"},
		}))
		if call.Error == nil {
			t.Fatalf("create_issue unexpectedly callable under read-only profile")
		}
	}
	if profile == "issues-only" {
		for _, name := range before {
			if name == "get_changes" {
				t.Fatalf("issues-only toolset unexpectedly advertises get_changes")
			}
		}
		call, _, _ := transport.call("tools/call", modernSkillsParams(map[string]any{
			"name": "get_changes", "arguments": map[string]any{"since_event_id": 0, "limit": 1},
		}))
		if call.Error == nil {
			t.Fatalf("get_changes unexpectedly callable under issues-only toolset")
		}
	}
	after := rawResultTools(t, transport)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("%s tool inventory changed across Skills operations\nbefore=%v\nafter=%v", profile, before, after)
	}
}
