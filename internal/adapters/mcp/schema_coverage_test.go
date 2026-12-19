package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"rhizome-mcp/internal/testutil"
)

func TestAdvertisedLogicalImportByteLimit(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "import-schema.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()
	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"validate_import", "apply_import"} {
		tool := toolNamed(t, tools.Tools, name)
		if tool == nil {
			t.Fatalf("%s not advertised", name)
		}
		prop := decodeInputSchema(t, tool).Properties["document"]
		if prop == nil || !strings.Contains(prop.Description, "10485760 UTF-8 bytes") {
			t.Fatalf("%s does not advertise the document byte limit", name)
		}
	}
	const sentinel = "do-not-echo-issue364"
	document := sentinel + strings.Repeat("x", 10*1024*1024+1-len(sentinel))
	result := call(t, client, "validate_import", map[string]any{"document": document})
	data, err := json.Marshal(result)
	if err != nil || len(data) > 4096 || bytes.Contains(data, []byte(sentinel)) {
		t.Fatalf("oversize response should be bounded and input-free: bytes=%d err=%v", len(data), err)
	}
	var response struct {
		Error struct {
			Code    string `json:"code"`
			Details []struct {
				Field, Code, Message string
			} `json:"details"`
		} `json:"structuredContent"`
	}
	if err := json.Unmarshal(data, &response); err != nil || !result.IsError ||
		response.Error.Code != "LIMIT_EXCEEDED" || len(response.Error.Details) != 1 {
		t.Fatalf("wrong oversize response: %v, err=%v", response, err)
	}
	detail := response.Error.Details[0]
	if detail.Field != "$.document" || detail.Code != "MAX_BYTES" || detail.Message != "maximum 10485760" {
		t.Fatalf("wrong oversize detail: %+v", detail)
	}
}

func TestAdvertisedOutputSchemasAreTopLevelObjects(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "output-schema-coverage.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	for _, tool := range tools.Tools {
		data, err := json.Marshal(tool.OutputSchema)
		if err != nil {
			t.Fatalf("marshal %s output schema: %v", tool.Name, err)
		}
		var schema struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(data, &schema); err != nil {
			t.Fatalf("unmarshal %s output schema: %v", tool.Name, err)
		}
		if schema.Type != "object" {
			t.Errorf("%s output schema type = %q, want object", tool.Name, schema.Type)
		}
	}
}

// TestAdvertisedSchemaPropertiesAreNeverRejectedAsUnsupported iterates every
// tool in the advertised catalog and, for every optional input schema
// property, calls the tool with a minimal schema-valid input plus that one
// property set to a schema-conformant placeholder value. It fails if the
// handler rejects that property as unsupported (the ISSUE-66 bug shape: a
// property is declared in the published input schema but any handler-side
// rejection marks it UNSUPPORTED regardless of value). This is a generality
// regression test: it does not require the call to fully succeed, only that
// the specific advertised property is never the reason for an UNSUPPORTED
// rejection.
func TestAdvertisedSchemaPropertiesAreNeverRejectedAsUnsupported(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "schema-coverage.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	if len(tools.Tools) == 0 {
		t.Fatal("no tools advertised")
	}

	for _, tool := range tools.Tools {
		tool := tool
		t.Run(tool.Name, func(t *testing.T) {
			schema := decodeInputSchema(t, tool)
			if schema == nil || len(schema.Properties) == 0 {
				return
			}
			required := make(map[string]bool, len(schema.Required))
			for _, name := range schema.Required {
				required[name] = true
			}
			var counter int
			base := make(map[string]any, len(schema.Required))
			for _, name := range schema.Required {
				base[name] = placeholderValue(schema.Properties[name], &counter)
			}
			tested := 0
			for name, propertySchema := range schema.Properties {
				if required[name] {
					continue
				}
				tested++
				input := make(map[string]any, len(base)+1)
				for key, value := range base {
					input[key] = value
				}
				input[name] = placeholderValue(propertySchema, &counter)
				result := call(t, client, tool.Name, input)
				if field, ok := unsupportedFieldRejected(t, result); ok && field == name {
					t.Fatalf("%s advertises %q in its input schema but its handler rejects it as unsupported: %#v",
						tool.Name, name, result)
				}
			}
			if tested == 0 {
				t.Skipf("%s has no optional properties to probe", tool.Name)
			}
		})
	}
}

// TestNoHandlerErrorLacksStructuredContent iterates every tool in the
// advertised catalog and calls it with only its required properties filled
// with schema-conformant placeholder values (typically syntactically valid
// but non-existent IDs). This is expected to fail domain-level validation for
// most tools, exercising real handler error paths rather than the SDK's own
// schema-validation layer. Whenever the result is IsError, it asserts
// StructuredContent is present — proving no handler error path bypasses the
// structured MCP error envelope (ISSUE-197 AC5).
func TestNoHandlerErrorLacksStructuredContent(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "no-raw-handler-errors.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	if len(tools.Tools) == 0 {
		t.Fatal("no tools advertised")
	}

	for _, tool := range tools.Tools {
		tool := tool
		t.Run(tool.Name, func(t *testing.T) {
			schema := decodeInputSchema(t, tool)
			var counter int
			base := make(map[string]any, len(schema.Required))
			for _, name := range schema.Required {
				base[name] = placeholderValue(schema.Properties[name], &counter)
			}
			result := call(t, client, tool.Name, base)
			if !result.IsError {
				t.Skipf("%s accepted placeholder required arguments without error", tool.Name)
			}
			if result.StructuredContent == nil {
				t.Fatalf("%s error result has no structuredContent: %#v", tool.Name, result)
			}
		})
	}
}

func TestProjectRefDecorationIsOptionalAndStructural(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "schema-project-ref.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	toolMap := make(map[string]*sdkmcp.Tool, len(tools.Tools))
	for _, tool := range tools.Tools {
		toolMap[tool.Name] = tool
	}

	for name, tool := range toolMap {
		if name == "open_project" {
			continue
		}
		schema := decodeInputSchema(t, tool)
		prop := schema.Properties["project_ref"]
		if prop == nil {
			t.Fatalf("%s missing project_ref property", name)
		}
		if prop.MaxLength == nil || *prop.MaxLength != 26 {
			t.Fatalf("%s project_ref maxLength = %v, want 26", name, prop.MaxLength)
		}
		if prop.Pattern != "^[0-9A-HJKMNP-TV-Z]{26}$" {
			t.Fatalf("%s project_ref pattern = %q, want %q", name, prop.Pattern, "^[0-9A-HJKMNP-TV-Z]{26}$")
		}
		if len(prop.Types) != 2 || prop.Types[0] != "string" || prop.Types[1] != "null" {
			t.Fatalf("%s project_ref types = %v, want [string null]", name, prop.Types)
		}
		if !strings.Contains(prop.Description, "open_project") || !strings.Contains(prop.Description, "stateless routing") {
			t.Fatalf("%s project_ref description = %q", name, prop.Description)
		}
		required := make(map[string]bool, len(schema.Required))
		for _, field := range schema.Required {
			required[field] = true
		}
		if required["project_ref"] {
			t.Fatalf("%s project_ref unexpectedly required", name)
		}
	}

	open := toolMap["open_project"]
	if open == nil {
		t.Fatal("open_project tool missing")
	}
	schema := decodeInputSchema(t, open)
	if _, ok := schema.Properties["project_ref"]; ok {
		t.Fatal("open_project unexpectedly advertises project_ref")
	}
	if len(schema.Required) != 0 {
		t.Fatalf("open_project required = %#v, want empty", schema.Required)
	}
	rootSchema := schema.Properties["project_root"]
	if rootSchema == nil || len(rootSchema.Types) != 2 || rootSchema.Types[0] != "string" || rootSchema.Types[1] != "null" || strings.TrimSpace(rootSchema.Description) == "" {
		t.Fatalf("open_project project_root schema = %#v", rootSchema)
	}
	idSchema := schema.Properties["project_id"]
	if idSchema == nil || len(idSchema.Types) != 2 || idSchema.Types[0] != "string" || idSchema.Types[1] != "null" {
		t.Fatalf("open_project project_id schema = %#v", idSchema)
	}
	if idSchema.MaxLength == nil || *idSchema.MaxLength != 26 || idSchema.Pattern != "^[0-9A-HJKMNP-TV-Z]{26}$" || !strings.Contains(idSchema.Description, ".agent-tracker.json") {
		t.Fatalf("open_project project_id constraints/description = %#v", idSchema)
	}
}

func TestNamedToolInputPropertiesAreDescribed(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "schema-descriptions.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	toolMap := make(map[string]*sdkmcp.Tool, len(tools.Tools))
	for _, tool := range tools.Tools {
		toolMap[tool.Name] = tool
	}
	want := map[string][]string{
		"claim_issue":          {"issue_id", "lease_seconds", "project_ref", "idempotency_key", "view", "agent_session_handle"},
		"search":               {"query", "entity_types", "issue_id", "epic_id", "statuses", "labels", "include_archived", "limit", "cursor", "snippet_length", "project_ref", "agent_session_handle"},
		"save_attempt_note":    {"attempt_id", "lease_token", "kind", "content", "artifacts", "important", "next_steps", "idempotency_key", "project_ref", "agent_session_handle"},
		"create_agent_session": {"client_name", "model", "agent_label", "instance_key", "client_version", "project_ref"},
		"get_issue_graph":      {"root_issue_id", "depth", "direction", "relation_types", "include_hierarchy", "include_terminal", "max_nodes", "view", "project_ref", "agent_session_handle"},
		"get_work_context":     {"issue_id", "include", "limits", "project_ref", "agent_session_handle"},
		"list_issues":          {"sort", "limit", "parent_issue_id", "project_ref", "agent_session_handle"},
	}
	for toolName, propertyNames := range want {
		schema := decodeInputSchema(t, toolMap[toolName])
		for _, propertyName := range propertyNames {
			property := schema.Properties[propertyName]
			if property == nil || strings.TrimSpace(property.Description) == "" {
				t.Errorf("%s %s description = %#v", toolName, propertyName, property)
			}
		}
	}
}

func decodeInputSchema(t *testing.T, tool *sdkmcp.Tool) *jsonschema.Schema {
	t.Helper()
	schema, err := testutil.DecodeInputSchema(tool)
	if err != nil {
		t.Fatalf("decode %s input schema: %v", tool.Name, err)
	}
	return schema
}

func placeholderValue(schema *jsonschema.Schema, counter *int) any {
	return testutil.PlaceholderValue(schema, counter)
}

// unsupportedFieldRejected reports the field named by a domain-error-shaped
// UNSUPPORTED detail in result, if any. A schema-level (protocol) rejection
// never carries this shape, so it is never mistaken for a handler-level
// unsupported-field rejection.
func unsupportedFieldRejected(t *testing.T, result *sdkmcp.CallToolResult) (string, bool) {
	t.Helper()
	if result == nil || !result.IsError || result.StructuredContent == nil {
		return "", false
	}
	var output struct {
		Details []struct {
			Field string `json:"field"`
			Code  string `json:"code"`
		} `json:"details"`
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &output); err != nil {
		t.Fatal(err)
	}
	for _, detail := range output.Details {
		if detail.Code == "UNSUPPORTED" {
			return detail.Field, true
		}
	}
	return "", false
}

// TestFinishAttemptPropertiesAllHaveDescriptions asserts that every property
// in finish_attempt's input schema has a non-empty Description. This covers
// ISSUE-199 AC5: the kind/outcome-conditional contract must be documented in
// the schema itself, not just in external docs.
func TestFinishAttemptPropertiesAllHaveDescriptions(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "finish-attempt-descriptions.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}

	var finishAttemptTool *sdkmcp.Tool
	for _, tool := range tools.Tools {
		if tool.Name == "finish_attempt" {
			finishAttemptTool = tool
			break
		}
	}
	if finishAttemptTool == nil {
		t.Fatalf("finish_attempt tool not found in catalog")
	}

	schema := decodeInputSchema(t, finishAttemptTool)
	if schema == nil || schema.Properties == nil {
		t.Fatalf("finish_attempt has no input schema properties")
	}

	// Every property (both required and optional) must have a description.
	for propertyName, property := range schema.Properties {
		if property == nil {
			t.Errorf("finish_attempt property %q is nil", propertyName)
			continue
		}
		if strings.TrimSpace(property.Description) == "" {
			t.Errorf("finish_attempt property %q has no description", propertyName)
		}
	}
}
