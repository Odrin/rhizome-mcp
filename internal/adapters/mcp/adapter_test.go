package mcp_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	mcpadapter "rhizome-mcp/internal/adapters/mcp"
	"rhizome-mcp/internal/adapters/sqlite"
	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/compose"
	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/migrations"
	"rhizome-mcp/internal/ports"
	"rhizome-mcp/internal/projectconfig"
	"rhizome-mcp/internal/projectrouting"
)

const projectID = "01ARZ3NDEKTSV4RRFFQ69G5FAV"

func TestWorkflowPolicyGetCompactFullOutputSchemas(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "workflow-policy-output.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	created := call(t, client, "manage_workflow_policy", map[string]any{
		"action": "create",
		"requirements": []map[string]any{
			{"key": "acceptance", "kind": "issue_field_nonblank", "field": "acceptance_criteria"},
		},
	})
	if created.IsError {
		t.Fatalf("manage_workflow_policy create failed: %#v", created)
	}
	var policy struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &policy)

	strict := mcpadapter.StrictOutputSchemaForTest("get_workflow_policy")
	if strict == nil {
		t.Fatal("get_workflow_policy strict output schema missing")
	}
	strictResolved, err := strict.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve get_workflow_policy strict schema: %v", err)
	}

	for _, view := range []string{"compact", "full"} {
		result := call(t, client, "get_workflow_policy", map[string]any{"policy_id": policy.ID, "view": view})
		if result.IsError {
			t.Fatalf("get_workflow_policy %s failed: %#v", view, result)
		}
		if err := strictResolved.Validate(result.StructuredContent); err != nil {
			t.Fatalf("get_workflow_policy %s failed strict schema: %v", view, err)
		}
		payload, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(payload, &object); err != nil {
			t.Fatal(err)
		}
		_, hasRequirements := object["requirements"]
		if view == "compact" && hasRequirements {
			t.Fatalf("compact policy result unexpectedly contains requirements: %s", payload)
		}
		if view == "full" && !hasRequirements {
			t.Fatalf("full policy result lacks requirements: %s", payload)
		}
	}

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	tool := toolNamed(t, tools.Tools, "get_workflow_policy")
	data, err := json.Marshal(tool.OutputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var advertised jsonschema.Schema
	if err := json.Unmarshal(data, &advertised); err != nil {
		t.Fatal(err)
	}
	resolved, err := advertised.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve get_workflow_policy advertised schema: %v", err)
	}
	for _, view := range []string{"compact", "full"} {
		result := call(t, client, "get_workflow_policy", map[string]any{"policy_id": policy.ID, "view": view})
		if err := resolved.Validate(result.StructuredContent); err != nil {
			t.Fatalf("get_workflow_policy %s failed advertised schema: %v", view, err)
		}
	}
}

func TestWorkflowPolicyToolsUpdateArchiveAndRequiredFields(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	for _, action := range []string{"update", "archive"} {
		result := call(t, client, "manage_workflow_policy", map[string]any{"action": action})
		assertDomainError(t, result, domain.CodeInvalidArgument, false)
		var validation struct {
			Details []struct {
				Field string `json:"field"`
				Code  string `json:"code"`
			} `json:"details"`
		}
		decodeStructured(t, result, &validation)
		if len(validation.Details) != 2 ||
			validation.Details[0].Field != "expected_version" || validation.Details[0].Code != "REQUIRED" ||
			validation.Details[1].Field != "policy_id" || validation.Details[1].Code != "REQUIRED" {
			t.Fatalf("%s required fields = %#v", action, validation.Details)
		}
	}
	requirements := []map[string]any{{"key": "acceptance", "kind": "issue_field_nonblank", "field": "acceptance_criteria"}}
	created := call(t, client, "manage_workflow_policy", map[string]any{
		"action": "create", "requirements": requirements,
	})
	var policy struct {
		ID      string `json:"id"`
		Version int64  `json:"version"`
		Status  string `json:"status"`
	}
	decodeStructured(t, created, &policy)
	if created.IsError || policy.ID == "" || policy.Version != 1 || policy.Status != "active" {
		t.Fatalf("created policy = %#v, result = %#v", policy, created)
	}
	updated := call(t, client, "manage_workflow_policy", map[string]any{
		"action": "update", "policy_id": policy.ID, "expected_version": policy.Version,
		"selector": map[string]any{"issue_types": []string{"task"}}, "requirements": requirements,
	})
	decodeStructured(t, updated, &policy)
	if updated.IsError || policy.Version != 2 || policy.Status != "active" {
		t.Fatalf("updated policy = %#v, result = %#v", policy, updated)
	}
	stale := call(t, client, "manage_workflow_policy", map[string]any{
		"action": "archive", "policy_id": policy.ID, "expected_version": 1,
	})
	assertDomainError(t, stale, domain.CodeVersionConflict, true)
	archived := call(t, client, "manage_workflow_policy", map[string]any{
		"action": "archive", "policy_id": policy.ID, "expected_version": policy.Version,
	})
	decodeStructured(t, archived, &policy)
	if archived.IsError || policy.Version != 3 || policy.Status != "archived" {
		t.Fatalf("archived policy = %#v, result = %#v", policy, archived)
	}
}

func TestWorkflowPolicyToolsIdempotencyReplayAndConflict(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "workflow-policy-idempotency.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	createA := map[string]any{
		"action":   "create",
		"selector": map[string]any{"issue_types": []string{"task"}, "labels_all": []string{" Database "}},
		"requirements": []map[string]any{{
			"key": " acceptance ", "kind": "issue_field_nonblank", "field": "acceptance_criteria",
		}},
		"idempotency_key": "create-policy-key",
	}
	created := call(t, client, "manage_workflow_policy", createA)
	var original struct {
		ID      string `json:"id"`
		Version int64  `json:"version"`
		Status  string `json:"status"`
	}
	decodeStructured(t, created, &original)
	if created.IsError || original.ID == "" || original.Version != 1 || original.Status != "active" {
		t.Fatalf("created policy = %#v, result = %#v", original, created)
	}

	createReplayArgs := map[string]any{
		"action":   "create",
		"selector": map[string]any{"issue_types": []string{"task"}, "labels_all": []string{"Database"}},
		"requirements": []map[string]any{{
			"key": "acceptance", "kind": "issue_field_nonblank", "field": "acceptance_criteria",
		}},
		"idempotency_key": "create-policy-key",
	}
	createReplay := call(t, client, "manage_workflow_policy", createReplayArgs)
	var replayedCreate struct {
		ID      string `json:"id"`
		Version int64  `json:"version"`
		Status  string `json:"status"`
	}
	decodeStructured(t, createReplay, &replayedCreate)
	if createReplay.IsError || replayedCreate != original || !reflect.DeepEqual(createReplay.StructuredContent, created.StructuredContent) {
		t.Fatalf("create replay = %#v, want original %#v", replayedCreate, original)
	}
	createCaseConflict := map[string]any{
		"action": "create", "selector": map[string]any{"issue_types": []string{"task"}, "labels_all": []string{"database"}},
		"requirements":    []map[string]any{{"key": "acceptance", "kind": "issue_field_nonblank", "field": "acceptance_criteria"}},
		"idempotency_key": "create-policy-key",
	}
	assertDomainError(t, call(t, client, "manage_workflow_policy", createCaseConflict), domain.CodeIdempotencyConflict, false)

	createConflictArgs := map[string]any{
		"action":   "create",
		"selector": map[string]any{"issue_types": []string{"bug"}},
		"requirements": []map[string]any{{
			"key": "security", "kind": "review_approval", "purpose": "security",
		}},
		"idempotency_key": "create-policy-key",
	}
	assertDomainError(t, call(t, client, "manage_workflow_policy", createConflictArgs), domain.CodeIdempotencyConflict, false)

	blankKey := call(t, client, "manage_workflow_policy", map[string]any{
		"action": "create", "selector": map[string]any{}, "requirements": []map[string]any{},
		"idempotency_key": "   ",
	})
	assertDomainError(t, blankKey, domain.CodeInvalidArgument, false)

	updateArgs := map[string]any{
		"action": "update", "policy_id": original.ID, "expected_version": original.Version,
		"selector": map[string]any{"issue_types": []string{"task"}, "labels_all": []string{" Database "}},
		"requirements": []map[string]any{{
			"key": " acceptance ", "kind": "issue_field_nonblank", "field": "acceptance_criteria",
		}},
		"idempotency_key": "update-policy-key",
	}
	updated := call(t, client, "manage_workflow_policy", updateArgs)
	var updatedPolicy struct {
		ID      string `json:"id"`
		Version int64  `json:"version"`
		Status  string `json:"status"`
	}
	decodeStructured(t, updated, &updatedPolicy)
	if updated.IsError || updatedPolicy.ID != original.ID || updatedPolicy.Version != 2 || updatedPolicy.Status != "active" {
		t.Fatalf("updated policy = %#v, result = %#v", updatedPolicy, updated)
	}

	updateReplayArgs := map[string]any{
		"action": "update", "policy_id": original.ID, "expected_version": original.Version,
		"selector": map[string]any{"issue_types": []string{"task"}, "labels_all": []string{"Database"}},
		"requirements": []map[string]any{{
			"key": "acceptance", "kind": "issue_field_nonblank", "field": "acceptance_criteria",
		}},
		"idempotency_key": "update-policy-key",
	}
	updateReplay := call(t, client, "manage_workflow_policy", updateReplayArgs)
	var replayedUpdate struct {
		ID      string `json:"id"`
		Version int64  `json:"version"`
		Status  string `json:"status"`
	}
	decodeStructured(t, updateReplay, &replayedUpdate)
	if updateReplay.IsError || replayedUpdate != updatedPolicy || !reflect.DeepEqual(updateReplay.StructuredContent, updated.StructuredContent) {
		t.Fatalf("update replay = %#v, want original %#v", replayedUpdate, updatedPolicy)
	}

	updatePayloadConflict := map[string]any{
		"action": "update", "policy_id": original.ID, "expected_version": original.Version,
		"selector": map[string]any{"issue_types": []string{"bug"}},
		"requirements": []map[string]any{{
			"key": "security", "kind": "review_approval", "purpose": "security",
		}},
		"idempotency_key": "update-policy-key",
	}
	assertDomainError(t, call(t, client, "manage_workflow_policy", updatePayloadConflict), domain.CodeIdempotencyConflict, false)
	updateVersionConflict := updateReplayArgs
	updateVersionConflict["expected_version"] = int64(2)
	assertDomainError(t, call(t, client, "manage_workflow_policy", updateVersionConflict), domain.CodeIdempotencyConflict, false)

	archiveArgs := map[string]any{
		"action": "archive", "policy_id": original.ID, "expected_version": updatedPolicy.Version,
		"idempotency_key": "archive-policy-key",
	}
	archived := call(t, client, "manage_workflow_policy", archiveArgs)
	var archivedPolicy struct {
		ID      string `json:"id"`
		Version int64  `json:"version"`
		Status  string `json:"status"`
	}
	decodeStructured(t, archived, &archivedPolicy)
	if archived.IsError || archivedPolicy.ID != original.ID || archivedPolicy.Version != 3 || archivedPolicy.Status != "archived" {
		t.Fatalf("archived policy = %#v, result = %#v", archivedPolicy, archived)
	}
	archiveReplay := call(t, client, "manage_workflow_policy", archiveArgs)
	var replayedArchive struct {
		ID      string `json:"id"`
		Version int64  `json:"version"`
		Status  string `json:"status"`
	}
	decodeStructured(t, archiveReplay, &replayedArchive)
	if archiveReplay.IsError || replayedArchive != archivedPolicy || !reflect.DeepEqual(archiveReplay.StructuredContent, archived.StructuredContent) {
		t.Fatalf("archive replay = %#v, want original %#v", replayedArchive, archivedPolicy)
	}
	archiveConflict := map[string]any{
		"action": "archive", "policy_id": original.ID, "expected_version": int64(1),
		"idempotency_key": "archive-policy-key",
	}
	assertDomainError(t, call(t, client, "manage_workflow_policy", archiveConflict), domain.CodeIdempotencyConflict, false)
}

func TestServerPublishesWorkflowGuidance(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	initialize := client.InitializeResult()
	if initialize == nil || !strings.Contains(initialize.Instructions, "open_project") ||
		!strings.Contains(initialize.Instructions, "project_ref") ||
		!strings.Contains(initialize.Instructions, "get_work_context") ||
		!strings.Contains(initialize.Instructions, "finish_attempt") ||
		!strings.Contains(initialize.Instructions, "rhizome://guides/agent-workflow") {
		t.Fatalf("initialize instructions = %#v", initialize)
	}

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	for _, item := range tools.Tools {
		if description := strings.TrimSpace(item.Description); description == "" || len(description) > 160 {
			t.Errorf("%s description = %q", item.Name, item.Description)
		}
	}

	resources, err := client.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("ListResources() error = %v", err)
	}
	wantURIs := []string{
		"rhizome://guides/agent-workflow",
		"rhizome://guides/issue-lifecycle",
		"rhizome://guides/multi-agent-handoff",
	}
	gotURIs := make([]string, len(resources.Resources))
	for index, resource := range resources.Resources {
		gotURIs[index] = resource.URI
		if resource.MIMEType != "text/markdown" || resource.Description == "" || resource.Size == 0 {
			t.Errorf("resource = %#v", resource)
		}
		read, err := client.ReadResource(ctx, &sdkmcp.ReadResourceParams{URI: resource.URI})
		if err != nil {
			t.Fatalf("ReadResource(%q) error = %v", resource.URI, err)
		}
		if len(read.Contents) != 1 || !strings.HasPrefix(read.Contents[0].Text, "# ") ||
			len(read.Contents[0].Text) < 500 ||
			!strings.Contains(read.Contents[0].Text, "open_project") ||
			!strings.Contains(read.Contents[0].Text, "project_ref") {
			t.Errorf("resource contents for %q = %#v", resource.URI, read.Contents)
		}
	}
	if !reflect.DeepEqual(gotURIs, wantURIs) {
		t.Fatalf("resource URIs = %v, want %v", gotURIs, wantURIs)
	}

	project := call(t, client, "get_project", map[string]any{})
	var output struct {
		ProjectRef string `json:"project_ref"`
		Guides     []struct {
			URI string `json:"uri"`
		} `json:"guides"`
		NextActions []string `json:"next_actions"`
	}
	decodeStructured(t, project, &output)
	if output.ProjectRef != projectID || len(output.Guides) != len(wantURIs) || len(output.NextActions) != 1 ||
		!strings.Contains(output.NextActions[0], "project_ref") {
		t.Fatalf("get_project guidance = %#v", output)
	}
	for index, link := range output.Guides {
		if link.URI != wantURIs[index] {
			t.Fatalf("guide %d URI = %q, want %q", index, link.URI, wantURIs[index])
		}
	}
}

func TestToolRequestsRouteThroughLeaseServicesAndReleaseLease(t *testing.T) {
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer db.Close(context.Background())

	leaseDB, leaseSource := openDatabase(t, filepath.Join(t.TempDir(), "project-lease.db"))
	defer leaseDB.Close(context.Background())
	leaseOptions := composeServices(t, leaseDB, leaseSource)
	leaseServices := servicesFromOptions(t, leaseOptions)
	if err := leaseDB.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE projects SET instructions = ? WHERE id = ?`, "Lease instructions", projectID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	releaseCount := 0
	lease := &trackingLease{ProjectLease: projectrouting.NewStaticLease(projectID, leaseServices), releaseCount: &releaseCount}
	router := &trackingRouter{lease: lease}
	options := composeServices(t, db, source)
	options.ProjectRouter = router
	client, stop := newClient(t, options)
	defer stop()

	result := call(t, client, "get_project", map[string]any{"include_instructions": true})
	if result.IsError {
		t.Fatalf("get_project result = %#v", result)
	}
	var output struct {
		Project struct {
			Instructions *string `json:"instructions"`
		} `json:"project"`
	}
	decodeStructured(t, result, &output)
	if output.Project.Instructions == nil || *output.Project.Instructions != "Lease instructions" {
		t.Fatalf("routed project instructions = %#v, want %q", output.Project.Instructions, "Lease instructions")
	}
	if router.acquireCount != 2 {
		t.Fatalf("router acquire count = %d, want 2 (bootstrap + tool request)", router.acquireCount)
	}
	if releaseCount != 2 {
		t.Fatalf("lease release count = %d, want 2 (bootstrap + tool request)", releaseCount)
	}
}

func TestExportProjectToolReturnsArtifactByDefault(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	if toolNamed(t, tools.Tools, "export_project") == nil {
		t.Fatal("export_project tool missing")
	}

	result := call(t, client, "export_project", map[string]any{})
	if result.IsError {
		t.Fatalf("export_project result = %#v", result)
	}
	var artifact struct {
		Format      string `json:"format"`
		Version     int    `json:"version"`
		ByteCount   int    `json:"byte_count"`
		SHA256      string `json:"sha256"`
		ArtifactURI string `json:"artifact_uri"`
	}
	decodeStructured(t, result, &artifact)
	if artifact.Format != "rhizome-logical-project" || artifact.Version != 2 || artifact.ByteCount == 0 || len(artifact.SHA256) != 64 || !strings.HasPrefix(artifact.ArtifactURI, "rhizome-export://sha256/") {
		t.Fatalf("artifact = %#v", artifact)
	}

	inline := call(t, client, "export_project", map[string]any{"delivery": "inline"})
	if inline.IsError {
		t.Fatalf("inline export_project result = %#v", inline)
	}
	var document domain.LogicalProjectDocument
	decodeStructured(t, inline, &document)
	if document.Format != "rhizome-logical-project" || document.Version != 2 || document.Project.ID == "" || len(document.Issues) != 0 {
		t.Fatalf("inline document = %#v", document)
	}
}

func TestValidateImportToolReturnsDryRunSummary(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	if toolNamed(t, tools.Tools, "validate_import") == nil {
		t.Fatal("validate_import tool missing")
	}

	document := `{
		"format": "rhizome-logical-project",
		"version": 1,
		"exported_at": "2026-07-17T18:24:06Z",
		"project": {
			"id": "01ARZ3NDEKTSV4RRFFQ69G5FAV",
			"name": null,
			"instructions": null,
			"created_at": "2026-07-17T18:24:06Z",
			"updated_at": "2026-07-17T18:24:06Z"
		},
		"issues": [],
		"labels": [],
		"issue_labels": [],
		"relations": [],
		"comments": [],
		"decisions": [],
		"attempts": [],
		"attempt_notes": [],
		"artifacts": [],
		"events": []
	}`
	result := call(t, client, "validate_import", map[string]any{"document": document})
	if result.IsError {
		t.Fatalf("validate_import result = %#v", result)
	}
	var dryRun domain.LogicalProjectImportDryRun
	decodeStructured(t, result, &dryRun)
	if dryRun.Counts.Project != 1 || dryRun.Writes.Count != 0 || len(dryRun.Conflicts) != 0 {
		t.Fatalf("dryRun = %#v", dryRun)
	}
}

func TestValidateImportAcceptsManagedExportArtifactOnly(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	export := call(t, client, "export_project", map[string]any{})
	if export.IsError {
		t.Fatalf("export_project result = %#v", export)
	}
	var artifact struct {
		ArtifactURI string `json:"artifact_uri"`
	}
	decodeStructured(t, export, &artifact)

	fromArtifact := call(t, client, "validate_import", map[string]any{"source_uri": artifact.ArtifactURI})
	if fromArtifact.IsError {
		t.Fatalf("validate_import from artifact = %#v", fromArtifact)
	}
	for _, input := range []map[string]any{
		{},
		{"document": `{}`, "source_uri": artifact.ArtifactURI},
		{"source_uri": "file:///etc/passwd"},
	} {
		result := call(t, client, "validate_import", input)
		if !result.IsError {
			t.Fatalf("validate_import(%#v) unexpectedly succeeded", input)
		}
	}
}

func TestApplyImportToolReturnsApplyResult(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	if toolNamed(t, tools.Tools, "apply_import") == nil {
		t.Fatal("apply_import tool missing")
	}

	document := `{
		"format": "rhizome-logical-project",
		"version": 1,
		"exported_at": "2026-07-17T18:24:06Z",
		"project": {
			"id": "01ARZ3NDEKTSV4RRFFQ69G5FAV",
			"name": null,
			"instructions": null,
			"created_at": "2026-07-17T18:24:06Z",
			"updated_at": "2026-07-17T18:24:06Z"
		},
		"issues": [],
		"labels": [],
		"issue_labels": [],
		"relations": [],
		"comments": [],
		"decisions": [],
		"attempts": [],
		"attempt_notes": [],
		"artifacts": [],
		"events": []
	}`
	result := call(t, client, "apply_import", map[string]any{"document": document})
	if result.IsError {
		t.Fatalf("apply_import result = %#v", result)
	}
	var apply domain.LogicalProjectImportApplyResult
	decodeStructured(t, result, &apply)
	if apply.Counts.Project != 1 || len(apply.Conflicts) != 0 || apply.LatestEventID != 0 {
		t.Fatalf("apply = %#v", apply)
	}
}

func TestRelationToolsLifecycleAndContracts(t *testing.T) {
	ctx := context.Background()
	databasePath := filepath.Join(t.TempDir(), "project.db")
	db, source := openDatabase(t, databasePath)
	client, stop := newClient(t, composeServices(t, db, source))

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	names := make([]string, len(tools.Tools))
	for i, tool := range tools.Tools {
		names[i] = tool.Name
	}
	// The SDK's feature-set protocol listing is explicitly lexical; registration
	// itself is kept in Phase 2 order in adapter.register.
	wantNames := []string{"add_comment", "apply_import", "apply_issue_plan", "archive_issue", "cancel_review_request", "claim_issue", "create_agent_session", "create_issue", "create_review_request", "end_agent_session", "evaluate_gates", "export_project", "finish_attempt", "get_changes", "get_issue", "get_issue_activity", "get_issue_graph", "get_planning_graph", "get_project", "get_resource_reservation", "get_review_request", "get_work_context", "get_workflow_policy", "list_decisions", "list_issues", "list_labels", "list_resource_reservations", "list_review_requests", "list_workflow_policies", "manage_issue_relation", "manage_workflow_policy", "open_project", "record_decision", "release_resources", "renew_attempt", "replace_review_request", "reserve_resources", "save_attempt_note", "search", "submit_gate_evidence", "unarchive_issue", "update_issue", "validate_import", "validate_issue_plan"}
	if !reflect.DeepEqual(names, wantNames) {
		t.Fatalf("tools = %v, want %v", names, wantNames)
	}
	assertRequired(t, toolNamed(t, tools.Tools, "create_issue"), "type", "title")
	assertPropertyPresent(t, toolNamed(t, tools.Tools, "create_issue"), "idempotency_key")
	assertRequired(t, toolNamed(t, tools.Tools, "add_comment"), "issue_id", "content")
	assertRequired(t, toolNamed(t, tools.Tools, "record_decision"), "title", "summary", "content")
	assertRequired(t, toolNamed(t, tools.Tools, "update_issue"), "issue_id", "expected_version", "changes")
	assertUpdateLabelsSchema(t, toolNamed(t, tools.Tools, "update_issue"))
	assertRequired(t, toolNamed(t, tools.Tools, "get_issue"), "issue_id")
	assertPropertyAbsent(t, toolNamed(t, tools.Tools, "get_issue"), "include")
	assertPropertyAbsent(t, toolNamed(t, tools.Tools, "get_issue"), "limits")
	assertIssueIdentifierProperty(t, toolNamed(t, tools.Tools, "get_issue"), "issue_id")
	assertIssueIdentifierProperty(t, toolNamed(t, tools.Tools, "update_issue"), "issue_id")
	assertIssueIdentifierProperty(t, toolNamed(t, tools.Tools, "claim_issue"), "issue_id")
	assertRequired(t, toolNamed(t, tools.Tools, "search"), "query")
	assertIssueIdentifierProperty(t, toolNamed(t, tools.Tools, "search"), "issue_id")
	assertIssueIdentifierProperty(t, toolNamed(t, tools.Tools, "search"), "epic_id")
	assertRequired(t, toolNamed(t, tools.Tools, "get_changes"), "since_event_id")
	activityTool := toolNamed(t, tools.Tools, "get_issue_activity")
	assertRequired(t, activityTool, "issue_id")
	data, err := json.Marshal(activityTool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(schema.Required, []string{"issue_id"}) {
		t.Fatalf("get_issue_activity required = %v, want [issue_id]", schema.Required)
	}
	assertRequired(t, toolNamed(t, tools.Tools, "archive_issue"), "issue_id", "expected_version")
	assertRequired(t, toolNamed(t, tools.Tools, "get_review_request"), "review_request_id")
	assertRequired(t, toolNamed(t, tools.Tools, "cancel_review_request"), "review_request_id", "expected_version")
	assertRequired(t, toolNamed(t, tools.Tools, "manage_issue_relation"), "action", "source_issue_id", "target_issue_id", "relation_type")
	assertRequired(t, toolNamed(t, tools.Tools, "get_issue_graph"), "root_issue_id")
	assertIntegerPropertyBounds(t, toolNamed(t, tools.Tools, "list_issues"), "limit", 0, 100)
	assertNullableStringPropertyEnum(t, toolNamed(t, tools.Tools, "list_issues"), "sort", "priority", "created_desc", "updated_desc", "sequence_desc")
	assertStringPropertyEnum(t, toolNamed(t, tools.Tools, "list_issues"), "view", "compact", "full")
	assertIntegerPropertyBounds(t, toolNamed(t, tools.Tools, "list_labels"), "limit", 0, 100)
	assertRequired(t, toolNamed(t, tools.Tools, "save_attempt_note"), "attempt_id", "lease_token", "kind", "content")
	assertRequired(t, toolNamed(t, tools.Tools, "finish_attempt"), "attempt_id", "lease_token", "outcome", "result_summary")

	project := call(t, client, "get_project", map[string]any{})
	if project.IsError {
		t.Fatalf("get_project result = %#v", project)
	}

	var projectOutput struct {
		Session                any      `json:"session"`
		AppVersion             string   `json:"app_version"`
		ConfigVersion          int      `json:"config_version"`
		SupportedRelationTypes []string `json:"supported_relation_types"`
		Project                struct {
			Instructions *string `json:"instructions"`
		} `json:"project"`
	}
	decodeStructured(t, project, &projectOutput)
	if projectOutput.Session != nil || projectOutput.AppVersion != "test-version" || projectOutput.ConfigVersion != 1 ||
		projectOutput.Project.Instructions != nil ||
		!reflect.DeepEqual(projectOutput.SupportedRelationTypes, []string{"blocks", "related_to", "duplicates"}) {
		t.Fatalf("project output = %#v", projectOutput)
	}
	projectWithInstructions := call(t, client, "get_project", map[string]any{"include_instructions": true})
	decodeStructured(t, projectWithInstructions, &projectOutput)
	if projectOutput.Project.Instructions == nil || *projectOutput.Project.Instructions != "Use focused changes." {
		t.Fatalf("instructions = %#v", projectOutput.Project.Instructions)
	}

	created := call(t, client, "create_issue", map[string]any{
		"type": "task", "title": "MCP lifecycle", "description": "clear me", "status": "open",
		"priority": "high", "labels": []string{"Database"}, "create_missing_labels": true,
	})
	var issue struct {
		ID         string `json:"id"`
		DisplayID  string `json:"display_id"`
		SequenceNo int64  `json:"sequence_no"`
		Type       string `json:"type"`
		Status     string `json:"status"`
		Priority   string `json:"priority"`
		Version    int64  `json:"version"`
	}
	decodeStructured(t, created, &issue)
	if created.IsError || issue.DisplayID != "ISSUE-1" || issue.Version != 1 || issue.Status != "open" || issue.Priority != "high" {
		t.Fatalf("create result = %#v, issue = %#v", created, issue)
	}
	var compactCreate map[string]json.RawMessage
	decodeStructured(t, created, &compactCreate)
	if _, ok := compactCreate["description"]; ok {
		t.Fatalf("create_issue compact default leaked description: %#v", compactCreate)
	}
	if _, ok := compactCreate["labels"]; ok {
		t.Fatalf("create_issue compact default leaked labels: %#v", compactCreate)
	}
	comment := call(t, client, "add_comment", map[string]any{
		"issue_id": issue.DisplayID, "content": "  preserved comment  ",
	})
	var commentOutput struct {
		Comment struct {
			ID                 string  `json:"id"`
			IssueID            string  `json:"issue_id"`
			Content            string  `json:"content"`
			CreatedBySessionID *string `json:"created_by_session_id"`
			AuthorLabel        *string `json:"author_label"`
		} `json:"comment"`
	}
	decodeStructured(t, comment, &commentOutput)
	if comment.IsError || commentOutput.Comment.ID == "" || commentOutput.Comment.IssueID != issue.ID ||
		commentOutput.Comment.Content != "  preserved comment  " || commentOutput.Comment.CreatedBySessionID != nil ||
		commentOutput.Comment.AuthorLabel != nil {
		t.Fatalf("comment result = %#v", commentOutput)
	}
	invalidComment := call(t, client, "add_comment", map[string]any{"issue_id": "bad", "content": "not stored"})
	if !invalidComment.IsError {
		t.Fatal("add_comment accepted invalid issue identifier")
	}
	decision := call(t, client, "record_decision", map[string]any{
		"issue_id": issue.DisplayID, "title": "Use leases", "summary": "Leases are renewable.", "content": "Detailed reasoning.",
	})
	var decisionOutput struct {
		Decision struct {
			ID                 string  `json:"id"`
			IssueID            string  `json:"issue_id"`
			Status             string  `json:"status"`
			CreatedBySessionID *string `json:"created_by_session_id"`
		} `json:"decision"`
		SupersededDecisionID *string `json:"superseded_decision_id"`
	}
	decodeStructured(t, decision, &decisionOutput)
	if decision.IsError || decisionOutput.Decision.ID == "" || decisionOutput.Decision.IssueID != issue.ID ||
		decisionOutput.Decision.Status != "active" || decisionOutput.Decision.CreatedBySessionID != nil {
		t.Fatalf("decision output = %#v", decisionOutput)
	}
	activity := call(t, client, "get_issue_activity", map[string]any{
		"issue_id": issue.DisplayID, "types": []string{"comments", "decisions", "events"}, "limit": 20, "order": "newest_first",
	})
	var activityOutput struct {
		Items []struct {
			IssueID    string `json:"issue_id"`
			EntityType string `json:"entity_type"`
			EntityID   string `json:"entity_id"`
			Comment    *struct {
				Content string `json:"content"`
			} `json:"comment"`
			Decision *struct {
				Status string `json:"status"`
			} `json:"decision"`
			Event *struct {
				EventType  string  `json:"event_type"`
				LeaseToken *string `json:"lease_token"`
			} `json:"event"`
		} `json:"items"`
		NextCursor *string `json:"next_cursor"`
		HasMore    bool    `json:"has_more"`
	}
	decodeStructured(t, activity, &activityOutput)
	if activity.IsError || activityOutput.Items == nil || len(activityOutput.Items) < 3 || activityOutput.NextCursor != nil || activityOutput.HasMore {
		t.Fatalf("issue activity = %#v", activityOutput)
	}
	entityCounts := map[string]int{}
	for _, item := range activityOutput.Items {
		if item.IssueID != issue.ID {
			t.Fatalf("issue activity wrapper issue id = %q, want %q", item.IssueID, issue.ID)
		}
		if item.Comment == nil && item.Decision == nil && item.Event == nil {
			t.Fatalf("issue activity item missing payload = %#v", item)
		}
		if item.Comment != nil && item.Decision != nil || item.Comment != nil && item.Event != nil || item.Decision != nil && item.Event != nil {
			t.Fatalf("issue activity item has unexpected multiple payloads = %#v", item)
		}
		if item.EntityType != "comment" && item.EntityType != "decision" && item.EntityType != "event" {
			t.Fatalf("issue activity unexpected entity type = %q", item.EntityType)
		}
		entityCounts[item.EntityType]++
	}
	if entityCounts["comment"] != 1 || entityCounts["decision"] != 1 || entityCounts["event"] < 1 {
		t.Fatalf("issue activity entity counts = %#v", entityCounts)
	}
	var commentEntityID, decisionEntityID, eventEntityID, commentContent, eventType string
	for _, item := range activityOutput.Items {
		switch item.EntityType {
		case "comment":
			commentEntityID = item.EntityID
			commentContent = item.Comment.Content
		case "decision":
			decisionEntityID = item.EntityID
		case "event":
			eventEntityID = item.EntityID
			eventType = item.Event.EventType
		}
	}
	if commentEntityID != commentOutput.Comment.ID || commentContent != commentOutput.Comment.Content {
		t.Fatalf("comment activity = entity %q, content %q", commentEntityID, commentContent)
	}
	if decisionEntityID != decisionOutput.Decision.ID {
		t.Fatalf("decision activity entity = %q, want %q", decisionEntityID, decisionOutput.Decision.ID)
	}
	if eventEntityID == "" || eventType == "" {
		t.Fatalf("event activity = entity %q, type %q", eventEntityID, eventType)
	}
	structuredActivity := activity.StructuredContent.(map[string]any)
	for _, rawItem := range structuredActivity["items"].([]any) {
		item := rawItem.(map[string]any)
		payload := item[item["entity_type"].(string)].(map[string]any)
		for _, repeated := range []string{"id", "issue_id", "created_at"} {
			if _, exists := payload[repeated]; exists {
				t.Fatalf("activity payload repeated %s: %#v", repeated, payload)
			}
		}
	}
	for _, item := range activityOutput.Items {
		if item.Event != nil && item.Event.LeaseToken != nil {
			t.Fatalf("event activity item unexpectedly exposed lease token = %#v", item)
		}
	}

	activityCommentsOnly := call(t, client, "get_issue_activity", map[string]any{
		"issue_id": issue.DisplayID, "types": []string{"comments"}, "limit": 1,
	})
	var commentsOnlyOutput struct {
		Items []struct {
			EntityType string `json:"entity_type"`
			EntityID   string `json:"entity_id"`
			Comment    *struct {
				Content string `json:"content"`
			} `json:"comment"`
		} `json:"items"`
	}
	decodeStructured(t, activityCommentsOnly, &commentsOnlyOutput)
	if activityCommentsOnly.IsError || len(commentsOnlyOutput.Items) != 1 || commentsOnlyOutput.Items[0].EntityType != "comment" || commentsOnlyOutput.Items[0].EntityID != commentOutput.Comment.ID || commentsOnlyOutput.Items[0].Comment == nil || commentsOnlyOutput.Items[0].Comment.Content != commentOutput.Comment.Content {
		t.Fatalf("comments-only activity = %#v", commentsOnlyOutput)
	}
	malformedCursor := call(t, client, "get_issue_activity", map[string]any{
		"issue_id": issue.DisplayID, "cursor": "not-base64",
	})
	assertDomainError(t, malformedCursor, "INVALID_ARGUMENT", false)

	originalDecisionID := decisionOutput.Decision.ID
	replacement := call(t, client, "record_decision", map[string]any{
		"issue_id": issue.ID, "title": "Use leases 2", "summary": "Updated lease choice.", "content": "",
		"supersedes_id": originalDecisionID,
	})
	decodeStructured(t, replacement, &decisionOutput)
	if replacement.IsError || decisionOutput.SupersededDecisionID == nil || *decisionOutput.SupersededDecisionID != originalDecisionID {
		t.Fatalf("replacement output = %#v", decisionOutput)
	}
	projectDecision := call(t, client, "record_decision", map[string]any{
		"title": "Project choice", "summary": "Project summary", "content": "",
	})
	if projectDecision.IsError {
		t.Fatalf("project decision = %#v", projectDecision)
	}
	projectDecisions := call(t, client, "list_decisions", map[string]any{"limit": 5})
	var projectDecisionPage struct {
		Items []struct {
			ID      string  `json:"id"`
			IssueID *string `json:"issue_id"`
			Title   string  `json:"title"`
		} `json:"items"`
		HasMore bool `json:"has_more"`
	}
	decodeStructured(t, projectDecisions, &projectDecisionPage)
	if projectDecisions.IsError || len(projectDecisionPage.Items) == 0 || projectDecisionPage.HasMore {
		t.Fatalf("project decision page = %#v", projectDecisionPage)
	}
	if projectDecisionPage.Items[0].IssueID != nil {
		t.Fatalf("project decision should be project-level: %#v", projectDecisionPage.Items[0])
	}
	issueDecisions := call(t, client, "list_decisions", map[string]any{"issue_id": issue.DisplayID, "limit": 5})
	var issueDecisionPage struct {
		Items []struct {
			ID      string  `json:"id"`
			IssueID *string `json:"issue_id"`
		} `json:"items"`
	}
	decodeStructured(t, issueDecisions, &issueDecisionPage)
	if issueDecisions.IsError || len(issueDecisionPage.Items) == 0 || issueDecisionPage.Items[0].IssueID == nil || *issueDecisionPage.Items[0].IssueID != issue.ID {
		t.Fatalf("issue decision page = %#v", issueDecisionPage)
	}
	unsupportedDecision := call(t, client, "record_decision", map[string]any{
		"title": "Unsupported retry", "summary": "No replay", "content": "", "idempotency_key": "decision-key",
	})
	if !unsupportedDecision.IsError || unsupportedDecision.StructuredContent != nil {
		t.Fatalf("record_decision idempotency_key should be rejected by the advertised schema: %#v", unsupportedDecision)
	}

	labels := call(t, client, "list_labels", map[string]any{})
	var labelPage struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	decodeStructured(t, labels, &labelPage)
	if labels.IsError || len(labelPage.Items) != 1 || labelPage.Items[0].Name != "Database" {
		t.Fatalf("labels = %#v", labelPage)
	}

	updated := call(t, client, "update_issue", map[string]any{
		"issue_id": issue.DisplayID, "expected_version": 1,
		"changes": map[string]any{"status": "ready", "description": nil},
	})
	var updatedOutput struct {
		Issue struct {
			ID        string `json:"id"`
			Status    string `json:"status"`
			Version   int64  `json:"version"`
			DisplayID string `json:"display_id"`
		} `json:"issue"`
		ChangedFields []string `json:"changed_fields"`
	}
	decodeStructured(t, updated, &updatedOutput)
	if updated.IsError || updatedOutput.Issue.Version != 2 || updatedOutput.Issue.Status != "ready" ||
		!reflect.DeepEqual(updatedOutput.ChangedFields, []string{"description", "status"}) {
		t.Fatalf("update output = %#v", updatedOutput)
	}

	got := call(t, client, "get_issue", map[string]any{"issue_id": issue.ID, "view": "full"})
	var gotIssue struct {
		DisplayID string `json:"display_id"`
		Version   int64  `json:"version"`
	}
	decodeStructured(t, got, &gotIssue)
	if got.IsError || gotIssue.DisplayID != issue.DisplayID || gotIssue.Version != 2 {
		t.Fatalf("get output = %#v", gotIssue)
	}

	listed := call(t, client, "list_issues", map[string]any{"view": "compact"})
	var issuePage struct {
		Items []struct {
			DisplayID       string `json:"display_id"`
			EffectiveStatus string `json:"effective_status"`
			IsClaimable     bool   `json:"is_claimable"`
		} `json:"items"`
	}
	decodeStructured(t, listed, &issuePage)
	if listed.IsError || len(issuePage.Items) != 1 || issuePage.Items[0].DisplayID != issue.DisplayID ||
		issuePage.Items[0].EffectiveStatus != "ready" || !issuePage.Items[0].IsClaimable {
		t.Fatalf("list output = %#v", issuePage)
	}

	relatedIssue := call(t, client, "create_issue", map[string]any{"type": "task", "title": "Related"})
	var related struct {
		ID string `json:"id"`
	}
	decodeStructured(t, relatedIssue, &related)
	relation := call(t, client, "manage_issue_relation", map[string]any{
		"action": "add", "source_issue_id": related.ID, "target_issue_id": issue.ID, "relation_type": "related_to",
	})
	var relationOutput struct {
		Relation struct {
			ID            string `json:"id"`
			SourceIssueID string `json:"source_issue_id"`
			TargetIssueID string `json:"target_issue_id"`
			Type          string `json:"type"`
		} `json:"relation"`
		AffectedIssues []struct {
			ID                     string `json:"id"`
			UnresolvedBlockerCount int64  `json:"unresolved_blocker_count"`
			IsBlocked              bool   `json:"is_blocked"`
			IsClaimable            bool   `json:"is_claimable"`
		} `json:"affected_issues"`
		Changed bool `json:"changed"`
	}
	decodeStructured(t, relation, &relationOutput)
	if relation.IsError || !relationOutput.Changed || relationOutput.Relation.Type != "related_to" ||
		relationOutput.Relation.SourceIssueID > relationOutput.Relation.TargetIssueID ||
		len(relationOutput.AffectedIssues) != 2 {
		t.Fatalf("relation output = %#v", relationOutput)
	}
	duplicateRelation := call(t, client, "manage_issue_relation", map[string]any{
		"action": "add", "source_issue_id": issue.ID, "target_issue_id": related.ID, "relation_type": "related_to",
	})
	var duplicateRelationOutput struct {
		Relation struct {
			ID string `json:"id"`
		} `json:"relation"`
		AffectedIssues []struct {
			ID string `json:"id"`
		} `json:"affected_issues"`
		Changed bool `json:"changed"`
	}
	decodeStructured(t, duplicateRelation, &duplicateRelationOutput)
	if duplicateRelation.IsError || duplicateRelationOutput.Changed ||
		duplicateRelationOutput.Relation.ID != relationOutput.Relation.ID ||
		len(duplicateRelationOutput.AffectedIssues) != 2 {
		t.Fatalf("duplicate relation output = %#v", duplicateRelationOutput)
	}
	removedRelation := call(t, client, "manage_issue_relation", map[string]any{
		"action": "remove", "source_issue_id": issue.ID, "target_issue_id": related.ID, "relation_type": "related_to",
	})
	decodeStructured(t, removedRelation, &relationOutput)
	if removedRelation.IsError || !relationOutput.Changed {
		t.Fatalf("remove relation output = %#v", relationOutput)
	}

	conflict := call(t, client, "update_issue", map[string]any{
		"issue_id": issue.DisplayID, "expected_version": 1, "changes": map[string]any{"title": "stale"},
	})
	assertDomainError(t, conflict, "VERSION_CONFLICT", true)
	invalidParent := call(t, client, "create_issue", map[string]any{
		"type": "task", "title": "invalid parent", "parent_issue_id": "ISSUE-999",
	})
	assertDomainError(t, invalidParent, "INVALID_EPIC_PARENT", false)
	invalidStatus := call(t, client, "create_issue", map[string]any{"type": "task", "title": "invalid status", "status": "in_progress"})
	assertDomainError(t, invalidStatus, "INVALID_ARGUMENT", false)
	invalidTransition := call(t, client, "update_issue", map[string]any{
		"issue_id": issue.DisplayID, "expected_version": 2, "changes": map[string]any{"status": "open"},
	})
	assertDomainError(t, invalidTransition, "INVALID_STATUS_TRANSITION", false)
	labelsNull := call(t, client, "update_issue", map[string]any{
		"issue_id": issue.DisplayID, "expected_version": 2, "changes": map[string]any{"labels": nil},
	})
	if !labelsNull.IsError {
		t.Fatalf("labels null should be rejected by the advertised schema: %#v", labelsNull)
	}
	unsupported := call(t, client, "get_issue", map[string]any{"issue_id": issue.DisplayID, "include": []string{"labels"}})
	if !unsupported.IsError {
		t.Fatalf("get_issue include should be rejected by schema: %#v", unsupported)
	}
	unsupportedLimits := call(t, client, "get_issue", map[string]any{"issue_id": issue.DisplayID, "limits": map[string]any{"comments": 1}})
	if !unsupportedLimits.IsError {
		t.Fatalf("get_issue limits should be rejected by schema: %#v", unsupportedLimits)
	}
	unsupportedListView := call(t, client, "list_issues", map[string]any{"view": "standard"})
	if !unsupportedListView.IsError || unsupportedListView.StructuredContent != nil {
		t.Fatalf("list_issues standard view should be rejected by the advertised schema: %#v", unsupportedListView)
	}
	unsupportedIdempotency := call(t, client, "create_issue", map[string]any{
		"type": "task", "title": "supported idempotency", "idempotency_key": "key",
	})
	if unsupportedIdempotency.IsError {
		t.Fatalf("create_issue idempotency_key should be accepted: %#v", unsupportedIdempotency)
	}

	archived := call(t, client, "archive_issue", map[string]any{"issue_id": issue.DisplayID, "expected_version": 2})
	var archivedIssue struct {
		ID        string `json:"id"`
		Status    string `json:"status"`
		Version   int64  `json:"version"`
		DisplayID string `json:"display_id"`
	}
	decodeStructured(t, archived, &archivedIssue)
	if archived.IsError || archivedIssue.Version != 3 || archivedIssue.Status != "ready" {
		t.Fatalf("archive output = %#v", archivedIssue)
	}
	hidden := call(t, client, "list_issues", map[string]any{})
	decodeStructured(t, hidden, &issuePage)
	if hidden.IsError || len(issuePage.Items) != 2 {
		t.Fatalf("default archive visibility = %#v", issuePage)
	}
	visible := call(t, client, "list_issues", map[string]any{"include_archived": true})
	decodeStructured(t, visible, &issuePage)
	if visible.IsError || len(issuePage.Items) != 3 {
		t.Fatalf("archived list visibility = %#v", issuePage)
	}

	stop()
	if err := db.Close(ctx); err != nil {
		t.Fatalf("close before restart: %v", err)
	}
	db, source = reopenDatabase(t, databasePath, source)
	restartedClient, restartedStop := newClient(t, composeServices(t, db, source))
	restarted := call(t, restartedClient, "get_issue", map[string]any{"issue_id": issue.DisplayID})
	decodeStructured(t, restarted, &archivedIssue)
	if restarted.IsError || archivedIssue.Version != 3 || archivedIssue.Status != "ready" {
		t.Fatalf("restarted get = %#v", archivedIssue)
	}
	restartedStop()
	if err := db.Close(ctx); err != nil {
		t.Fatalf("close after restart: %v", err)
	}
}

// TestListIssuesViewProjections is the ISSUE-63 contract test: the default
// (and explicit "compact") view returns only the documented minimal field
// set with no unbounded free-text fields, "full" reproduces the complete
// pre-ISSUE-63 projection unchanged, and an unsupported view value still
// fails with a structured validation error.
func TestGetIssueViewProjections(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "get-issue-view.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	parent := call(t, client, "create_issue", map[string]any{"type": "epic", "title": "Parent epic"})
	var parentOut struct {
		ID string `json:"id"`
	}
	decodeStructured(t, parent, &parentOut)
	if parent.IsError || parentOut.ID == "" {
		t.Fatalf("create parent = %#v", parent)
	}

	created := call(t, client, "create_issue", map[string]any{
		"type": "task", "title": "Projection subject", "status": "ready",
		"description":           "Body for compact/standard/full projection test.",
		"acceptance_criteria":   "Acceptance criteria body for projection test.",
		"parent_issue_id":       parentOut.ID,
		"labels":                []string{"projection"},
		"create_missing_labels": true,
	})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &issue)
	if created.IsError || issue.ID == "" {
		t.Fatalf("create_issue = %#v", created)
	}

	compact := singleIssueFields(t, call(t, client, "get_issue", map[string]any{"issue_id": issue.ID, "view": "compact"}))
	for _, field := range []string{"id", "display_id", "sequence_no", "type", "title", "version", "updated_at"} {
		if _, ok := compact[field]; !ok {
			t.Fatalf("compact view missing field %q: %v", field, compact)
		}
	}
	for _, field := range []string{"status", "priority", "parent_issue_id", "blocked_reason", "created_at", "closed_at", "archived_at", "labels", "description", "acceptance_criteria"} {
		if _, present := compact[field]; present {
			t.Fatalf("compact view unexpectedly includes field %q: %v", field, compact)
		}
	}

	standard := singleIssueFields(t, call(t, client, "get_issue", map[string]any{"issue_id": issue.ID, "view": "standard"}))
	for _, field := range []string{"id", "display_id", "sequence_no", "type", "title", "version", "updated_at", "status", "priority", "parent_issue_id", "blocked_reason", "created_at", "closed_at", "archived_at", "labels"} {
		if _, ok := standard[field]; !ok {
			t.Fatalf("standard view missing field %q: %v", field, standard)
		}
	}
	for _, field := range []string{"description", "acceptance_criteria"} {
		if _, present := standard[field]; present {
			t.Fatalf("standard view unexpectedly includes field %q: %v", field, standard)
		}
	}
	var labels []map[string]json.RawMessage
	if err := json.Unmarshal(standard["labels"], &labels); err != nil {
		t.Fatalf("decode standard labels: %v", err)
	}
	if len(labels) != 1 {
		t.Fatalf("standard labels = %#v", labels)
	}
	if _, ok := labels[0]["normalized_name"]; ok {
		t.Fatalf("standard labels unexpectedly include full metadata: %#v", labels[0])
	}

	omitted := singleIssueFields(t, call(t, client, "get_issue", map[string]any{"issue_id": issue.ID}))
	if !reflect.DeepEqual(omitted, standard) {
		t.Fatalf("omitted get_issue should match standard projection: omitted=%v standard=%v", omitted, standard)
	}

	full := singleIssueFields(t, call(t, client, "get_issue", map[string]any{"issue_id": issue.ID, "view": "full"}))
	for _, field := range []string{"id", "display_id", "sequence_no", "type", "title", "version", "updated_at", "status", "priority", "parent_issue_id", "blocked_reason", "created_at", "closed_at", "archived_at", "labels", "description", "acceptance_criteria"} {
		if _, ok := full[field]; !ok {
			t.Fatalf("full view missing field %q: %v", field, full)
		}
	}
	var fullLabels []map[string]json.RawMessage
	if err := json.Unmarshal(full["labels"], &fullLabels); err != nil {
		t.Fatalf("decode full labels: %v", err)
	}
	if len(fullLabels) != 1 || len(fullLabels[0]) == 0 {
		t.Fatalf("full labels = %#v", fullLabels)
	}
	if _, ok := fullLabels[0]["normalized_name"]; !ok {
		t.Fatalf("full labels should preserve full metadata: %#v", fullLabels[0])
	}
	var description string
	if err := json.Unmarshal(full["description"], &description); err != nil {
		t.Fatalf("decode description: %v", err)
	}
	if description != "Body for compact/standard/full projection test." {
		t.Fatalf("full description = %q", description)
	}

	invalidView := call(t, client, "get_issue", map[string]any{"issue_id": issue.ID, "view": "detailed"})
	if !invalidView.IsError || invalidView.StructuredContent != nil {
		t.Fatalf("get_issue detailed view should be rejected by the advertised schema: %#v", invalidView)
	}
}

func TestListIssuesViewProjections(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "list-issues-view.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	epic := call(t, client, "create_issue", map[string]any{"type": "epic", "title": "Parent epic"})
	var epicOut struct {
		ID string `json:"id"`
	}
	decodeStructured(t, epic, &epicOut)
	if epic.IsError || epicOut.ID == "" {
		t.Fatalf("create epic = %#v", epic)
	}

	created := call(t, client, "create_issue", map[string]any{
		"type": "task", "title": "Full projection subject", "status": "ready",
		"description":           "Full description body for the projection test.",
		"acceptance_criteria":   "Acceptance criteria body for the projection test.",
		"parent_issue_id":       epicOut.ID,
		"labels":                []string{"projection"},
		"create_missing_labels": true,
	})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &issue)
	if created.IsError || issue.ID == "" {
		t.Fatalf("create_issue = %#v", created)
	}

	compactFields := []string{
		"id", "display_id", "sequence_no", "type", "title", "status",
		"effective_status", "priority", "is_blocked", "is_claimable",
		"unresolved_blocker_count", "labels", "version", "updated_at",
	}
	fullOnlyFields := []string{
		"description", "acceptance_criteria", "parent_issue_id", "blocked_reason",
		"created_at", "closed_at", "archived_at", "active_attempt_id",
	}

	for _, request := range []map[string]any{
		{"labels": []string{"projection"}},
		{"labels": []string{"projection"}, "view": "compact"},
	} {
		item := singleListedItemFields(t, call(t, client, "list_issues", request), issue.ID)
		for _, field := range compactFields {
			if _, ok := item[field]; !ok {
				t.Fatalf("compact view (%v) missing field %q: %v", request, field, item)
			}
		}
		for _, field := range fullOnlyFields {
			if _, present := item[field]; present {
				t.Fatalf("compact view (%v) unexpectedly includes field %q: %v", request, field, item)
			}
		}
	}

	full := call(t, client, "list_issues", map[string]any{"labels": []string{"projection"}, "view": "full"})
	fullItem := singleListedItemFields(t, full, issue.ID)
	for _, field := range append(append([]string{}, compactFields...), fullOnlyFields...) {
		if _, ok := fullItem[field]; !ok {
			t.Fatalf("full view missing field %q: %v", field, fullItem)
		}
	}
	var description, acceptanceCriteria, parentIssueID string
	if err := json.Unmarshal(fullItem["description"], &description); err != nil {
		t.Fatalf("decode description: %v", err)
	}
	if err := json.Unmarshal(fullItem["acceptance_criteria"], &acceptanceCriteria); err != nil {
		t.Fatalf("decode acceptance_criteria: %v", err)
	}
	if err := json.Unmarshal(fullItem["parent_issue_id"], &parentIssueID); err != nil {
		t.Fatalf("decode parent_issue_id: %v", err)
	}
	if description != "Full description body for the projection test." ||
		acceptanceCriteria != "Acceptance criteria body for the projection test." || parentIssueID != epicOut.ID {
		t.Fatalf("full view body mismatch: description=%q acceptance_criteria=%q parent_issue_id=%q", description, acceptanceCriteria, parentIssueID)
	}

	invalidView := call(t, client, "list_issues", map[string]any{"view": "detailed"})
	if !invalidView.IsError || invalidView.StructuredContent != nil {
		t.Fatalf("list_issues detailed view should be rejected by the advertised schema: %#v", invalidView)
	}
}

func TestListIssuesSortModesAndCursorValidation(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "list-issues-sort.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	createIssue := func(title, priority, status string) string {
		res := call(t, client, "create_issue", map[string]any{
			"type":     "task",
			"title":    title,
			"priority": priority,
			"status":   status,
		})
		if res.IsError {
			t.Fatalf("create_issue(%q) = %#v", title, res)
		}
		var out struct {
			ID string `json:"id"`
		}
		decodeStructured(t, res, &out)
		return out.ID
	}

	firstID := createIssue("first-low", "low", "ready")
	source.Advance(time.Minute)
	secondID := createIssue("second-critical", "critical", "open")
	source.Advance(time.Minute)
	thirdID := createIssue("third-high", "high", "ready")
	source.Advance(time.Minute)
	fourthID := createIssue("fourth-medium", "medium", "ready")

	// Update firstID later so updated_desc diverges from created_desc / sequence_desc.
	source.Advance(time.Minute)
	updated := call(t, client, "update_issue", map[string]any{
		"issue_id":         firstID,
		"expected_version": 1,
		"changes":          map[string]any{"title": "first-low-updated"},
	})
	if updated.IsError {
		t.Fatalf("update_issue = %#v", updated)
	}

	collectMCPIDs := func(args map[string]any) ([]string, string) {
		var all []string
		var firstPageCursor string
		cursor := ""
		for {
			req := make(map[string]any, len(args)+2)
			for k, v := range args {
				req[k] = v
			}
			req["limit"] = 2
			if cursor != "" {
				req["cursor"] = cursor
			}
			res := call(t, client, "list_issues", req)
			if res.IsError {
				t.Fatalf("list_issues(%v) = %#v", req, res)
			}
			var page struct {
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
				NextCursor *string `json:"next_cursor"`
				HasMore    bool    `json:"has_more"`
			}
			decodeStructured(t, res, &page)
			for _, item := range page.Items {
				all = append(all, item.ID)
			}
			if !page.HasMore {
				break
			}
			if page.NextCursor == nil {
				t.Fatalf("has_more=true with nil next_cursor for %v", req)
			}
			if firstPageCursor == "" {
				firstPageCursor = *page.NextCursor
			}
			cursor = *page.NextCursor
		}
		return all, firstPageCursor
	}

	wantPriority := []string{secondID, thirdID, fourthID, firstID}
	wantCreatedDesc := []string{fourthID, thirdID, secondID, firstID}
	wantUpdatedDesc := []string{firstID, fourthID, thirdID, secondID}
	wantSequenceDesc := []string{fourthID, thirdID, secondID, firstID}

	gotDefault, _ := collectMCPIDs(map[string]any{})
	gotNull, _ := collectMCPIDs(map[string]any{"sort": nil})
	gotExplicitPriority, priorityCursor := collectMCPIDs(map[string]any{"sort": "priority"})
	if !reflect.DeepEqual(gotDefault, wantPriority) || !reflect.DeepEqual(gotNull, wantPriority) || !reflect.DeepEqual(gotExplicitPriority, wantPriority) {
		t.Fatalf("priority sorts mismatch: default=%v null=%v explicit=%v want=%v", gotDefault, gotNull, gotExplicitPriority, wantPriority)
	}

	gotCreatedDesc, createdCursor := collectMCPIDs(map[string]any{"sort": "created_desc"})
	if !reflect.DeepEqual(gotCreatedDesc, wantCreatedDesc) {
		t.Fatalf("created_desc = %v, want %v", gotCreatedDesc, wantCreatedDesc)
	}

	gotUpdatedDesc, updatedCursor := collectMCPIDs(map[string]any{"sort": "updated_desc"})
	if !reflect.DeepEqual(gotUpdatedDesc, wantUpdatedDesc) {
		t.Fatalf("updated_desc = %v, want %v", gotUpdatedDesc, wantUpdatedDesc)
	}

	gotSequenceDesc, _ := collectMCPIDs(map[string]any{"sort": "sequence_desc"})
	if !reflect.DeepEqual(gotSequenceDesc, wantSequenceDesc) {
		t.Fatalf("sequence_desc = %v, want %v", gotSequenceDesc, wantSequenceDesc)
	}

	// Unknown sort value is rejected by the advertised schema.
	invalidSort := call(t, client, "list_issues", map[string]any{"sort": "oldest"})
	if !invalidSort.IsError || invalidSort.StructuredContent != nil {
		t.Fatalf("list_issues invalid sort should be rejected by the advertised schema: %#v", invalidSort)
	}

	// Mismatched cursor sort returns structured INVALID_ARGUMENT / INVALID_CURSOR.
	for _, mismatch := range []struct {
		args   map[string]any
		from   string
		target string
	}{
		{map[string]any{"sort": "created_desc", "cursor": priorityCursor}, "priority", "created_desc"},
		{map[string]any{"sort": "updated_desc", "cursor": createdCursor}, "created_desc", "updated_desc"},
		{map[string]any{"cursor": updatedCursor}, "updated_desc", "priority"},
	} {
		res := call(t, client, "list_issues", mismatch.args)
		assertDomainError(t, res, domain.CodeInvalidArgument, false)
		var errOut struct {
			Message string `json:"message"`
			Details []struct {
				Field string `json:"field"`
				Code  string `json:"code"`
			} `json:"details"`
		}
		decodeStructured(t, res, &errOut)
		if len(errOut.Details) != 1 || errOut.Details[0].Field != "cursor" || errOut.Details[0].Code != "INVALID_CURSOR" ||
			!strings.Contains(errOut.Message, mismatch.from) || !strings.Contains(errOut.Message, mismatch.target) {
			t.Fatalf("mismatch error = %#v, want INVALID_CURSOR naming %q and %q", errOut, mismatch.from, mismatch.target)
		}
	}
}

func singleIssueFields(t *testing.T, result *sdkmcp.CallToolResult) map[string]json.RawMessage {
	t.Helper()
	var output map[string]json.RawMessage
	decodeStructured(t, result, &output)
	if result.IsError {
		t.Fatalf("get_issue result = %#v", result)
	}
	return output
}

func singleListedItemFields(t *testing.T, result *sdkmcp.CallToolResult, wantID string) map[string]json.RawMessage {
	t.Helper()
	var page struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	decodeStructured(t, result, &page)
	if result.IsError {
		t.Fatalf("list_issues result = %#v", result)
	}
	for _, item := range page.Items {
		var id string
		if err := json.Unmarshal(item["id"], &id); err != nil {
			continue
		}
		if id == wantID {
			return item
		}
	}
	t.Fatalf("list_issues items did not include %q: %#v", wantID, page.Items)
	return nil
}

func TestMutationViewProjections(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "mutation-view-projections.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	created := call(t, client, "create_issue", map[string]any{"type": "task", "title": "projection", "status": "ready", "description": "body", "labels": []string{"projection"}, "create_missing_labels": true})
	var createdIssue struct {
		ID         string `json:"id"`
		DisplayID  string `json:"display_id"`
		SequenceNo int64  `json:"sequence_no"`
		Type       string `json:"type"`
		Status     string `json:"status"`
		Priority   string `json:"priority"`
		Version    int64  `json:"version"`
	}
	decodeStructured(t, created, &createdIssue)
	if created.IsError || createdIssue.ID == "" || createdIssue.DisplayID == "" || createdIssue.SequenceNo <= 0 || createdIssue.Version != 1 {
		t.Fatalf("create_issue compact default = %#v", created)
	}
	var compactCreate map[string]json.RawMessage
	decodeStructured(t, created, &compactCreate)
	if _, ok := compactCreate["description"]; ok {
		t.Fatalf("create_issue compact default leaked description: %#v", compactCreate)
	}
	if _, ok := compactCreate["labels"]; ok {
		t.Fatalf("create_issue compact default leaked labels: %#v", compactCreate)
	}

	fullCreate := call(t, client, "create_issue", map[string]any{"type": "task", "title": "projection full", "status": "ready", "description": "full body", "view": "full"})
	var fullCreateIssue struct {
		ID          string  `json:"id"`
		DisplayID   string  `json:"display_id"`
		Description *string `json:"description"`
		Labels      []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	decodeStructured(t, fullCreate, &fullCreateIssue)
	if fullCreate.IsError || fullCreateIssue.Description == nil || *fullCreateIssue.Description != "full body" {
		t.Fatalf("create_issue full view = %#v", fullCreate)
	}

	updated := call(t, client, "update_issue", map[string]any{"issue_id": createdIssue.DisplayID, "expected_version": int64(1), "changes": map[string]any{"title": "updated", "status": "blocked", "blocked_reason": "blocked by projection test"}})
	var compactUpdate struct {
		Issue struct {
			ID        string `json:"id"`
			DisplayID string `json:"display_id"`
			Status    string `json:"status"`
			Version   int64  `json:"version"`
		} `json:"issue"`
		ChangedFields []string `json:"changed_fields"`
	}
	decodeStructured(t, updated, &compactUpdate)
	if updated.IsError || !reflect.DeepEqual(compactUpdate.ChangedFields, []string{"blocked_reason", "status", "title"}) {
		t.Fatalf("update_issue compact default = %#v", updated)
	}
	var updateFields map[string]json.RawMessage
	decodeStructured(t, updated, &updateFields)
	if _, ok := updateFields["issue"]; !ok {
		t.Fatalf("update_issue compact default missing issue: %#v", updateFields)
	}
	if _, ok := updateFields["description"]; ok {
		t.Fatalf("update_issue compact default leaked description: %#v", updateFields)
	}

	fullUpdate := call(t, client, "update_issue", map[string]any{"issue_id": createdIssue.DisplayID, "expected_version": int64(2), "changes": map[string]any{"priority": "high"}, "view": "full"})
	var fullUpdateOutput struct {
		Issue struct {
			ID          string  `json:"id"`
			DisplayID   string  `json:"display_id"`
			Description *string `json:"description"`
		} `json:"issue"`
	}
	decodeStructured(t, fullUpdate, &fullUpdateOutput)
	if fullUpdate.IsError || fullUpdateOutput.Issue.ID == "" {
		t.Fatalf("update_issue full view = %#v", fullUpdate)
	}

	archived := call(t, client, "archive_issue", map[string]any{"issue_id": createdIssue.DisplayID, "expected_version": int64(3)})
	var compactArchive map[string]json.RawMessage
	decodeStructured(t, archived, &compactArchive)
	if archived.IsError || compactArchive["status"] == nil || compactArchive["version"] == nil {
		t.Fatalf("archive_issue compact default = %#v", archived)
	}
	if _, ok := compactArchive["description"]; ok {
		t.Fatalf("archive_issue compact default leaked description: %#v", compactArchive)
	}

	claimable := call(t, client, "create_issue", map[string]any{"type": "task", "title": "claimable projection", "status": "ready"})
	var claimableIssue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, claimable, &claimableIssue)
	if claimable.IsError || claimableIssue.ID == "" {
		t.Fatalf("claimable issue creation = %#v", claimable)
	}

	claimed := call(t, client, "claim_issue", map[string]any{"issue_id": claimableIssue.ID, "lease_seconds": 60})
	var compactClaim struct {
		Issue struct {
			ID      string `json:"id"`
			Status  string `json:"status"`
			Version int64  `json:"version"`
		} `json:"issue"`
		Attempt struct {
			ID           string    `json:"id"`
			Kind         string    `json:"kind"`
			LeaseExpires time.Time `json:"lease_expires_at"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeStructured(t, claimed, &compactClaim)
	if claimed.IsError || compactClaim.LeaseToken == "" || compactClaim.Attempt.ID == "" || compactClaim.Attempt.Kind == "" {
		t.Fatalf("claim_issue compact default = %#v", claimed)
	}
	var claimFields map[string]json.RawMessage
	decodeStructured(t, claimed, &claimFields)
	if _, ok := claimFields["minimal_work_context"]; ok {
		t.Fatalf("claim_issue compact default leaked minimal_work_context: %#v", claimFields)
	}

	fullClaimIssue := call(t, client, "create_issue", map[string]any{"type": "task", "title": "claimable projection full", "status": "ready"})
	var fullClaimIssueID struct {
		ID string `json:"id"`
	}
	decodeStructured(t, fullClaimIssue, &fullClaimIssueID)
	if fullClaimIssue.IsError || fullClaimIssueID.ID == "" {
		t.Fatalf("full claim issue creation = %#v", fullClaimIssue)
	}
	fullClaim := call(t, client, "claim_issue", map[string]any{"issue_id": fullClaimIssueID.ID, "lease_seconds": 60, "view": "full"})
	var fullClaimOutput struct {
		Issue struct {
			EffectiveStatus string `json:"effective_status"`
		} `json:"issue"`
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
	}
	decodeStructured(t, fullClaim, &fullClaimOutput)
	if fullClaim.IsError || fullClaimOutput.Issue.EffectiveStatus == "" || fullClaimOutput.Attempt.ID == "" {
		t.Fatalf("claim_issue full view = %#v", fullClaim)
	}

	finished := call(t, client, "finish_attempt", map[string]any{
		"attempt_id": compactClaim.Attempt.ID, "lease_token": compactClaim.LeaseToken, "outcome": "completed",
		"result_summary": "done", "target_issue_status": "done", "verification": []string{"tests"},
		"artifacts": []any{map[string]any{"type": "file", "uri": "foo.txt", "title": "foo"}},
	})
	var compactFinish struct {
		Attempt struct {
			ID                  string `json:"id"`
			IssueID             string `json:"issue_id"`
			Kind                string `json:"kind"`
			Status              string `json:"status"`
			IssueVersionAtStart int64  `json:"issue_version_at_start"`
		} `json:"attempt"`
		Issue struct {
			ID      string `json:"id"`
			Status  string `json:"status"`
			Version int64  `json:"version"`
		} `json:"issue"`
		Warnings      []string `json:"warnings"`
		LatestEventID int64    `json:"latest_event_id"`
		Artifacts     []struct {
			ID    string  `json:"id"`
			Type  string  `json:"type"`
			URI   string  `json:"uri"`
			Title *string `json:"title"`
		} `json:"artifacts"`
		NextActions []string `json:"next_actions"`
	}
	decodeStructured(t, finished, &compactFinish)
	if finished.IsError || compactFinish.Attempt.ID == "" || compactFinish.Issue.Version == 0 || len(compactFinish.Artifacts) != 1 || compactFinish.LatestEventID == 0 {
		t.Fatalf("finish_attempt compact default = %#v", finished)
	}
	var finishFields map[string]json.RawMessage
	decodeStructured(t, finished, &finishFields)
	if _, ok := finishFields["result_summary"]; ok {
		t.Fatalf("finish_attempt compact default leaked result_summary: %#v", finishFields)
	}
	if _, ok := finishFields["verification"]; ok {
		t.Fatalf("finish_attempt compact default leaked verification: %#v", finishFields)
	}

	for _, tool := range []string{"create_issue", "update_issue", "archive_issue", "claim_issue", "finish_attempt"} {
		result := call(t, client, tool, map[string]any{"view": "detailed"})
		if result.IsError == false {
			t.Fatalf("%s should reject unsupported view: %#v", tool, result)
		}
	}
}

func TestClaimIssueAcceptsIdempotencyKey(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "claim-idempotency.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	created := call(t, client, "create_issue", map[string]any{"type": "task", "title": "claimable", "status": "ready"})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &issue)
	if created.IsError || issue.ID == "" {
		t.Fatalf("create issue = %#v", created)
	}
	claimed := call(t, client, "claim_issue", map[string]any{"issue_id": issue.ID, "idempotency_key": "claim-key"})
	var firstOutput struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeStructured(t, claimed, &firstOutput)
	if claimed.IsError || firstOutput.Attempt.ID == "" || firstOutput.LeaseToken == "" {
		t.Fatalf("claim output = %#v", claimed)
	}
	replayed := call(t, client, "claim_issue", map[string]any{"issue_id": issue.ID, "idempotency_key": "claim-key"})
	var replayOutput struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeStructured(t, replayed, &replayOutput)
	// The idempotency record never persists the raw lease token, so replay
	// of a still-active attempt rotates the lease and returns a fresh one
	// rather than resupplying the original secret; the attempt identity is
	// unchanged.
	if replayed.IsError || replayOutput.Attempt.ID != firstOutput.Attempt.ID ||
		replayOutput.LeaseToken == "" || replayOutput.LeaseToken == firstOutput.LeaseToken {
		t.Fatalf("claim replay = %#v, want same attempt id and a fresh distinct lease token", replayed)
	}
}

func TestUpdateIssueAcceptsIdempotencyKey(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "update-idempotency.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	created := call(t, client, "create_issue", map[string]any{"type": "task", "title": "original"})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &issue)
	if created.IsError || issue.ID == "" {
		t.Fatalf("create issue = %#v", created)
	}
	args := map[string]any{
		"issue_id": issue.ID, "expected_version": int64(1),
		"changes": map[string]any{"title": "updated"}, "idempotency_key": "update-key",
	}
	first := call(t, client, "update_issue", args)
	var firstOutput struct {
		Issue struct {
			ID        string `json:"id"`
			DisplayID string `json:"display_id"`
			Status    string `json:"status"`
			Version   int64  `json:"version"`
		} `json:"issue"`
		ChangedFields []string `json:"changed_fields"`
	}
	decodeStructured(t, first, &firstOutput)
	if first.IsError || firstOutput.Issue.Version != 2 || len(firstOutput.ChangedFields) != 1 || firstOutput.ChangedFields[0] != "title" {
		t.Fatalf("update output = %#v", first)
	}
	replayed := call(t, client, "update_issue", args)
	var replayOutput struct {
		Issue struct {
			ID        string `json:"id"`
			DisplayID string `json:"display_id"`
			Status    string `json:"status"`
			Version   int64  `json:"version"`
		} `json:"issue"`
		ChangedFields []string `json:"changed_fields"`
	}
	decodeStructured(t, replayed, &replayOutput)
	if replayed.IsError || replayOutput.Issue.Version != firstOutput.Issue.Version || !reflect.DeepEqual(replayOutput.ChangedFields, firstOutput.ChangedFields) {
		t.Fatalf("update replay = %#v, want version %d changed fields %v", replayed, firstOutput.Issue.Version, firstOutput.ChangedFields)
	}
	conflicting := call(t, client, "update_issue", map[string]any{
		"issue_id": issue.ID, "expected_version": int64(1),
		"changes": map[string]any{"title": "different"}, "idempotency_key": "update-key",
	})
	assertDomainError(t, conflicting, "IDEMPOTENCY_CONFLICT", false)
}

func TestArchiveIssueAcceptsIdempotencyKey(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "archive-idempotency.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	created := call(t, client, "create_issue", map[string]any{"type": "task", "title": "archivable"})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &issue)
	if created.IsError || issue.ID == "" {
		t.Fatalf("create issue = %#v", created)
	}
	args := map[string]any{"issue_id": issue.ID, "expected_version": int64(1), "idempotency_key": "archive-key"}
	first := call(t, client, "archive_issue", args)
	var firstOutput struct {
		ID        string `json:"id"`
		DisplayID string `json:"display_id"`
		Status    string `json:"status"`
		Version   int64  `json:"version"`
	}
	decodeStructured(t, first, &firstOutput)
	if first.IsError || firstOutput.Version != 2 || firstOutput.Status == "" {
		t.Fatalf("archive output = %#v", first)
	}
	replayed := call(t, client, "archive_issue", args)
	var replayOutput struct {
		ID        string `json:"id"`
		DisplayID string `json:"display_id"`
		Status    string `json:"status"`
		Version   int64  `json:"version"`
	}
	decodeStructured(t, replayed, &replayOutput)
	if replayed.IsError || replayOutput.Version != firstOutput.Version {
		t.Fatalf("archive replay = %#v, want version %d", replayed, firstOutput.Version)
	}
	conflicting := call(t, client, "archive_issue", map[string]any{
		"issue_id": issue.ID, "expected_version": int64(2), "idempotency_key": "archive-key",
	})
	assertDomainError(t, conflicting, "IDEMPOTENCY_CONFLICT", false)
}

func TestManageIssueRelationAcceptsIdempotencyKey(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "relation-idempotency.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	source1 := call(t, client, "create_issue", map[string]any{"type": "task", "title": "source"})
	var sourceIssue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, source1, &sourceIssue)
	target := call(t, client, "create_issue", map[string]any{"type": "task", "title": "target"})
	var targetIssue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, target, &targetIssue)
	if source1.IsError || target.IsError || sourceIssue.ID == "" || targetIssue.ID == "" {
		t.Fatalf("create issues = %#v, %#v", source1, target)
	}
	args := map[string]any{
		"action": "add", "source_issue_id": sourceIssue.ID, "target_issue_id": targetIssue.ID,
		"relation_type": "blocks", "idempotency_key": "relation-key",
	}
	first := call(t, client, "manage_issue_relation", args)
	var firstOutput struct {
		Relation struct {
			ID string `json:"id"`
		} `json:"relation"`
		Changed bool `json:"changed"`
	}
	decodeStructured(t, first, &firstOutput)
	if first.IsError || firstOutput.Relation.ID == "" || !firstOutput.Changed {
		t.Fatalf("manage relation output = %#v", first)
	}
	replayed := call(t, client, "manage_issue_relation", args)
	var replayOutput struct {
		Relation struct {
			ID string `json:"id"`
		} `json:"relation"`
		Changed bool `json:"changed"`
	}
	decodeStructured(t, replayed, &replayOutput)
	if replayed.IsError || replayOutput.Relation.ID != firstOutput.Relation.ID || replayOutput.Changed != firstOutput.Changed {
		t.Fatalf("manage relation replay = %#v, want relation ID %q", replayed, firstOutput.Relation.ID)
	}
	conflicting := call(t, client, "manage_issue_relation", map[string]any{
		"action": "add", "source_issue_id": sourceIssue.ID, "target_issue_id": targetIssue.ID,
		"relation_type": "related_to", "idempotency_key": "relation-key",
	})
	assertDomainError(t, conflicting, "IDEMPOTENCY_CONFLICT", false)
}

func TestAddCommentAcceptsIdempotencyKey(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "comment-idempotency.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	created := call(t, client, "create_issue", map[string]any{"type": "task", "title": "commented"})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &issue)
	if created.IsError || issue.ID == "" {
		t.Fatalf("create issue = %#v", created)
	}
	args := map[string]any{"issue_id": issue.ID, "content": "idempotent comment", "idempotency_key": "comment-key"}
	first := call(t, client, "add_comment", args)
	var firstOutput struct {
		Comment struct {
			ID string `json:"id"`
		} `json:"comment"`
	}
	decodeStructured(t, first, &firstOutput)
	if first.IsError || firstOutput.Comment.ID == "" {
		t.Fatalf("add_comment output = %#v", first)
	}
	replayed := call(t, client, "add_comment", args)
	var replayOutput struct {
		Comment struct {
			ID string `json:"id"`
		} `json:"comment"`
	}
	decodeStructured(t, replayed, &replayOutput)
	if replayed.IsError || replayOutput.Comment.ID != firstOutput.Comment.ID {
		t.Fatalf("add_comment replay = %#v, want comment ID %q", replayed, firstOutput.Comment.ID)
	}
	conflicting := call(t, client, "add_comment", map[string]any{
		"issue_id": issue.ID, "content": "different content", "idempotency_key": "comment-key",
	})
	assertDomainError(t, conflicting, "IDEMPOTENCY_CONFLICT", false)
}

func TestReviewActivityClaimabilityReflectsFreshnessAndArchive(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "activity-review-claimability.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()
	createdIssue := call(t, client, "create_issue", map[string]any{"type": "task", "title": "Review activity target"})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, createdIssue, &issue)
	if createdIssue.IsError {
		t.Fatal("create issue failed")
	}
	repository, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	version, eventID := currentReviewTargetPosition(t, db, issue.ID)
	if _, err := repository.CreateReviewRequest(ctx, ports.CreateReviewRequestCommand{
		RequestID: "01ARZ3NDEKTSV4RRFFQ69G5FA1", TargetID: "01ARZ3NDEKTSV4RRFFQ69G5FA2",
		IssueID: issue.ID, TargetIssueVersion: version, TargetEventID: eventID,
		Purposes: []string{"implementation"}, OccurredAt: source.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	assertClaimable := func(want bool) {
		t.Helper()
		response := call(t, client, "get_issue_activity", map[string]any{"issue_id": issue.ID, "types": []string{"reviews"}})
		var output struct {
			Items []struct {
				Review *struct {
					Claimable bool `json:"claimable"`
				} `json:"review"`
			} `json:"items"`
		}
		decodeStructured(t, response, &output)
		if response.IsError || len(output.Items) != 1 || output.Items[0].Review == nil || output.Items[0].Review.Claimable != want {
			t.Fatalf("activity = %+v, want claimable=%t", output, want)
		}
	}
	assertClaimable(true)
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET version = version + 1 WHERE id = ?`, issue.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	assertClaimable(false)
	if err := db.Write(ctx, func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET version = ?, archived_at = ? WHERE id = ?`, version, sqlite.FormatStorageTime(source.Now()), issue.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	assertClaimable(false)
}

func TestReviewRequestToolsLifecycle(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "review-tools.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	createdIssue := call(t, client, "create_issue", map[string]any{"type": "task", "title": "Review target"})
	var issue struct {
		ID        string `json:"id"`
		DisplayID string `json:"display_id"`
	}
	decodeStructured(t, createdIssue, &issue)
	if createdIssue.IsError {
		t.Fatalf("create issue = %#v", createdIssue)
	}

	// Create review request using direct repository access (no MCP tool creates an initial review request).
	reviewRepository, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatalf("new review repository: %v", err)
	}
	targetVersion, targetEventID := currentReviewTargetPosition(t, db, issue.ID)
	createdReview, err := reviewRepository.CreateReviewRequest(ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          "01ARZ3NDEKTSV4RRFFQ69G5FA1",
		TargetID:           "01ARZ3NDEKTSV4RRFFQ69G5FA2",
		IssueID:            issue.ID,
		TargetIssueVersion: targetVersion,
		TargetEventID:      targetEventID,
		ArtifactIDs:        []string{"artifact-1", "artifact-2"},
		OccurredAt:         time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("create review request: %v", err)
	}

	got := call(t, client, "get_review_request", map[string]any{"review_request_id": createdReview.Request.ID})
	var gotOutput struct {
		ID                 string   `json:"id"`
		IssueID            string   `json:"issue_id"`
		TargetIssueVersion int64    `json:"target_issue_version"`
		TargetEventID      int64    `json:"target_event_id"`
		ArtifactIDs        []string `json:"artifact_ids"`
		Status             string   `json:"status"`
		Claimable          bool     `json:"claimable"`
	}
	decodeStructured(t, got, &gotOutput)
	if got.IsError || gotOutput.Status != "open" || !gotOutput.Claimable || gotOutput.IssueID != issue.ID || len(gotOutput.ArtifactIDs) != 2 {
		t.Fatalf("get review request = %#v", gotOutput)
	}

	listed := call(t, client, "list_review_requests", map[string]any{"status": "open", "claimable": true, "limit": 20})
	var listOutput struct {
		Items []struct {
			ID        string `json:"id"`
			Status    string `json:"status"`
			Claimable bool   `json:"claimable"`
		} `json:"items"`
		HasMore bool `json:"has_more"`
	}
	decodeStructured(t, listed, &listOutput)
	if listed.IsError || len(listOutput.Items) != 1 || listOutput.Items[0].ID != createdReview.Request.ID || !listOutput.Items[0].Claimable {
		t.Fatalf("list review requests = %#v", listOutput)
	}

	cancelled := call(t, client, "cancel_review_request", map[string]any{"review_request_id": createdReview.Request.ID, "expected_version": 1})
	var cancelledOutput struct {
		ID        string `json:"id"`
		Status    string `json:"status"`
		Claimable bool   `json:"claimable"`
	}
	decodeStructured(t, cancelled, &cancelledOutput)
	if cancelled.IsError || cancelledOutput.Status != "cancelled" || cancelledOutput.Claimable {
		t.Fatalf("cancel review request = %#v", cancelledOutput)
	}

	// Create a third review request using direct repository access to test replace_review_request.
	thirdVersion, thirdEventID := advanceReviewedIssueForTest(t, db, issue.ID, source.Now().UTC())
	thirdCreated, err := reviewRepository.CreateReviewRequest(ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          "01ARZ3NDEKTSV4RRFFQ69G5FA3",
		TargetID:           "01ARZ3NDEKTSV4RRFFQ69G5FA4",
		IssueID:            issue.ID,
		TargetIssueVersion: thirdVersion,
		TargetEventID:      thirdEventID,
		ArtifactIDs:        []string{"artifact-9"},
		OccurredAt:         source.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("create third review request via repository: %v", err)
	}

	// Test replace_review_request: atomically supersede third and create fourth.
	successorVersion, successorEventID := advanceReviewedIssueForTest(t, db, issue.ID, source.Now().UTC())
	replaced := call(t, client, "replace_review_request", map[string]any{
		"predecessor_request_id":       thirdCreated.Request.ID,
		"predecessor_expected_version": 1,
		"target_issue_version":         successorVersion,
		"target_event_id":              successorEventID,
		"artifact_ids":                 []string{"artifact-new"},
		"idempotency_key":              "replace-key-1",
	})
	var replaceOutput struct {
		Predecessor struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"predecessor"`
		Successor struct {
			ID        string `json:"id"`
			Status    string `json:"status"`
			Claimable bool   `json:"claimable"`
		} `json:"successor"`
	}
	decodeStructured(t, replaced, &replaceOutput)
	if replaced.IsError || replaceOutput.Predecessor.Status != "superseded" || replaceOutput.Successor.Status != "open" || !replaceOutput.Successor.Claimable {
		t.Fatalf("replace review request = %#v", replaceOutput)
	}
}

func TestReviewCompletionViaMCPUpdatesReviewRequest(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "review-completion.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	createdIssue := call(t, client, "create_issue", map[string]any{"type": "bug", "title": "review completion", "status": "review"})
	var issue struct {
		ID        string `json:"id"`
		DisplayID string `json:"display_id"`
	}
	decodeStructured(t, createdIssue, &issue)
	if createdIssue.IsError {
		t.Fatalf("create issue = %#v", createdIssue)
	}

	claimed := call(t, client, "claim_issue", map[string]any{"issue_id": issue.DisplayID, "lease_seconds": 60})
	var claim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeStructured(t, claimed, &claim)
	if claimed.IsError || claim.Attempt.ID == "" || claim.LeaseToken == "" {
		t.Fatalf("claim issue = %#v", claimed)
	}

	var latestEventID int64
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&latestEventID)
	}); err != nil {
		t.Fatal(err)
	}

	reviewRepository, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	createdReview, err := reviewRepository.CreateReviewRequest(ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          "01ARZ3NDEKTSV4RRFFQ69G5FA1",
		TargetID:           "01ARZ3NDEKTSV4RRFFQ69G5FA2",
		IssueID:            issue.ID,
		TargetIssueVersion: 1,
		TargetEventID:      latestEventID,
		ArtifactIDs:        []string{"artifact-1"},
		OccurredAt:         source.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("create review request: %v", err)
	}
	var reviewRequest struct {
		ID string `json:"id"`
	}
	reviewRequest.ID = createdReview.Request.ID
	if _, err := reviewRepository.ClaimReviewRequest(ctx, ports.ReviewMutationCommand{
		RequestID:       reviewRequest.ID,
		ExpectedVersion: 1,
		ActiveAttemptID: &claim.Attempt.ID,
		OccurredAt:      source.Now().UTC(),
	}); err != nil {
		t.Fatalf("claim review request: %v", err)
	}

	finished := call(t, client, "finish_attempt", map[string]any{
		"attempt_id":     claim.Attempt.ID,
		"lease_token":    claim.LeaseToken,
		"outcome":        "completed",
		"result_summary": "reviewed through MCP",
		"review_outcome": "changes_requested",
		"verification":   []string{"mcp"},
	})
	var completion struct {
		Issue struct {
			Status string `json:"status"`
		} `json:"issue"`
	}
	decodeStructured(t, finished, &completion)
	if finished.IsError || completion.Issue.Status != "ready" {
		t.Fatalf("finish attempt = %#v", finished)
	}

	var requestStatus string
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, `SELECT status FROM review_requests WHERE id = ?`, reviewRequest.ID).Scan(&requestStatus)
	}); err != nil {
		t.Fatal(err)
	}
	if requestStatus != string(domain.ReviewRequestStatusChangesRequested) {
		t.Fatalf("review request status = %q, want changes_requested", requestStatus)
	}
}

func TestFinishAttemptCompletedWorkWithReadyTargetSucceeds(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "finish-ready-noop.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	created := call(t, client, "create_issue", map[string]any{"type": "task", "title": "ready noop", "status": "ready"})
	var createdIssue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &createdIssue)
	if created.IsError || createdIssue.ID == "" {
		t.Fatalf("create_issue = %#v", created)
	}
	claimed := call(t, client, "claim_issue", map[string]any{"issue_id": createdIssue.ID, "lease_seconds": 60})
	var claim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
		Issue      struct {
			Version int64 `json:"version"`
		} `json:"issue"`
	}
	decodeStructured(t, claimed, &claim)
	if claimed.IsError || claim.Attempt.ID == "" || claim.LeaseToken == "" {
		t.Fatalf("claim_issue = %#v", claimed)
	}

	finished := call(t, client, "finish_attempt", map[string]any{
		"attempt_id": claim.Attempt.ID, "lease_token": claim.LeaseToken, "outcome": "completed",
		"result_summary": "checkpoint complete, hand back to the pool", "target_issue_status": "ready",
	})
	var finishOutput struct {
		Issue struct {
			Status  string `json:"status"`
			Version int64  `json:"version"`
		} `json:"issue"`
	}
	decodeStructured(t, finished, &finishOutput)
	if finished.IsError || finishOutput.Issue.Status != "ready" || finishOutput.Issue.Version != claim.Issue.Version+1 {
		t.Fatalf("finish_attempt with target_issue_status=ready = %#v, output = %#v", finished, finishOutput)
	}
}

func TestSearchAndGetChangesTools(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "search-tools.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	created := call(t, client, "create_issue", map[string]any{
		"type": "task", "title": "renewable lease", "description": "Lease renewal coordination",
	})
	var issue struct {
		ID        string `json:"id"`
		DisplayID string `json:"display_id"`
	}
	decodeStructured(t, created, &issue)
	if created.IsError || issue.ID == "" {
		t.Fatalf("create issue = %#v", created)
	}
	comment := call(t, client, "add_comment", map[string]any{
		"issue_id": issue.DisplayID, "content": "renewable lease search content",
	})
	if comment.IsError {
		t.Fatalf("add comment = %#v", comment)
	}

	search := call(t, client, "search", map[string]any{
		"query": "renewable", "entity_types": []string{"issue", "comment"}, "snippet_length": 120,
	})
	var searchOutput struct {
		Results []struct {
			EntityType string  `json:"entity_type"`
			EntityID   string  `json:"entity_id"`
			IssueID    *string `json:"issue_id"`
			Title      string  `json:"title"`
			Snippet    string  `json:"snippet"`
			Score      float64 `json:"score"`
		} `json:"results"`
		NextCursor *string `json:"next_cursor"`
		HasMore    bool    `json:"has_more"`
	}
	decodeStructured(t, search, &searchOutput)
	if search.IsError || len(searchOutput.Results) != 2 || searchOutput.NextCursor != nil || searchOutput.HasMore {
		t.Fatalf("search output = %#v", searchOutput)
	}
	for _, result := range searchOutput.Results {
		if result.EntityID == "" || result.IssueID == nil || *result.IssueID != issue.ID ||
			(result.EntityType != "issue" && result.EntityType != "comment") {
			t.Fatalf("search result = %#v", result)
		}
	}
	invalidSearch := call(t, client, "search", map[string]any{"query": `"`})
	assertDomainError(t, invalidSearch, "INVALID_ARGUMENT", false)

	for _, tc := range []struct {
		name  string
		query string
		valid bool
	}{
		{name: "hyphenated term", query: "multi-project", valid: false},
		{name: "unknown prefix", query: "unknown:term", valid: false},
		{name: "reproduction query", query: "project_ref multi-project router global MCP workspace project root configured default roots stateless", valid: false},
		{name: "quoted phrase", query: `"multi-project"`, valid: true},
	} {
		result := call(t, client, "search", map[string]any{"query": tc.query})
		if tc.valid {
			if result.IsError {
				t.Fatalf("search %q unexpectedly errored: %#v", tc.query, result)
			}
			continue
		}
		assertDomainError(t, result, "INVALID_ARGUMENT", false)
	}

	changes := call(t, client, "get_changes", map[string]any{
		"since_event_id": 0, "issue_id": issue.DisplayID, "event_types": []string{"comment_added"}, "limit": 10,
	})
	var changesOutput struct {
		Events []struct {
			ID        int64  `json:"id"`
			IssueID   string `json:"issue_id"`
			EventType string `json:"event_type"`
		} `json:"events"`
		LatestEventID int64 `json:"latest_event_id"`
		HasMore       bool  `json:"has_more"`
		NextEventID   int64 `json:"next_event_id"`
	}
	decodeStructured(t, changes, &changesOutput)
	if changes.IsError || len(changesOutput.Events) != 1 || changesOutput.Events[0].IssueID != issue.ID ||
		changesOutput.Events[0].EventType != "comment_added" || changesOutput.HasMore ||
		changesOutput.NextEventID != changesOutput.LatestEventID {
		t.Fatalf("changes output = %#v", changesOutput)
	}
}

func TestGraphToolsLifecycleAndValidation(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer func() {
		if err := db.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	root := call(t, client, "create_issue", map[string]any{"type": "task", "title": "Root", "status": "ready"})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, root, &issue)
	graph := call(t, client, "get_issue_graph", map[string]any{"root_issue_id": issue.ID, "depth": 0, "max_nodes": 1})
	var output struct {
		RootIssueID string `json:"root_issue_id"`
		Nodes       []struct {
			ID string `json:"id"`
		} `json:"nodes"`
		Truncated        bool    `json:"truncated"`
		TruncationReason *string `json:"truncation_reason"`
	}
	decodeStructured(t, graph, &output)
	if graph.IsError || output.RootIssueID != issue.ID || len(output.Nodes) != 1 || output.Truncated || output.TruncationReason != nil {
		t.Fatalf("issue graph = %#v", output)
	}
	planning := call(t, client, "get_planning_graph", map[string]any{"max_nodes": 1})
	if planning.IsError {
		t.Fatalf("planning graph = %#v", planning)
	}
	invalid := call(t, client, "get_issue_graph", map[string]any{"root_issue_id": issue.ID, "max_nodes": 0})
	if !invalid.IsError {
		t.Fatalf("schema accepted invalid graph limit: %#v", invalid)
	}
}

func TestGraphAndRelationOutputsUseBoundedProjections(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer func() {
		if err := db.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	root := call(t, client, "create_issue", map[string]any{"type": "task", "title": "Root", "status": "ready", "description": "long body"})
	var rootIssue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, root, &rootIssue)
	related := call(t, client, "create_issue", map[string]any{"type": "task", "title": "Related", "status": "ready", "description": "long body"})
	var relatedIssue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, related, &relatedIssue)

	relation := call(t, client, "manage_issue_relation", map[string]any{
		"action": "add", "source_issue_id": relatedIssue.ID, "target_issue_id": rootIssue.ID, "relation_type": "related_to",
	})
	if relation.IsError {
		t.Fatalf("manage_issue_relation error = %#v", relation)
	}
	var relationPayload map[string]any
	mustDecodeStructuredContent(t, relation, &relationPayload)
	affectedIssues, ok := relationPayload["affected_issues"].([]any)
	if !ok || len(affectedIssues) != 2 {
		t.Fatalf("affected_issues = %#v", relationPayload["affected_issues"])
	}
	for index, item := range affectedIssues {
		issueMap, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("affected issue %d = %#v", index, item)
		}
		for _, field := range []string{"id", "display_id", "version", "status", "effective_status", "unresolved_blocker_count", "is_blocked", "is_claimable"} {
			if _, exists := issueMap[field]; !exists {
				t.Fatalf("affected issue %d missing %q: %#v", index, field, issueMap)
			}
		}
		for _, field := range []string{"description", "acceptance_criteria", "labels", "parent_issue_id", "blocked_reason", "created_at", "updated_at", "closed_at", "archived_at", "active_attempt_id"} {
			if _, exists := issueMap[field]; exists {
				t.Fatalf("affected issue %d unexpectedly includes %q: %#v", index, field, issueMap)
			}
		}
	}

	graph := call(t, client, "get_issue_graph", map[string]any{"root_issue_id": rootIssue.ID, "depth": 1, "max_nodes": 2})
	if graph.IsError {
		t.Fatalf("get_issue_graph error = %#v", graph)
	}
	var graphPayload map[string]any
	mustDecodeStructuredContent(t, graph, &graphPayload)
	nodes, ok := graphPayload["nodes"].([]any)
	if !ok || len(nodes) != 2 {
		t.Fatalf("graph nodes = %#v", graphPayload["nodes"])
	}
	for index, item := range nodes {
		nodeMap, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("graph node %d = %#v", index, item)
		}
		for _, field := range []string{"id", "display_id", "sequence_no", "type", "title", "status", "effective_status", "priority", "unresolved_blocker_count", "is_blocked", "is_claimable"} {
			if _, exists := nodeMap[field]; !exists {
				t.Fatalf("graph node %d missing %q: %#v", index, field, nodeMap)
			}
		}
		for _, field := range []string{"description", "acceptance_criteria", "labels", "parent_issue_id", "blocked_reason", "created_at", "updated_at", "closed_at", "archived_at", "active_attempt_id"} {
			if _, exists := nodeMap[field]; exists {
				t.Fatalf("graph node %d unexpectedly includes %q: %#v", index, field, nodeMap)
			}
		}
	}

	planning := call(t, client, "get_planning_graph", map[string]any{"max_nodes": 2})
	if planning.IsError {
		t.Fatalf("get_planning_graph error = %#v", planning)
	}
	var planningPayload map[string]any
	mustDecodeStructuredContent(t, planning, &planningPayload)
	planningNodes, ok := planningPayload["nodes"].([]any)
	if !ok || len(planningNodes) < 1 {
		t.Fatalf("planning graph nodes = %#v", planningPayload["nodes"])
	}
	for index, item := range planningNodes {
		nodeMap, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("planning graph node %d = %#v", index, item)
		}
		for _, field := range []string{"id", "display_id", "sequence_no", "type", "title", "status", "effective_status", "priority", "unresolved_blocker_count", "is_blocked", "is_claimable"} {
			if _, exists := nodeMap[field]; !exists {
				t.Fatalf("planning graph node %d missing %q: %#v", index, field, nodeMap)
			}
		}
		for _, field := range []string{"description", "acceptance_criteria", "labels", "parent_issue_id", "blocked_reason", "created_at", "updated_at", "closed_at", "archived_at", "active_attempt_id"} {
			if _, exists := nodeMap[field]; exists {
				t.Fatalf("planning graph node %d unexpectedly includes %q: %#v", index, field, nodeMap)
			}
		}
	}
}

func mustDecodeStructuredContent(t *testing.T, result *sdkmcp.CallToolResult, destination any) {
	t.Helper()
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	if err := json.Unmarshal(data, destination); err != nil {
		t.Fatalf("decode structured content: %v", err)
	}
}

func TestNewServerRejectsNilRouter(t *testing.T) {
	_, err := mcpadapter.NewServer(mcpadapter.Options{ServerName: "test-server", ServerVersion: "test-version", ConfigVersion: 1})
	if err == nil {
		t.Fatal("NewServer() accepted nil router")
	}
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) {
		t.Fatalf("NewServer() error = %v, want *domain.Error", err)
	}
	if domainErr.Code != domain.CodeInvalidArgument || domainErr.Message != "project router is required" {
		t.Fatalf("NewServer() error = %#v, want invalid argument with message %q", domainErr, "project router is required")
	}
}

func TestNewServerAcceptsZeroProjectRouter(t *testing.T) {
	router := projectrouting.NewStaticProjectRouter("", "", application.Bundle{})
	_, err := mcpadapter.NewServer(mcpadapter.Options{ProjectRouter: router, ServerName: "test-server", ServerVersion: "test-version", ConfigVersion: 1})
	if err != nil {
		t.Fatalf("NewServer() error = %v, want nil for zero-project router", err)
	}
}

type failingCloseTransport struct {
	sdkmcp.Transport
	connected chan struct{}
	err       error
}

func (transport failingCloseTransport) Connect(ctx context.Context) (sdkmcp.Connection, error) {
	conn, err := transport.Transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	close(transport.connected)
	return failingCloseConnection{Connection: conn, err: transport.err}, nil
}

type failingCloseConnection struct {
	sdkmcp.Connection
	err error
}

func (conn failingCloseConnection) Close() error {
	return errors.Join(conn.Connection.Close(), conn.err)
}

func TestRunReportsCloseFailureOnCancellation(t *testing.T) {
	server, err := mcpadapter.NewServer(mcpadapter.Options{
		ProjectRouter: projectrouting.NewStaticProjectRouter("", "", application.Bundle{}),
		ServerName:    "test-server", ServerVersion: "test-version", ConfigVersion: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	serverTransport, _ := sdkmcp.NewInMemoryTransports()
	closeErr := errors.New("transport close failed")
	transport := failingCloseTransport{Transport: serverTransport, connected: make(chan struct{}), err: closeErr}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx, transport) }()
	<-transport.connected
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || !errors.Is(err, closeErr) {
			t.Fatalf("Run error = %v; want cancellation and close failure", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestRunCancellationWithIOTransport(t *testing.T) {
	server, err := mcpadapter.NewServer(mcpadapter.Options{
		ProjectRouter: projectrouting.NewStaticProjectRouter("", "", application.Bundle{}),
		ServerName:    "test-server", ServerVersion: "test-version", ConfigVersion: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	pipeReader, writer := io.Pipe()
	defer writer.Close()
	reader := &signalingReader{
		ReadCloser: pipeReader,
		started:    make(chan struct{}),
		readDone:   make(chan struct{}),
	}
	transport := failingCloseTransport{
		Transport: &sdkmcp.IOTransport{Reader: reader, Writer: nopWriteCloser{Writer: io.Discard}},
		connected: make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx, transport) }()
	<-reader.started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("Run error = %v; want cancellation without expected pipe-close error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

type signalingReader struct {
	io.ReadCloser
	started  chan struct{}
	readDone chan struct{}
	once     sync.Once
	doneOnce sync.Once
}

func (reader *signalingReader) Read(p []byte) (int, error) {
	reader.once.Do(func() { close(reader.started) })
	n, err := reader.ReadCloser.Read(p)
	if reader.readDone != nil {
		reader.doneOnce.Do(func() { close(reader.readDone) })
	}
	return n, err
}

func (reader *signalingReader) Close() error {
	err := reader.ReadCloser.Close()
	if reader.readDone != nil {
		select {
		case <-reader.readDone:
		case <-time.After(time.Second):
		}
	}
	return err
}

func TestNewServerRequiresActivityService(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "activity-required.db")
	db, source := openDatabase(t, databasePath)
	defer func() {
		if err := db.Close(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	options := composeServices(t, db, source)
	services := servicesFromOptions(t, options)
	services.ActivityService = nil
	options.ProjectRouter = projectrouting.NewStaticProjectRouter(projectID, "", services)
	_, err := mcpadapter.NewServer(options)
	if err == nil {
		t.Fatal("NewServer() succeeded without activity service")
	}
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) {
		t.Fatalf("NewServer() error = %v, want *domain.Error", err)
	}
	if domainErr.Code != domain.CodeInvalidArgument || domainErr.Message != "activity service is required" {
		t.Fatalf("NewServer() error = %#v, want invalid argument with message %q", domainErr, "activity service is required")
	}
}

func TestNewServerRequiresRelationService(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "project.db")
	db, source := openDatabase(t, databasePath)
	defer func() {
		if err := db.Close(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	options := composeServices(t, db, source)
	services := servicesFromOptions(t, options)
	services.RelationService = nil
	options.ProjectRouter = projectrouting.NewStaticProjectRouter(projectID, "", services)
	_, err := mcpadapter.NewServer(options)
	if !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
		t.Fatalf("NewServer() error = %v, want missing relation service error", err)
	}
}

func TestNewServerRequiresSessionService(t *testing.T) {
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer func() {
		if err := db.Close(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	options := composeServices(t, db, source)
	services := servicesFromOptions(t, options)
	services.SessionService = nil
	options.ProjectRouter = projectrouting.NewStaticProjectRouter(projectID, "", services)
	_, err := mcpadapter.NewServer(options)
	if !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
		t.Fatalf("NewServer() error = %v, want missing session service error", err)
	}
}

func TestNewServerRequiresDecisionService(t *testing.T) {
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "decision-required.db"))
	defer func() {
		if err := db.Close(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	options := composeServices(t, db, source)
	services := servicesFromOptions(t, options)
	services.DecisionService = nil
	options.ProjectRouter = projectrouting.NewStaticProjectRouter(projectID, "", services)
	_, err := mcpadapter.NewServer(options)
	if !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
		t.Fatalf("NewServer() error = %v, want missing decision service error", err)
	}
}

func TestAgentSessionLifecyclePersistence(t *testing.T) {
	t.Skip("explicit agent_session_handle lifecycle replaces connection-derived attribution")
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "sessions.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))

	waitForAgentSession(t, db)
	session := readAgentSession(t, db)
	if session.Count != 1 || session.ClientName != "test-client" || session.ClientVersion != "test" ||
		!session.StartedAt.Equal(source.Now()) || !session.LastSeenAt.Equal(source.Now()) || session.EndedAt != nil {
		t.Fatalf("initial agent session = %#v", session)
	}

	source.Advance(time.Minute)
	result := call(t, client, "get_project", map[string]any{})
	if result.IsError {
		t.Fatalf("get_project result = %#v", result)
	}
	// get_project is readOnlyHint: true (ISSUE-53) and must not durably
	// write agent_sessions.last_seen_at as part of its invocation
	// (ISSUE-99): LastSeenAt stays at its creation-time value, not the
	// advanced clock the call itself observed.
	session = readAgentSession(t, db)
	if !session.LastSeenAt.Equal(session.StartedAt) {
		t.Fatalf("get_project (read-only) touched LastSeenAt = %v, want unchanged at %v", session.LastSeenAt, session.StartedAt)
	}

	created := call(t, client, "create_issue", map[string]any{"type": "task", "title": "touch control"})
	if created.IsError {
		t.Fatalf("create_issue result = %#v", created)
	}
	// create_issue is mutating and must still touch the session on every
	// call, so activity tracking remains correlated with actual writes.
	session = readAgentSession(t, db)
	if !session.LastSeenAt.Equal(source.Now()) {
		t.Fatalf("create_issue (mutating) did not touch LastSeenAt = %v, want %v", session.LastSeenAt, source.Now())
	}

	stop()
	stop()
	session = readAgentSession(t, db)
	if session.Count != 1 || session.EndedAt == nil || !session.EndedAt.Equal(session.LastSeenAt) {
		t.Fatalf("ended agent session = %#v", session)
	}
	endedAt := *session.EndedAt
	stop()
	session = readAgentSession(t, db)
	if session.Count != 1 || session.EndedAt == nil || !session.EndedAt.Equal(endedAt) {
		t.Fatalf("repeated shutdown changed agent session = %#v", session)
	}
}

// TestReadOnlyToolsDoNotDurablyTouchAgentSession is the ISSUE-99 regression
// test: readOnlyHint: true tools (get_project, the always-present core
// tool, and list_issues, a non-core read-only tool) must not write
// agent_sessions.last_seen_at as part of their invocation. create_issue is
// a mutating control: it must still touch the session, proving the two
// assertions above would actually catch a regression (a broken test
// fixture, or Touch becoming a structural no-op) rather than passing
// vacuously.
func TestReadOnlyToolsDoNotDurablyTouchAgentSession(t *testing.T) {
	t.Skip("explicit agent_session_handle lifecycle replaces connection-derived attribution")
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "read-only-no-touch.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	waitForAgentSession(t, db)
	initial := readAgentSession(t, db)
	if initial.Count != 1 {
		t.Fatalf("initial agent session = %#v", initial)
	}

	source.Advance(time.Minute)

	if result := call(t, client, "get_project", map[string]any{}); result.IsError {
		t.Fatalf("get_project result = %#v", result)
	}
	afterGetProject := readAgentSession(t, db)
	if afterGetProject.Count != initial.Count || !afterGetProject.LastSeenAt.Equal(initial.LastSeenAt) {
		t.Fatalf("get_project (read-only, core) mutated agent session: before = %#v, after = %#v", initial, afterGetProject)
	}

	if result := call(t, client, "list_issues", map[string]any{}); result.IsError {
		t.Fatalf("list_issues result = %#v", result)
	}
	afterListIssues := readAgentSession(t, db)
	if afterListIssues.Count != initial.Count || !afterListIssues.LastSeenAt.Equal(initial.LastSeenAt) {
		t.Fatalf("list_issues (read-only, non-core) mutated agent session: before = %#v, after = %#v", initial, afterListIssues)
	}

	created := call(t, client, "create_issue", map[string]any{"type": "task", "title": "touch control"})
	if created.IsError {
		t.Fatalf("create_issue result = %#v", created)
	}
	afterCreateIssue := readAgentSession(t, db)
	if !afterCreateIssue.LastSeenAt.Equal(source.Now()) {
		t.Fatalf("create_issue (mutating) did not touch LastSeenAt = %v, want %v (control assertion would not have caught a regression above)", afterCreateIssue.LastSeenAt, source.Now())
	}
}

func TestAgentSessionHTTPStreamableSessionIDMapping(t *testing.T) {
	t.Skip("explicit agent_session_handle lifecycle replaces connection-derived attribution")
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "http-sessions.db"))
	defer db.Close(ctx)
	options := composeServices(t, db, source)
	server, err := mcpadapter.NewServer(options)
	if err != nil {
		t.Fatal(err)
	}
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server.SDKServer() }, nil)
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	transport := &sdkmcp.StreamableClientTransport{
		Endpoint:             httpServer.URL,
		HTTPClient:           httpServer.Client(),
		DisableStandaloneSSE: true,
	}
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-http-client", Version: "test"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()

	sdkSessionID := session.ID()
	if sdkSessionID == "" {
		t.Fatal("streamable session ID was empty")
	}

	waitForAgentSession(t, db)
	created := readAgentSession(t, db)
	if created.Count != 1 || created.EndedAt != nil {
		t.Fatalf("created agent session = %#v", created)
	}

	if err := server.EndSession(ctx, sdkSessionID); err != nil {
		t.Fatalf("EndSession() error = %v", err)
	}
	ended := readAgentSession(t, db)
	if ended.Count != 1 || ended.EndedAt == nil {
		t.Fatalf("ended agent session = %#v", ended)
	}
	endedAt := *ended.EndedAt
	if err := server.EndSession(ctx, sdkSessionID); err != nil {
		t.Fatalf("repeat EndSession() error = %v", err)
	}
	repeated := readAgentSession(t, db)
	if repeated.Count != 1 || repeated.EndedAt == nil || !repeated.EndedAt.Equal(endedAt) {
		t.Fatalf("repeated EndSession changed agent session = %#v", repeated)
	}
}

func TestAgentSessionEndSessionIgnoresUnknownOrEmptyIDs(t *testing.T) {
	t.Skip("explicit agent_session_handle lifecycle replaces connection-derived attribution")
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "unknown-session.db"))
	defer db.Close(ctx)
	options := composeServices(t, db, source)
	server, err := mcpadapter.NewServer(options)
	if err != nil {
		t.Fatal(err)
	}
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server.SDKServer() }, nil)
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	transport := &sdkmcp.StreamableClientTransport{
		Endpoint:             httpServer.URL,
		HTTPClient:           httpServer.Client(),
		DisableStandaloneSSE: true,
	}
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-http-client", Version: "test"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()

	waitForAgentSession(t, db)
	before := readAgentSession(t, db)
	if before.EndedAt != nil {
		t.Fatalf("created agent session before no-op = %#v", before)
	}
	if err := server.EndSession(ctx, ""); err != nil {
		t.Fatalf("EndSession(empty) error = %v", err)
	}
	if err := server.EndSession(ctx, "unknown"); err != nil {
		t.Fatalf("EndSession(unknown) error = %v", err)
	}
	after := readAgentSession(t, db)
	if after.Count != before.Count || after.EndedAt != nil {
		t.Fatalf("unknown/empty EndSession changed session = %#v", after)
	}
}

func TestAgentSessionTrackingIsReleasedAcrossHTTPSessions(t *testing.T) {
	t.Skip("explicit agent_session_handle lifecycle replaces connection-derived attribution")
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "session-tracking.db"))
	defer db.Close(ctx)
	options := composeServices(t, db, source)
	server, err := mcpadapter.NewServer(options)
	if err != nil {
		t.Fatal(err)
	}
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server.SDKServer() }, nil)
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	// One server serves every session, so ending a session must leave nothing
	// behind. EndSession stands in for the DELETE handling the HTTP transport
	// wires up around this same server.
	const cycles = 5
	for cycle := 1; cycle <= cycles; cycle++ {
		transport := &sdkmcp.StreamableClientTransport{
			Endpoint:             httpServer.URL,
			HTTPClient:           httpServer.Client(),
			DisableStandaloneSSE: true,
		}
		client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-http-client", Version: "test"}, nil)
		session, err := client.Connect(ctx, transport, nil)
		if err != nil {
			t.Fatalf("cycle %d connect: %v", cycle, err)
		}
		waitForTrackedConnections(t, server, 1)
		if err := server.EndSession(ctx, session.ID()); err != nil {
			t.Fatalf("cycle %d EndSession() error = %v", cycle, err)
		}
		if err := session.Close(); err != nil {
			t.Fatalf("cycle %d close: %v", cycle, err)
		}
		connections, started := server.TrackedSessionCounts()
		if connections != 0 || started != 0 {
			t.Fatalf("cycle %d tracked connections = %d, started = %d, want 0 and 0", cycle, connections, started)
		}
	}

	if total := readAgentSession(t, db).Count; total != cycles {
		t.Fatalf("durable agent sessions = %d, want %d", total, cycles)
	}
	if open := readOpenAgentSessionCount(t, db); open != 0 {
		t.Fatalf("open durable agent sessions = %d, want 0", open)
	}
}

func TestAgentSessionStdioShutdownEndsOnce(t *testing.T) {
	t.Skip("explicit agent_session_handle lifecycle replaces connection-derived attribution")
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "stdio-endonce.db"))
	defer db.Close(ctx)
	options := composeServices(t, db, source)
	repository := &countingAgentSessionRepository{}
	sessions, err := application.NewAgentSessionService(repository, source, staticSessionIDGenerator{})
	if err != nil {
		t.Fatal(err)
	}
	services := servicesFromOptions(t, options)
	services.SessionService = sessions
	options.ProjectRouter = projectrouting.NewStaticProjectRouter(projectID, "", services)
	client, stop := newClient(t, options)
	if client == nil {
		t.Fatal("newClient() returned nil client")
	}
	deadline := time.Now().Add(2 * time.Second)
	for repository.CreateCalls() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := repository.CreateCalls(); got != 1 {
		t.Fatalf("CreateAgentSession calls = %d, want 1", got)
	}
	stop()
	if got := repository.EndCalls(); got != 1 {
		t.Fatalf("EndAgentSession calls = %d, want 1", got)
	}
	stop()
	if got := repository.EndCalls(); got != 1 {
		t.Fatalf("second end call count = %d, want 1", got)
	}
}

func TestExplicitAgentSessionHandleAttribution(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "explicit-handle.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	createdSession := call(t, client, "create_agent_session", map[string]any{"client_name": "test-agent"})
	var sessionOutput struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
		Handle string `json:"agent_session_handle"`
	}
	decodeStructured(t, createdSession, &sessionOutput)
	if createdSession.IsError || sessionOutput.Session.ID == "" || sessionOutput.Handle == "" {
		t.Fatalf("create_agent_session = %#v", sessionOutput)
	}
	initial := readAgentSession(t, db)
	source.Advance(time.Minute)
	createdIssue := call(t, client, "create_issue", map[string]any{"type": "task", "title": "attributed", "agent_session_handle": sessionOutput.Handle})
	if createdIssue.IsError {
		t.Fatalf("create_issue = %#v", createdIssue)
	}
	if touched := readAgentSession(t, db); !touched.LastSeenAt.Equal(source.Now()) || touched.LastSeenAt.Equal(initial.LastSeenAt) {
		t.Fatalf("mutating attributed call did not touch session: %#v", touched)
	}

	ended := call(t, client, "end_agent_session", map[string]any{"agent_session_handle": sessionOutput.Handle})
	if ended.IsError {
		t.Fatalf("end_agent_session = %#v", ended)
	}
	invalid := call(t, client, "create_issue", map[string]any{"type": "task", "title": "rejected", "agent_session_handle": sessionOutput.Handle})
	assertDomainError(t, invalid, domain.CodeSessionNotActive, false)
}

// TestAgentSessionTouchIsBestEffortNotAtomicWithMutation locks in the
// ISSUE-198 decision: resolve-and-touch runs in its own transaction before
// the business mutation opens, so a business-side failure (VERSION_CONFLICT
// here) does not roll back an already-advanced last_seen_at. See docs/03
// section 2.1.
func TestAgentSessionTouchIsBestEffortNotAtomicWithMutation(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "best-effort-touch.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	createdSession := call(t, client, "create_agent_session", map[string]any{"client_name": "test-agent"})
	var sessionOutput struct {
		Handle string `json:"agent_session_handle"`
	}
	decodeStructured(t, createdSession, &sessionOutput)
	if createdSession.IsError || sessionOutput.Handle == "" {
		t.Fatalf("create_agent_session = %#v", createdSession)
	}
	created := call(t, client, "create_issue", map[string]any{"type": "task", "title": "conflict target"})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &issue)
	if created.IsError || issue.ID == "" {
		t.Fatalf("create_issue = %#v", created)
	}

	initial := readAgentSession(t, db)
	source.Advance(time.Minute)
	conflicted := call(t, client, "update_issue", map[string]any{
		"issue_id": issue.ID, "expected_version": int64(999), "changes": map[string]any{"title": "won't apply"},
		"agent_session_handle": sessionOutput.Handle,
	})
	assertDomainError(t, conflicted, domain.CodeVersionConflict, true)
	if touched := readAgentSession(t, db); !touched.LastSeenAt.Equal(source.Now()) || touched.LastSeenAt.Equal(initial.LastSeenAt) {
		t.Fatalf("failed mutation left last_seen_at untouched = %#v, want it advanced (best-effort pre-touch)", touched)
	}
}

func TestAttemptEventsFollowCurrentMCPConnectionSession(t *testing.T) {
	t.Skip("explicit agent_session_handle lifecycle replaces connection-derived attribution")
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "attempt-sessions.db"))
	defer db.Close(ctx)
	clientA, stopA := newClient(t, composeServices(t, db, source))
	created := call(t, clientA, "create_issue", map[string]any{"type": "task", "title": "handoff", "status": "ready"})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &issue)
	claimed := call(t, clientA, "claim_issue", map[string]any{"issue_id": issue.ID})
	var claim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeStructured(t, claimed, &claim)
	if created.IsError || claimed.IsError || claim.Attempt.ID == "" || claim.LeaseToken == "" {
		t.Fatalf("connection A outputs = created %#v claimed %#v", created, claimed)
	}
	stopA()
	clientB, stopB := newClient(t, composeServices(t, db, source))
	defer stopB()
	note := call(t, clientB, "save_attempt_note", map[string]any{
		"attempt_id": claim.Attempt.ID, "lease_token": claim.LeaseToken, "kind": "checkpoint", "content": "handoff checkpoint",
	})
	if note.IsError {
		t.Fatalf("connection B note = %#v", note)
	}
	finished := call(t, clientB, "finish_attempt", map[string]any{
		"attempt_id": claim.Attempt.ID, "lease_token": claim.LeaseToken,
		"outcome": "completed", "result_summary": "done", "target_issue_status": "done",
	})
	if finished.IsError {
		t.Fatalf("connection B finish = %#v", finished)
	}
	var attemptSession string
	var events []struct {
		Type    string
		Session sql.NullString
	}
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT session_id FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&attemptSession); err != nil {
			return err
		}
		rows, err := query.QueryContext(ctx, `SELECT event_type, session_id FROM issue_events WHERE attempt_id = ? ORDER BY id`, claim.Attempt.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var event struct {
				Type    string
				Session sql.NullString
			}
			if err := rows.Scan(&event.Type, &event.Session); err != nil {
				return err
			}
			events = append(events, event)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if attemptSession == "" || len(events) != 3 || !events[0].Session.Valid || !events[1].Session.Valid || !events[2].Session.Valid ||
		events[0].Type != "attempt_started" || events[1].Type != "checkpoint_saved" || events[2].Type != "attempt_completed" ||
		events[0].Session.String == events[1].Session.String || events[1].Session.String != events[2].Session.String ||
		attemptSession != events[0].Session.String {
		t.Fatalf("attempt session attribution = attempt %q events %#v", attemptSession, events)
	}
}

func waitForAgentSession(t *testing.T, db *sqlite.DB) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if readAgentSession(t, db).Count == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("agent session was not created")
		}
		time.Sleep(time.Millisecond)
	}
}

func waitForTrackedConnections(t *testing.T, server *mcpadapter.Server, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		connections, started := server.TrackedSessionCounts()
		if connections == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("tracked connections = %d, started = %d, want %d connections", connections, started, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func readOpenAgentSessionCount(t *testing.T, db *sqlite.DB) int {
	t.Helper()
	var open int
	if err := db.Read(context.Background(), func(ctx context.Context, query sqlite.Queryer) error {
		return query.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_sessions WHERE ended_at IS NULL").Scan(&open)
	}); err != nil {
		t.Fatal(err)
	}
	return open
}

func TestAgentSessionCreationFailureDoesNotChangeToolLifecycle(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "failed-session.db"))
	defer db.Close(ctx)
	options := composeServices(t, db, source)
	repository, err := sqlite.NewAgentSessionRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := application.NewAgentSessionService(repository, source, failingSessionIDGenerator{})
	if err != nil {
		t.Fatal(err)
	}
	services := servicesFromOptions(t, options)
	services.SessionService = sessions
	options.ProjectRouter = projectrouting.NewStaticProjectRouter(projectID, "", services)
	client, stop := newClient(t, options)
	result := call(t, client, "get_project", map[string]any{})
	if result.IsError {
		t.Fatalf("get_project result after session creation failure = %#v", result)
	}
	created := call(t, client, "create_issue", map[string]any{"type": "task", "title": "unmapped", "status": "ready"})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &issue)
	claimed := call(t, client, "claim_issue", map[string]any{"issue_id": issue.ID})
	var claim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
	}
	decodeStructured(t, claimed, &claim)
	if claimed.IsError || claim.Attempt.ID == "" {
		t.Fatalf("claim after session creation failure = %#v", claimed)
	}
	stop()
	if session := readAgentSession(t, db); session.Count != 0 {
		t.Fatalf("agent sessions after creation failure = %#v", session)
	}
	var attemptSession, eventSession sql.NullString
	if err := db.Read(ctx, func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT session_id FROM work_attempts WHERE id = ?`, claim.Attempt.ID).Scan(&attemptSession); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT session_id FROM issue_events WHERE attempt_id = ? AND event_type = 'attempt_started'`, claim.Attempt.ID).Scan(&eventSession)
	}); err != nil {
		t.Fatal(err)
	}
	if attemptSession.Valid || eventSession.Valid {
		t.Fatalf("unmapped claim sessions = attempt %#v event %#v", attemptSession, eventSession)
	}
}

type staticSessionIDGenerator struct{}

func (staticSessionIDGenerator) New() (string, error) {
	return projectID, nil
}

type countingAgentSessionRepository struct {
	mu          sync.Mutex
	createCalls int
	endCalls    int
}

func (repository *countingAgentSessionRepository) CreateAgentSession(ctx context.Context, cmd ports.CreateAgentSessionCommand) (domain.AgentSession, error) {
	repository.mu.Lock()
	repository.createCalls++
	repository.mu.Unlock()
	return cmd.Session, nil
}

func (repository *countingAgentSessionRepository) ResolveAgentSessionHandle(context.Context, ports.ResolveAgentSessionHandleCommand) (string, error) {
	return projectID, nil
}

func (repository *countingAgentSessionRepository) ResolveAndTouchAgentSessionHandle(context.Context, ports.ResolveAndTouchAgentSessionHandleCommand) (string, error) {
	return projectID, nil
}

func (repository *countingAgentSessionRepository) EndAgentSessionByHandle(context.Context, ports.EndAgentSessionByHandleCommand) (domain.AgentSession, error) {
	repository.mu.Lock()
	repository.endCalls++
	repository.mu.Unlock()
	return domain.AgentSession{ID: projectID}, nil
}

func (repository *countingAgentSessionRepository) TouchAgentSession(ctx context.Context, cmd ports.TouchAgentSessionCommand) (domain.AgentSession, error) {
	return domain.AgentSession{ID: cmd.SessionID}, nil
}

func (repository *countingAgentSessionRepository) EndAgentSession(ctx context.Context, cmd ports.EndAgentSessionCommand) (domain.AgentSession, error) {
	repository.mu.Lock()
	repository.endCalls++
	repository.mu.Unlock()
	return domain.AgentSession{ID: cmd.SessionID}, nil
}

func (repository *countingAgentSessionRepository) CreateCalls() int {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.createCalls
}

func (repository *countingAgentSessionRepository) EndCalls() int {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.endCalls
}

type failingSessionIDGenerator struct{}

func (failingSessionIDGenerator) New() (string, error) {
	return "", errors.New("session ID generation failed")
}

type agentSessionRow struct {
	Count         int
	ClientName    string
	ClientVersion string
	StartedAt     time.Time
	LastSeenAt    time.Time
	EndedAt       *time.Time
}

func readAgentSession(t *testing.T, db *sqlite.DB) agentSessionRow {
	t.Helper()
	var result agentSessionRow
	err := db.Read(context.Background(), func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_sessions").Scan(&result.Count); err != nil {
			return err
		}
		if result.Count == 0 {
			return nil
		}
		var (
			startedAt, lastSeenAt  string
			clientVersion, endedAt sql.NullString
		)
		if err := query.QueryRowContext(ctx, `SELECT client_name, client_version, started_at, last_seen_at, ended_at
			FROM agent_sessions ORDER BY started_at, id LIMIT 1`).
			Scan(&result.ClientName, &clientVersion, &startedAt, &lastSeenAt, &endedAt); err != nil {
			return err
		}
		result.ClientVersion = clientVersion.String
		var err error
		if result.StartedAt, err = time.Parse(time.RFC3339Nano, startedAt); err != nil {
			return err
		}
		if result.LastSeenAt, err = time.Parse(time.RFC3339Nano, lastSeenAt); err != nil {
			return err
		}
		if endedAt.Valid {
			ended, err := time.Parse(time.RFC3339Nano, endedAt.String)
			if err != nil {
				return err
			}
			result.EndedAt = &ended
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestAttemptToolsLifecycle(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()
	created := call(t, client, "create_issue", map[string]any{"type": "task", "title": "leased", "status": "ready"})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &issue)
	claimed := call(t, client, "claim_issue", map[string]any{"issue_id": issue.ID, "lease_seconds": 60})
	var output struct {
		Issue struct {
			ID      string `json:"id"`
			Status  string `json:"status"`
			Version int64  `json:"version"`
		} `json:"issue"`
		Attempt struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeStructured(t, claimed, &output)
	if claimed.IsError || output.Issue.ID == "" || output.Issue.Status != "ready" || output.Attempt.Kind != "work" || output.LeaseToken == "" {
		t.Fatalf("claim metadata = issue %q status %q kind %q token present %t",
			output.Issue.ID, output.Issue.Status, output.Attempt.Kind, output.LeaseToken != "")
	}
	saved := call(t, client, "save_attempt_note", map[string]any{
		"attempt_id": output.Attempt.ID, "lease_token": output.LeaseToken, "kind": "checkpoint",
		"content": "durable checkpoint", "next_steps": []string{"resume"}, "important": true, "artifacts": []any{},
	})
	var noteOutput struct {
		AttemptNote struct {
			ID        string    `json:"id"`
			AttemptID string    `json:"attempt_id"`
			Kind      string    `json:"kind"`
			Content   string    `json:"content"`
			NextSteps []string  `json:"next_steps"`
			Important bool      `json:"important"`
			CreatedAt time.Time `json:"created_at"`
		} `json:"attempt_note"`
		Artifacts []struct {
			ID        string          `json:"id"`
			IssueID   string          `json:"issue_id"`
			AttemptID *string         `json:"attempt_id"`
			Type      string          `json:"type"`
			URI       string          `json:"uri"`
			Title     *string         `json:"title"`
			Metadata  json.RawMessage `json:"metadata"`
			CreatedAt time.Time       `json:"created_at"`
		} `json:"artifacts"`
	}
	decodeStructured(t, saved, &noteOutput)
	if saved.IsError || noteOutput.AttemptNote.ID == "" || noteOutput.AttemptNote.AttemptID != output.Attempt.ID ||
		noteOutput.AttemptNote.Kind != "checkpoint" || noteOutput.AttemptNote.Content != "durable checkpoint" ||
		!reflect.DeepEqual(noteOutput.AttemptNote.NextSteps, []string{"resume"}) || !noteOutput.AttemptNote.Important ||
		noteOutput.AttemptNote.CreatedAt.IsZero() || len(noteOutput.Artifacts) != 0 {
		t.Fatalf("save note output = %#v", noteOutput)
	}
	savedWithArtifacts := call(t, client, "save_attempt_note", map[string]any{
		"attempt_id": output.Attempt.ID, "lease_token": output.LeaseToken, "kind": "progress",
		"content": "note", "artifacts": []any{
			map[string]any{"type": "file", "uri": "internal/application/attempt_service.go", "title": "service", "metadata": map[string]any{"language": "go"}},
			map[string]any{"type": "url", "uri": "https://example.invalid/build/42"},
		},
	})
	var artifactOutput struct {
		Artifacts []struct {
			ID        string         `json:"id"`
			IssueID   string         `json:"issue_id"`
			AttemptID *string        `json:"attempt_id"`
			Type      string         `json:"type"`
			URI       string         `json:"uri"`
			Title     *string        `json:"title"`
			Metadata  map[string]any `json:"metadata"`
			CreatedAt time.Time      `json:"created_at"`
		} `json:"artifacts"`
	}
	decodeStructured(t, savedWithArtifacts, &artifactOutput)
	if savedWithArtifacts.IsError || len(artifactOutput.Artifacts) != 2 ||
		artifactOutput.Artifacts[0].ID == "" || artifactOutput.Artifacts[0].IssueID != issue.ID ||
		artifactOutput.Artifacts[0].AttemptID == nil || *artifactOutput.Artifacts[0].AttemptID != output.Attempt.ID ||
		artifactOutput.Artifacts[0].Type != "file" || artifactOutput.Artifacts[0].URI != "internal/application/attempt_service.go" ||
		artifactOutput.Artifacts[0].Title == nil || *artifactOutput.Artifacts[0].Title != "service" ||
		artifactOutput.Artifacts[0].Metadata["language"] != "go" || artifactOutput.Artifacts[0].CreatedAt.IsZero() {
		t.Fatalf("save note artifacts output = %#v", artifactOutput)
	}
	unsafeArtifacts := call(t, client, "save_attempt_note", map[string]any{
		"attempt_id": output.Attempt.ID, "lease_token": output.LeaseToken, "kind": "progress",
		"content": "note", "artifacts": []any{map[string]any{"type": "file", "uri": "../outside"}},
	})
	assertDomainError(t, unsafeArtifacts, "INVALID_ARGUMENT", false)
	idempotentNote := call(t, client, "save_attempt_note", map[string]any{
		"attempt_id": output.Attempt.ID, "lease_token": output.LeaseToken, "kind": "progress",
		"content": "idempotent note", "idempotency_key": "note-key",
	})
	var idempotentOutput struct {
		AttemptNote struct {
			ID string `json:"id"`
		} `json:"attempt_note"`
	}
	decodeStructured(t, idempotentNote, &idempotentOutput)
	if idempotentNote.IsError || idempotentOutput.AttemptNote.ID == "" {
		t.Fatalf("idempotent save_attempt_note result = %#v", idempotentNote)
	}
	replayedNote := call(t, client, "save_attempt_note", map[string]any{
		"attempt_id": output.Attempt.ID, "lease_token": output.LeaseToken, "kind": "progress",
		"content": "idempotent note", "idempotency_key": "note-key",
	})
	var replayedNoteOutput struct {
		AttemptNote struct {
			ID string `json:"id"`
		} `json:"attempt_note"`
	}
	decodeStructured(t, replayedNote, &replayedNoteOutput)
	if replayedNote.IsError || replayedNoteOutput.AttemptNote.ID != idempotentOutput.AttemptNote.ID {
		t.Fatalf("replayed save_attempt_note result = %#v, want note ID %q", replayedNote, idempotentOutput.AttemptNote.ID)
	}
	conflictingNote := call(t, client, "save_attempt_note", map[string]any{
		"attempt_id": output.Attempt.ID, "lease_token": output.LeaseToken, "kind": "progress",
		"content": "different content", "idempotency_key": "note-key",
	})
	assertDomainError(t, conflictingNote, "IDEMPOTENCY_CONFLICT", false)
	listed := call(t, client, "list_issues", map[string]any{"effective_statuses": []string{"in_progress"}, "view": "full"})
	var listedOutput struct {
		Items []struct {
			EffectiveStatus string  `json:"effective_status"`
			ActiveAttemptID *string `json:"active_attempt_id"`
		} `json:"items"`
	}
	decodeStructured(t, listed, &listedOutput)
	if listed.IsError || len(listedOutput.Items) != 1 || listedOutput.Items[0].EffectiveStatus != "in_progress" ||
		listedOutput.Items[0].ActiveAttemptID == nil || *listedOutput.Items[0].ActiveAttemptID != output.Attempt.ID {
		t.Fatalf("listed output = %#v", listedOutput)
	}
	renewed := call(t, client, "renew_attempt", map[string]any{"attempt_id": output.Attempt.ID, "lease_token": output.LeaseToken, "lease_seconds": 60})
	if renewed.IsError {
		t.Fatalf("renew result = %#v", renewed)
	}
	invalid := call(t, client, "renew_attempt", map[string]any{"attempt_id": output.Attempt.ID, "lease_token": "bad"})
	assertDomainError(t, invalid, "INVALID_LEASE_TOKEN", false)
	invalidFinishArtifacts := call(t, client, "finish_attempt", map[string]any{
		"attempt_id": output.Attempt.ID, "lease_token": output.LeaseToken, "outcome": "failed",
		"result_summary": "done", "failure_reason_code": "other", "artifacts": []any{map[string]any{"type": "file", "uri": "../outside"}},
	})
	assertDomainError(t, invalidFinishArtifacts, "INVALID_ARGUMENT", false)
	invalidAcknowledgement := call(t, client, "finish_attempt", map[string]any{
		"attempt_id": output.Attempt.ID, "lease_token": output.LeaseToken, "outcome": "completed",
		"result_summary": "implemented", "target_issue_status": "done", "acknowledged_changes": map[string]any{},
	})
	if !invalidAcknowledgement.IsError {
		t.Fatalf("invalid acknowledgement was accepted: %#v", invalidAcknowledgement)
	}
	finished := call(t, client, "finish_attempt", map[string]any{
		"attempt_id": output.Attempt.ID, "lease_token": output.LeaseToken, "outcome": "completed",
		"result_summary": "implemented", "target_issue_status": "done", "verification": []string{"tests"},
		"idempotency_key": "finish-retry", "acknowledged_changes": nil, "view": "full",
		"artifacts": []any{
			map[string]any{"type": "file", "uri": "internal/application/attempt_service.go", "title": "service", "metadata": map[string]any{"language": "go"}},
			map[string]any{"type": "url", "uri": "https://example.invalid/build/42"},
		},
	})
	replayed := call(t, client, "finish_attempt", map[string]any{
		"attempt_id": output.Attempt.ID, "lease_token": output.LeaseToken, "outcome": "completed",
		"result_summary": "implemented", "target_issue_status": "done", "verification": []string{"tests"},
		"idempotency_key": "finish-retry", "view": "full",
		"artifacts": []any{
			map[string]any{"type": "file", "uri": "internal/application/attempt_service.go", "title": "service", "metadata": map[string]any{"language": "go"}},
			map[string]any{"type": "url", "uri": "https://example.invalid/build/42"},
		},
	})
	if replayed.IsError || !reflect.DeepEqual(finished.StructuredContent, replayed.StructuredContent) {
		t.Fatalf("finish replay = %#v, first = %#v", replayed, finished)
	}
	conflict := call(t, client, "finish_attempt", map[string]any{
		"attempt_id": output.Attempt.ID, "lease_token": output.LeaseToken, "outcome": "completed",
		"result_summary": "changed", "target_issue_status": "done", "idempotency_key": "finish-retry",
	})
	assertDomainError(t, conflict, "IDEMPOTENCY_CONFLICT", false)
	var finishOutput struct {
		Attempt struct {
			Status        string   `json:"status"`
			ResultSummary *string  `json:"result_summary"`
			Verification  []string `json:"verification"`
		} `json:"attempt"`
		Issue struct {
			Status string `json:"status"`
		} `json:"issue"`
		LatestEventID int64    `json:"latest_event_id"`
		Warnings      []string `json:"warnings"`
		Artifacts     []struct {
			ID        string         `json:"id"`
			IssueID   string         `json:"issue_id"`
			AttemptID *string        `json:"attempt_id"`
			Type      string         `json:"type"`
			URI       string         `json:"uri"`
			Title     *string        `json:"title"`
			Metadata  map[string]any `json:"metadata"`
			CreatedAt time.Time      `json:"created_at"`
		} `json:"artifacts"`
	}
	decodeStructured(t, finished, &finishOutput)
	if finished.IsError || finishOutput.Attempt.Status != "completed" || finishOutput.Issue.Status != "done" ||
		finishOutput.Attempt.ResultSummary == nil || *finishOutput.Attempt.ResultSummary != "implemented" ||
		!reflect.DeepEqual(finishOutput.Attempt.Verification, []string{"tests"}) || finishOutput.LatestEventID <= 0 ||
		finishOutput.Warnings == nil || len(finishOutput.Artifacts) != 2 ||
		finishOutput.Artifacts[0].ID == "" || finishOutput.Artifacts[0].IssueID != issue.ID ||
		finishOutput.Artifacts[0].AttemptID == nil || *finishOutput.Artifacts[0].AttemptID != output.Attempt.ID ||
		finishOutput.Artifacts[0].Title == nil || *finishOutput.Artifacts[0].Title != "service" ||
		finishOutput.Artifacts[0].Metadata["language"] != "go" {
		t.Fatalf("finish output = %#v", finishOutput)
	}
	emptyCreated := call(t, client, "create_issue", map[string]any{"type": "task", "title": "empty final artifacts", "status": "ready"})
	var emptyIssue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, emptyCreated, &emptyIssue)
	emptyClaim := call(t, client, "claim_issue", map[string]any{"issue_id": emptyIssue.ID})
	var emptyClaimOutput struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeStructured(t, emptyClaim, &emptyClaimOutput)
	emptyFinished := call(t, client, "finish_attempt", map[string]any{
		"attempt_id": emptyClaimOutput.Attempt.ID, "lease_token": emptyClaimOutput.LeaseToken,
		"outcome": "failed", "result_summary": "no artifacts", "failure_reason_code": "other",
	})
	var emptyFinishOutput struct {
		Artifacts []json.RawMessage `json:"artifacts"`
	}
	decodeStructured(t, emptyFinished, &emptyFinishOutput)
	if emptyFinished.IsError || emptyFinishOutput.Artifacts == nil || len(emptyFinishOutput.Artifacts) != 0 {
		t.Fatalf("empty finish artifacts = %#v", emptyFinishOutput)
	}
}

func TestRelationToolsExposeDerivedBlockersAndArchivedEndpointErrors(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	client, stop := newClient(t, composeServices(t, db, source))
	defer func() {
		stop()
		if err := db.Close(ctx); err != nil {
			t.Error(err)
		}

	}()

	type issue struct {
		ID        string `json:"id"`
		DisplayID string `json:"display_id"`
		Version   int64  `json:"version"`
	}
	create := func(title string) issue {
		result := call(t, client, "create_issue", map[string]any{
			"type": "task", "title": title, "status": "ready",
		})
		var created issue
		decodeStructured(t, result, &created)
		if result.IsError {
			t.Fatalf("create %s = %#v", title, result)
		}
		return created
	}
	target, blocker := create("Target"), create("Blocker")
	add := call(t, client, "manage_issue_relation", map[string]any{
		"action": "add", "source_issue_id": blocker.ID, "target_issue_id": target.ID, "relation_type": "blocks",
	})
	var relation struct {
		Relation struct {
			ID string `json:"id"`
		} `json:"relation"`
		AffectedIssues []struct {
			ID                     string `json:"id"`
			UnresolvedBlockerCount int64  `json:"unresolved_blocker_count"`
			IsBlocked              bool   `json:"is_blocked"`
			IsClaimable            bool   `json:"is_claimable"`
		} `json:"affected_issues"`
		Changed bool `json:"changed"`
	}
	decodeStructured(t, add, &relation)
	if add.IsError || !relation.Changed || relation.Relation.ID == "" ||
		len(relation.AffectedIssues) != 2 ||
		relation.AffectedIssues[1].ID != target.ID ||
		relation.AffectedIssues[1].UnresolvedBlockerCount != 1 ||
		!relation.AffectedIssues[1].IsBlocked || relation.AffectedIssues[1].IsClaimable {
		t.Fatalf("add blocker output = %#v", relation)
	}

	repeat := call(t, client, "manage_issue_relation", map[string]any{
		"action": "add", "source_issue_id": blocker.DisplayID, "target_issue_id": target.DisplayID, "relation_type": "blocks",
	})
	var repeated struct {
		Relation struct {
			ID string `json:"id"`
		} `json:"relation"`
		Changed bool `json:"changed"`
	}
	decodeStructured(t, repeat, &repeated)
	if repeat.IsError || repeated.Changed || repeated.Relation.ID != relation.Relation.ID {
		t.Fatalf("repeated add output = %#v", repeated)
	}

	// "done" is reachable only through claim_issue/finish_attempt now
	// (docs/02 §17.1); update_issue no longer accepts it as a direct patch
	// target.
	claimedBlocker := call(t, client, "claim_issue", map[string]any{"issue_id": blocker.ID, "lease_seconds": 60})
	var blockerClaim struct {
		Attempt struct {
			ID string `json:"id"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeStructured(t, claimedBlocker, &blockerClaim)
	if claimedBlocker.IsError {
		t.Fatalf("claim blocker = %#v", claimedBlocker)
	}
	done := call(t, client, "finish_attempt", map[string]any{
		"attempt_id": blockerClaim.Attempt.ID, "lease_token": blockerClaim.LeaseToken,
		"outcome": "completed", "result_summary": "done", "target_issue_status": "done",
	})
	if done.IsError {
		t.Fatalf("complete blocker = %#v", done)
	}
	listed := call(t, client, "list_issues", map[string]any{"is_claimable": true})
	var page struct {
		Items []struct {
			ID                     string `json:"id"`
			UnresolvedBlockerCount int64  `json:"unresolved_blocker_count"`
			IsBlocked              bool   `json:"is_blocked"`
			IsClaimable            bool   `json:"is_claimable"`
		} `json:"items"`
	}
	decodeStructured(t, listed, &page)
	foundTarget := false
	for _, item := range page.Items {
		if item.ID == target.ID {
			foundTarget = item.UnresolvedBlockerCount == 0 && !item.IsBlocked && item.IsClaimable
		}
	}
	if listed.IsError || !foundTarget {
		t.Fatalf("claimable target after blocker completion = %#v", page)
	}

	archivedTarget := call(t, client, "archive_issue", map[string]any{
		"issue_id": target.ID, "expected_version": target.Version,
	})
	if archivedTarget.IsError {
		t.Fatalf("archive target = %#v", archivedTarget)
	}
	archivedTargetAdd := call(t, client, "manage_issue_relation", map[string]any{
		"action": "add", "source_issue_id": blocker.ID, "target_issue_id": target.ID, "relation_type": "related_to",
	})
	assertDomainError(t, archivedTargetAdd, "ISSUE_ARCHIVED", false)

	secondTarget, secondSource := create("Second target"), create("Second source")
	if result := call(t, client, "manage_issue_relation", map[string]any{
		"action": "add", "source_issue_id": secondSource.ID, "target_issue_id": secondTarget.ID, "relation_type": "blocks",
	}); result.IsError {
		t.Fatalf("prepare source archive relation = %#v", result)
	}
	archivedSource := call(t, client, "archive_issue", map[string]any{
		"issue_id": secondSource.ID, "expected_version": secondSource.Version,
	})
	if archivedSource.IsError {
		t.Fatalf("archive source = %#v", archivedSource)
	}
	archivedSourceRemove := call(t, client, "manage_issue_relation", map[string]any{
		"action": "remove", "source_issue_id": secondSource.ID, "target_issue_id": secondTarget.ID, "relation_type": "blocks",
	})
	assertDomainError(t, archivedSourceRemove, "ISSUE_ARCHIVED", false)

	missing := call(t, client, "manage_issue_relation", map[string]any{
		"action": "remove", "source_issue_id": blocker.ID, "target_issue_id": secondTarget.ID, "relation_type": "duplicates",
	})
	var missingOutput struct {
		Changed bool `json:"changed"`
	}
	decodeStructured(t, missing, &missingOutput)
	if missing.IsError || missingOutput.Changed {
		t.Fatalf("missing remove output = %#v", missingOutput)
	}
}

func TestIssuePlanToolsValidateAndApply(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "plan.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()
	seed := call(t, client, "create_issue", map[string]any{
		"type": "task", "title": "Seed plan label", "labels": []string{"Plan Existing"}, "create_missing_labels": true,
	})
	if seed.IsError {
		t.Fatalf("seed label = %#v", seed)
	}
	plan := map[string]any{
		"issues": []any{
			map[string]any{"ref": "epic", "type": "epic", "title": "Plan epic"},
			map[string]any{"ref": "task", "type": "task", "title": "Plan task", "parent_ref": "epic", "labels": []string{"Plan Existing"}},
		},
		"relations": []any{map[string]any{"source_ref": "epic", "target_ref": "task", "type": "blocks"}},
		"decisions": []any{map[string]any{"issue_ref": "task", "title": "Choice", "summary": "short", "content": "long"}},
	}
	validation := call(t, client, "validate_issue_plan", plan)
	defaultValidation := validation
	var checked struct {
		Valid                bool             `json:"valid"`
		Errors               []map[string]any `json:"errors"`
		Warnings             []string         `json:"warnings"`
		PlanFingerprint      string           `json:"plan_fingerprint"`
		NormalizationChanged bool             `json:"normalization_changed"`
		NormalizedPlan       map[string]any   `json:"normalized_plan"`
	}
	decodeStructured(t, validation, &checked)
	if validation.IsError || !checked.Valid || checked.Errors == nil || checked.Warnings == nil || len(checked.PlanFingerprint) != 64 || !checked.NormalizationChanged || checked.NormalizedPlan != nil {
		t.Fatalf("default validation = %#v, output = %#v", validation, checked)
	}
	plan["include_normalized_plan"] = true
	validation = call(t, client, "validate_issue_plan", plan)
	var detailed struct {
		Valid                bool           `json:"valid"`
		PlanFingerprint      string         `json:"plan_fingerprint"`
		NormalizationChanged bool           `json:"normalization_changed"`
		NormalizedPlan       map[string]any `json:"normalized_plan"`
	}
	decodeStructured(t, validation, &detailed)
	if detailed.PlanFingerprint != checked.PlanFingerprint || !detailed.NormalizationChanged {
		t.Fatalf("detailed validation metadata = %#v, want fingerprint %q", detailed, checked.PlanFingerprint)
	}
	normalizedIssues, ok := detailed.NormalizedPlan["issues"].([]any)
	if validation.IsError || !checked.Valid || !ok || len(normalizedIssues) != 2 {
		t.Fatalf("validation = %#v, output = %#v", validation, detailed)
	}
	normalizedTask, ok := normalizedIssues[1].(map[string]any)
	if !ok || normalizedTask["status"] != "open" || !reflect.DeepEqual(normalizedTask["labels"], []any{"Plan Existing"}) {
		t.Fatalf("normalized task = %#v", normalizedIssues[1])
	}
	defaultBytes, err := json.Marshal(defaultValidation.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	detailedBytes, err := json.Marshal(validation.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if len(defaultBytes) >= len(detailedBytes) {
		t.Fatalf("default validation size = %d, opt-in size = %d", len(defaultBytes), len(detailedBytes))
	}
	normalizedValidation := call(t, client, "validate_issue_plan", detailed.NormalizedPlan)
	var normalizedCheck struct {
		Valid                bool   `json:"valid"`
		PlanFingerprint      string `json:"plan_fingerprint"`
		NormalizationChanged bool   `json:"normalization_changed"`
	}
	decodeStructured(t, normalizedValidation, &normalizedCheck)
	if normalizedValidation.IsError || !normalizedCheck.Valid || normalizedCheck.PlanFingerprint != checked.PlanFingerprint || normalizedCheck.NormalizationChanged {
		t.Fatalf("normalized validation = %#v, output = %#v", normalizedValidation, normalizedCheck)
	}
	detailed.NormalizedPlan["idempotency_key"] = "mcp-plan-key"
	applied := call(t, client, "apply_issue_plan", detailed.NormalizedPlan)
	var result struct {
		CreatedIssues []struct {
			Ref   string `json:"ref"`
			Issue struct {
				Labels []struct {
					Name string `json:"name"`
				} `json:"labels"`
			} `json:"issue"`
		} `json:"created_issues"`
		CreatedRelations []struct {
			Type string `json:"type"`
		} `json:"created_relations"`
		CreatedDecisions []struct {
			ID string `json:"id"`
		} `json:"created_decisions"`
		LatestEventID int64 `json:"latest_event_id"`
	}
	decodeStructured(t, applied, &result)
	if applied.IsError || len(result.CreatedIssues) != 2 || result.CreatedIssues[1].Ref != "task" ||
		len(result.CreatedIssues[1].Issue.Labels) != 1 || result.CreatedIssues[1].Issue.Labels[0].Name != "Plan Existing" ||
		len(result.CreatedRelations) != 1 || len(result.CreatedDecisions) != 1 || result.LatestEventID == 0 {
		t.Fatalf("apply = %#v, output = %#v", applied, result)
	}
	replay := call(t, client, "apply_issue_plan", detailed.NormalizedPlan)
	if replay.IsError {
		t.Fatalf("replay = %#v", replay)
	}
}

func TestGetWorkContextLifecycleAndContracts(t *testing.T) {
	ctx := context.Background()
	databasePath := filepath.Join(t.TempDir(), "work-context.db")
	db, source := openDatabase(t, databasePath)
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	workContextTool := toolNamed(t, tools.Tools, "get_work_context")
	assertRequired(t, workContextTool, "issue_id")

	data, err := json.Marshal(workContextTool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			Include struct {
				Type  string `json:"type"`
				Items struct {
					Enum []string `json:"enum"`
				} `json:"items"`
				MaxItems    int  `json:"maxItems"`
				UniqueItems bool `json:"uniqueItems"`
			} `json:"include"`
			Limits struct {
				Type                 string                     `json:"type"`
				Properties           map[string]json.RawMessage `json:"properties"`
				AdditionalProperties bool                       `json:"additionalProperties"`
			} `json:"limits"`
			DesiredResources struct {
				Type     string `json:"type"`
				MaxItems int    `json:"maxItems"`
			} `json:"desired_resources"`
		} `json:"properties"`
		Required             []string `json:"required"`
		AdditionalProperties bool     `json:"additionalProperties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	if schema.Properties.DesiredResources.Type != "array" || schema.Properties.DesiredResources.MaxItems != domain.MaxReservationResources {
		t.Fatalf("desired_resources schema = %+v, want array capped at %d (matching reserve_resources' resources bound)", schema.Properties.DesiredResources, domain.MaxReservationResources)
	}
	if !contains(schema.Required, "issue_id") {
		t.Fatalf("get_work_context required fields = %v, want issue_id", schema.Required)
	}
	if schema.AdditionalProperties != false {
		t.Fatalf("get_work_context top-level additionalProperties = %v, want false", schema.AdditionalProperties)
	}
	if schema.Properties.Include.Type != "array" || schema.Properties.Include.MaxItems != 12 || !schema.Properties.Include.UniqueItems {
		t.Fatalf("include schema = %+v", schema.Properties.Include)
	}
	if len(schema.Properties.Include.Items.Enum) != 12 {
		t.Fatalf("include enum values = %v", schema.Properties.Include.Items.Enum)
	}
	if !contains(schema.Properties.Include.Items.Enum, "related_issue_summaries") || !contains(schema.Properties.Include.Items.Enum, "changes_since_previous_attempt") ||
		!contains(schema.Properties.Include.Items.Enum, "resource_reservations") || !contains(schema.Properties.Include.Items.Enum, "reservation_conflicts") {
		t.Fatalf("include enum values = %v", schema.Properties.Include.Items.Enum)
	}
	if schema.Properties.Limits.Type != "object" || schema.Properties.Limits.AdditionalProperties != false {
		t.Fatalf("limits schema = %+v", schema.Properties.Limits)
	}
	if len(schema.Properties.Limits.Properties) != 9 {
		t.Fatalf("limits properties count = %d, want 9", len(schema.Properties.Limits.Properties))
	}
	if _, ok := schema.Properties.Limits.Properties["recent_comments"]; !ok {
		t.Fatal("limits schema missing recent_comments")
	}
	var recentCommentsLimit struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal(schema.Properties.Limits.Properties["recent_comments"], &recentCommentsLimit); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recentCommentsLimit.Description, "include contains recent_comments") {
		t.Fatalf("recent_comments limit description = %q", recentCommentsLimit.Description)
	}
	if _, ok := schema.Properties.Limits.Properties["parent_epic"]; ok {
		t.Fatal("limits schema unexpectedly allowed parent_epic")
	}

	createdParent := call(t, client, "create_issue", map[string]any{"type": "epic", "title": "Parent epic", "status": "open", "priority": "medium"})
	var parent struct {
		ID        string `json:"id"`
		DisplayID string `json:"display_id"`
	}
	decodeStructured(t, createdParent, &parent)
	if createdParent.IsError {
		t.Fatalf("create parent = %#v", createdParent)
	}

	created := call(t, client, "create_issue", map[string]any{
		"type": "task", "title": "Work context", "status": "ready", "priority": "medium", "parent_issue_id": parent.DisplayID,
	})
	var issue struct {
		ID        string `json:"id"`
		DisplayID string `json:"display_id"`
	}
	decodeStructured(t, created, &issue)
	if created.IsError {
		t.Fatalf("create_issue = %#v", created)
	}
	related := call(t, client, "manage_issue_relation", map[string]any{
		"action": "add", "source_issue_id": parent.DisplayID, "target_issue_id": issue.DisplayID, "relation_type": "related_to",
	})
	if related.IsError {
		t.Fatalf("relate parent = %#v", related)
	}

	if _, err := client.CallTool(context.Background(), &sdkmcp.CallToolParams{Name: "add_comment", Arguments: map[string]any{"issue_id": issue.DisplayID, "content": "first"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CallTool(context.Background(), &sdkmcp.CallToolParams{Name: "add_comment", Arguments: map[string]any{"issue_id": issue.DisplayID, "content": "second"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CallTool(context.Background(), &sdkmcp.CallToolParams{Name: "record_decision", Arguments: map[string]any{"issue_id": issue.DisplayID, "title": "Decision", "summary": "Reason", "content": "Detail"}}); err != nil {
		t.Fatal(err)
	}
	claimed := call(t, client, "claim_issue", map[string]any{"issue_id": issue.DisplayID})
	if claimed.IsError {
		t.Fatalf("claim_issue = %#v", claimed)
	}

	defaultResult := call(t, client, "get_work_context", map[string]any{"issue_id": issue.DisplayID})
	var defaultOutput map[string]any
	decodeStructured(t, defaultResult, &defaultOutput)
	if defaultResult.IsError {
		t.Fatalf("default work context = %#v", defaultResult)
	}
	issueOutput, ok := defaultOutput["issue"].(map[string]any)
	if !ok || issueOutput["display_id"] != issue.DisplayID {
		t.Fatalf("default issue output = %#v", defaultOutput["issue"])
	}
	blockers, ok := defaultOutput["blockers"].([]any)
	if !ok || blockers == nil || len(blockers) != 0 {
		t.Fatalf("default blockers = %#v", defaultOutput["blockers"])
	}
	if defaultOutput["recent_comments"] == nil {
		t.Fatalf("default recent_comments missing = %#v", defaultOutput)
	}
	if recentComments, ok := defaultOutput["recent_comments"].([]any); !ok || recentComments == nil || len(recentComments) != 0 {
		t.Fatalf("default recent_comments = %#v", defaultOutput["recent_comments"])
	}
	if defaultOutput["truncated_sections"] == nil {
		t.Fatalf("default truncated_sections missing = %#v", defaultOutput)
	}
	if truncatedSections, ok := defaultOutput["truncated_sections"].([]any); !ok || truncationSectionList(truncatedSections) != 0 {
		t.Fatalf("default truncated_sections = %#v", defaultOutput["truncated_sections"])
	}

	requestedResult := call(t, client, "get_work_context", map[string]any{
		"issue_id": issue.DisplayID,
		"include":  []string{"parent_epic", "related_issue_summaries", "recent_comments", "decision_content", "attempt_history"},
		"limits":   map[string]any{"recent_comments": 1, "attempt_history": 1},
	})
	var requestedOutput map[string]any
	decodeStructured(t, requestedResult, &requestedOutput)
	if requestedResult.IsError {
		t.Fatalf("requested work context = %#v", requestedResult)
	}
	recentComments, ok := requestedOutput["recent_comments"].([]any)
	if !ok || len(recentComments) != 1 {
		t.Fatalf("requested recent_comments = %#v", requestedOutput["recent_comments"])
	}
	if _, exists := requestedOutput["decision_content"]; exists {
		t.Fatalf("requested work context duplicated decision_content: %#v", requestedOutput["decision_content"])
	}
	decisions, ok := requestedOutput["decisions"].([]any)
	if !ok || len(decisions) != 1 || decisions[0].(map[string]any)["content"] != "Detail" {
		t.Fatalf("enriched decisions = %#v", requestedOutput["decisions"])
	}
	parentEpic, ok := requestedOutput["parent_epic"].(map[string]any)
	if !ok || parentEpic["id"] != parent.ID {
		t.Fatalf("parent_epic = %#v", requestedOutput["parent_epic"])
	}
	relatedIssues, ok := requestedOutput["related_issue_summaries"].([]any)
	if !ok {
		t.Fatalf("related_issue_summaries = %#v", requestedOutput["related_issue_summaries"])
	}
	for _, relatedIssue := range relatedIssues {
		if relatedIssue.(map[string]any)["id"] == parent.ID {
			t.Fatalf("parent duplicated in related_issue_summaries: %#v", relatedIssues)
		}
	}
	attemptHistory, ok := requestedOutput["attempt_history"].([]any)
	if !ok || len(attemptHistory) != 1 {
		t.Fatalf("requested attempt_history = %#v", requestedOutput["attempt_history"])
	}
	if requestedOutput["truncated"] != true {
		t.Fatalf("requested truncated = %#v", requestedOutput["truncated"])
	}
	truncatedSections, ok := requestedOutput["truncated_sections"].([]any)
	if !ok || truncationSectionList(truncatedSections) != 1 || !containsString(truncatedSections, "recent_comments") {
		t.Fatalf("requested truncated_sections = %#v", requestedOutput["truncated_sections"])
	}
	outputBytes, err := json.Marshal(requestedOutput)
	if err != nil {
		t.Fatal(err)
	}
	serialized := string(outputBytes)
	if strings.Contains(serialized, "lease_token") || strings.Contains(serialized, "token_hash") {
		t.Fatalf("serialized work context unexpectedly exposed lease secrets: %s", serialized)
	}

	invalidLimit := call(t, client, "get_work_context", map[string]any{
		"issue_id": issue.DisplayID,
		"include":  []string{"relations"},
		"limits":   map[string]any{"recent_comments": 1},
	})
	assertDomainError(t, invalidLimit, "INVALID_ARGUMENT", false)

	options := composeServices(t, db, source)
	services := servicesFromOptions(t, options)
	services.WorkContextService = nil
	options.ProjectRouter = projectrouting.NewStaticProjectRouter(projectID, "", services)
	if _, err := mcpadapter.NewServer(options); err == nil {
		t.Fatal("NewServer() accepted nil work context service")
	}
	options = composeServices(t, db, source)
	services = servicesFromOptions(t, options)
	services.SearchService = nil
	options.ProjectRouter = projectrouting.NewStaticProjectRouter(projectID, "", services)
	if _, err := mcpadapter.NewServer(options); err == nil {
		t.Fatal("NewServer() accepted nil search service")
	}
}

// TestGetWorkContextReservationSections is ISSUE-181's MCP-layer wiring
// check for resource_reservations/reservation_conflicts: verifies the DTO
// conversion (dto.go) correctly serializes real reservation/conflict data
// end-to-end through the actual tool call, on top of the domain/repository
// coverage in internal/domain and internal/adapters/sqlite.
func TestGetWorkContextReservationSections(t *testing.T) {
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "work-context-reservations.db"))
	defer db.Close(context.Background())
	options := composeServices(t, db, source)
	client, stop := newClient(t, options)
	defer stop()

	target := call(t, client, "create_issue", map[string]any{"type": "task", "title": "reservation context target", "status": "ready"})
	var targetIssue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, target, &targetIssue)

	other := call(t, client, "create_issue", map[string]any{"type": "task", "title": "reservation context other", "status": "ready"})
	var otherIssue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, other, &otherIssue)

	otherClaim := call(t, client, "claim_issue", map[string]any{
		"issue_id": otherIssue.ID,
		"resources": []map[string]any{
			{"kind": "file", "path": "shared.go"},
		},
	})
	var otherClaimResult struct {
		LeaseToken string `json:"lease_token"`
		Attempt    struct {
			ID string `json:"id"`
		} `json:"attempt"`
	}
	decodeStructured(t, otherClaim, &otherClaimResult)

	targetClaim := call(t, client, "claim_issue", map[string]any{
		"issue_id": targetIssue.ID,
		"resources": []map[string]any{
			{"kind": "file", "path": "own.go"},
		},
	})
	var targetClaimResult struct {
		LeaseToken string `json:"lease_token"`
	}
	decodeStructured(t, targetClaim, &targetClaimResult)

	// Default context: counts and warnings populated, full rows absent.
	defaultContext := call(t, client, "get_work_context", map[string]any{
		"issue_id":          targetIssue.ID,
		"desired_resources": []map[string]any{{"kind": "file", "path": "shared.go"}},
	})
	var defaultResult struct {
		ActiveReservationCount int64    `json:"active_reservation_count"`
		ConflictCount          int64    `json:"conflict_count"`
		ResourceReservations   []any    `json:"resource_reservations"`
		ReservationConflicts   []any    `json:"reservation_conflicts"`
		Warnings               []string `json:"warnings"`
	}
	decodeStructured(t, defaultContext, &defaultResult)
	if defaultResult.ActiveReservationCount != 1 {
		t.Fatalf("active_reservation_count = %d, want 1", defaultResult.ActiveReservationCount)
	}
	if defaultResult.ConflictCount != 1 {
		t.Fatalf("conflict_count = %d, want 1", defaultResult.ConflictCount)
	}
	if len(defaultResult.ResourceReservations) != 0 || len(defaultResult.ReservationConflicts) != 0 {
		t.Fatalf("default context full rows should be empty: reservations=%v conflicts=%v", defaultResult.ResourceReservations, defaultResult.ReservationConflicts)
	}
	if !contains(defaultResult.Warnings, "ACTIVE_RESERVATIONS_HELD") || !contains(defaultResult.Warnings, "RESERVATION_CONFLICTS_DETECTED") {
		t.Fatalf("warnings = %v, want both reservation warning codes", defaultResult.Warnings)
	}

	// Explicit include: full, secret-free rows.
	fullContext := call(t, client, "get_work_context", map[string]any{
		"issue_id":          targetIssue.ID,
		"include":           []string{"resource_reservations", "reservation_conflicts"},
		"desired_resources": []map[string]any{{"kind": "file", "path": "shared.go"}},
	})
	var fullResult struct {
		ResourceReservations []struct {
			DisplayValue string `json:"display_value"`
			Status       string `json:"status"`
		} `json:"resource_reservations"`
		ReservationConflicts []struct {
			DesiredDisplayValue string `json:"desired_display_value"`
			IssueDisplayID      string `json:"issue_display_id"`
			IssueTitle          string `json:"issue_title"`
			Existing            struct {
				DisplayValue string `json:"display_value"`
			} `json:"existing"`
		} `json:"reservation_conflicts"`
	}
	decodeStructured(t, fullContext, &fullResult)
	if len(fullResult.ResourceReservations) != 1 || fullResult.ResourceReservations[0].DisplayValue != "own.go" || fullResult.ResourceReservations[0].Status != "active" {
		t.Fatalf("resource_reservations = %+v, want one active own.go", fullResult.ResourceReservations)
	}
	if len(fullResult.ReservationConflicts) != 1 {
		t.Fatalf("reservation_conflicts = %+v, want one entry", fullResult.ReservationConflicts)
	}
	conflict := fullResult.ReservationConflicts[0]
	if conflict.DesiredDisplayValue != "shared.go" || conflict.Existing.DisplayValue != "shared.go" || conflict.IssueTitle != "reservation context other" {
		t.Fatalf("reservation conflict = %+v", conflict)
	}
	assertNoRawToken(t, "get_work_context", fullContext, otherClaimResult.LeaseToken)
	assertNoRawToken(t, "get_work_context", fullContext, targetClaimResult.LeaseToken)
}

type trackingLease struct {
	projectrouting.ProjectLease
	releaseCount *int
}

func (lease *trackingLease) Release() error {
	if lease.releaseCount != nil {
		*lease.releaseCount++
	}
	return lease.ProjectLease.Release()
}

type trackingRouter struct {
	lease            projectrouting.ProjectLease
	err              error
	acquireCount     int
	openProjectCount int
	lastAcquireRef   *string
}

func (router *trackingRouter) Acquire(_ context.Context, explicitRef *string) (projectrouting.ProjectLease, error) {
	router.acquireCount++
	router.lastAcquireRef = explicitRef
	return router.lease, router.err
}

func (router *trackingRouter) OpenProject(context.Context, string) (projectrouting.ProjectLease, error) {
	router.openProjectCount++
	return router.lease, router.err
}

// advanceReviewedIssueForTest applies the state change a real implementation
// edit produces -- a version bump plus one ordinary issue event -- so a later
// review request freezes a genuinely new target instead of inventing one.
func advanceReviewedIssueForTest(t *testing.T, db *sqlite.DB, issueID string, now time.Time) (int64, int64) {
	t.Helper()
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		if _, err := tx.ExecContext(ctx, `UPDATE issues SET version = version + 1, updated_at = ? WHERE id = ?`,
			sqlite.FormatStorageTime(now), issueID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO issue_events(issue_id, event_type, session_id, attempt_id, payload, created_at)
			VALUES (?, 'issue_updated', NULL, NULL, '{}', ?)`, issueID, sqlite.FormatStorageTime(now))
		return err
	}); err != nil {
		t.Fatalf("advance reviewed issue: %v", err)
	}
	return currentReviewTargetPosition(t, db, issueID)
}

// currentReviewTargetPosition reads the issue's version and the unfiltered
// MAX(id) event position a client would freeze into a review target. Review
// targets are validated against the issue's real state when a request is
// created (ISSUE-188), so tests can no longer invent target coordinates.
func currentReviewTargetPosition(t *testing.T, db *sqlite.DB, issueID string) (int64, int64) {
	t.Helper()
	var version, latestEventID int64
	if err := db.Read(context.Background(), func(ctx context.Context, query sqlite.Queryer) error {
		if err := query.QueryRowContext(ctx, `SELECT version FROM issues WHERE id = ?`, issueID).Scan(&version); err != nil {
			return err
		}
		return query.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM issue_events`).Scan(&latestEventID)
	}); err != nil {
		t.Fatalf("read review target position: %v", err)
	}
	return version, latestEventID
}

func openDatabase(t *testing.T, path string) (*sqlite.DB, *clock.FakeClock) {
	t.Helper()
	db, err := sqlite.Open(context.Background(), path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	source := clock.NewFakeClock(time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC))
	if _, err := migrations.Migrate(context.Background(), db, source); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(context.Background(), func(ctx context.Context, tx sqlite.Executor) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id, instructions, next_issue_number, created_at, updated_at)
			VALUES (?, ?, 1, ?, ?)`, projectID, "Use focused changes.", source.Now().Format(time.RFC3339Nano), source.Now().Format(time.RFC3339Nano))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return db, source
}

func reopenDatabase(t *testing.T, path string, source *clock.FakeClock) (*sqlite.DB, *clock.FakeClock) {
	t.Helper()
	db, err := sqlite.Open(context.Background(), path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Migrate(context.Background(), db, source); err != nil {
		t.Fatal(err)
	}
	return db, source
}

func servicesFromOptions(t *testing.T, options mcpadapter.Options) application.Bundle {
	t.Helper()
	lease, err := options.ProjectRouter.Acquire(context.Background(), nil)
	if err != nil {
		t.Fatalf("acquire project lease: %v", err)
	}
	services := lease.Services()
	if err := lease.Release(); err != nil {
		t.Fatalf("release project lease: %v", err)
	}
	return services
}

func composeServices(t *testing.T, db *sqlite.DB, source *clock.FakeClock) mcpadapter.Options {
	t.Helper()
	issueRepository, err := sqlite.NewIssueRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	projectRepository, err := sqlite.NewProjectRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	relationRepository, err := sqlite.NewRelationRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	graphRepository, err := sqlite.NewGraphRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	planningRepository, err := sqlite.NewPlanningRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	commentRepository, err := sqlite.NewCommentRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	decisionRepository, err := sqlite.NewDecisionRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	activityRepository, err := sqlite.NewActivityRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	searchRepository, err := sqlite.NewSearchRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	reviewRepository, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	attemptRepository, err := sqlite.NewAttemptRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	reservationRepository, err := sqlite.NewReservationRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	workContextRepository, err := sqlite.NewWorkContextRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	workflowPolicyRepository, err := sqlite.NewWorkflowPolicyRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	generator, err := ids.NewGenerator(source, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	workflowPolicies, err := application.NewWorkflowPolicyService(workflowPolicyRepository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	issues, err := application.NewIssueService(issueRepository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	projects, err := application.NewProjectService(projectRepository, generator)
	if err != nil {
		t.Fatal(err)
	}
	relations, err := application.NewRelationService(relationRepository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	graphs, err := application.NewGraphService(graphRepository, source)
	if err != nil {
		t.Fatal(err)
	}
	plans, err := application.NewPlanningService(planningRepository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	comments, err := application.NewCommentService(commentRepository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	decisions, err := application.NewDecisionService(decisionRepository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	activities, err := application.NewActivityService(activityRepository)
	if err != nil {
		t.Fatal(err)
	}
	searches, err := application.NewSearchService(searchRepository)
	if err != nil {
		t.Fatal(err)
	}
	reviews, err := application.NewReviewService(reviewRepository, issueRepository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	attempts, err := application.NewAttemptService(attemptRepository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	reservations, err := application.NewReservationService(reservationRepository)
	if err != nil {
		t.Fatal(err)
	}
	workContexts, err := application.NewWorkContextService(workContextRepository, source)
	if err != nil {
		t.Fatal(err)
	}
	sessionRepository, err := sqlite.NewAgentSessionRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := application.NewAgentSessionService(sessionRepository, source, generator)
	if err != nil {
		t.Fatal(err)
	}
	services := application.Bundle{
		IssueService:       issues,
		ProjectService:     projects,
		RelationService:    relations,
		GraphService:       graphs,
		PlanningService:    plans,
		CommentService:     comments,
		DecisionService:    decisions,
		ActivityService:    activities,
		SearchService:      searches,
		ReviewService:      reviews,
		AttemptService:     attempts,
		ReservationService: reservations,
		SessionService:     sessions,
		WorkContextService: workContexts,

		WorkflowPolicyService: workflowPolicies,
	}
	return mcpadapter.Options{
		ProjectRouter:   projectrouting.NewStaticProjectRouter(projectID, "", services),
		ServerName:      "test-server",
		ServerVersion:   "test-version",
		ConfigVersion:   1,
		ExportDirectory: t.TempDir(),
	}
}

func newClient(t *testing.T, options mcpadapter.Options) (*sdkmcp.ClientSession, func()) {
	t.Helper()
	server, err := mcpadapter.NewServer(options)
	if err != nil {
		t.Fatal(err)
	}
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx, serverTransport) }()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client", Version: "test"}, nil)
	session, err := client.Connect(context.Background(), clientTransport, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	var once bool
	return session, func() {
		if once {
			return
		}
		once = true
		_ = session.Close()
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("server.Run() error = %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	}
}

func call(t *testing.T, client *sdkmcp.ClientSession, name string, arguments map[string]any) *sdkmcp.CallToolResult {
	t.Helper()
	result, err := client.CallTool(context.Background(), &sdkmcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		t.Fatalf("%s protocol error: %v", name, err)
	}
	return result
}

func decodeStructured(t *testing.T, result *sdkmcp.CallToolResult, destination any) {
	t.Helper()
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, destination); err != nil {
		t.Fatalf("decode structured content %s: %v", data, err)
	}
}

func assertDomainError(t *testing.T, result *sdkmcp.CallToolResult, code string, retryable bool) {
	t.Helper()
	var output struct {
		Code      string            `json:"code"`
		Message   string            `json:"message"`
		Details   []json.RawMessage `json:"details"`
		Retryable bool              `json:"retryable"`
	}
	decodeStructured(t, result, &output)
	if !result.IsError || output.Code != code || output.Message == "" || output.Details == nil || output.Retryable != retryable {
		t.Fatalf("error result = %#v, output = %#v", result, output)
	}
}

func assertRequired(t *testing.T, tool *sdkmcp.Tool, fields ...string) {
	t.Helper()
	data, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}

	var schema struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	for _, field := range fields {
		if !contains(schema.Required, field) {
			t.Fatalf("%s required fields %v do not contain %q", tool.Name, schema.Required, field)
		}
	}
}

func assertUpdateLabelsSchema(t *testing.T, tool *sdkmcp.Tool) {
	t.Helper()
	data, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}

	var schema struct {
		Properties struct {
			Changes struct {
				Properties struct {
					Labels struct {
						Type  string   `json:"type"`
						Types []string `json:"types"`
					} `json:"labels"`
				} `json:"properties"`
			} `json:"changes"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	if schema.Properties.Changes.Properties.Labels.Type != "array" {
		t.Fatalf("update_issue changes.labels type = %q, want array", schema.Properties.Changes.Properties.Labels.Type)
	}
	if contains(schema.Properties.Changes.Properties.Labels.Types, "null") {
		t.Fatal("update_issue changes.labels schema must not permit null")
	}
}

func assertIntegerPropertyBounds(t *testing.T, tool *sdkmcp.Tool, field string, minimum, maximum float64) {
	t.Helper()
	data, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	propertyRaw, ok := schema.Properties[field]
	if !ok {
		t.Fatalf("%s missing %s property", tool.Name, field)
	}
	var property struct {
		Type    string   `json:"type"`
		Minimum *float64 `json:"minimum"`
		Maximum *float64 `json:"maximum"`
	}
	if err := json.Unmarshal(propertyRaw, &property); err != nil {
		t.Fatal(err)
	}
	if property.Type != "integer" || property.Minimum == nil || property.Maximum == nil ||
		*property.Minimum != minimum || *property.Maximum != maximum {
		t.Fatalf("%s %s schema = %#v", tool.Name, field, property)
	}
}

func assertStringPropertyEnum(t *testing.T, tool *sdkmcp.Tool, field string, values ...string) {
	t.Helper()
	data, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	propertyRaw, ok := schema.Properties[field]
	if !ok {
		t.Fatalf("%s missing %s property", tool.Name, field)
	}
	var property struct {
		Type string   `json:"type"`
		Enum []string `json:"enum"`
	}
	if err := json.Unmarshal(propertyRaw, &property); err != nil {
		t.Fatal(err)
	}
	if property.Type != "string" || !reflect.DeepEqual(property.Enum, values) {
		t.Fatalf("%s %s schema = %#v, want string enum %v", tool.Name, field, property, values)
	}
}

func assertNullableStringPropertyEnum(t *testing.T, tool *sdkmcp.Tool, field string, values ...string) {
	t.Helper()
	data, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	propertyRaw, ok := schema.Properties[field]
	if !ok {
		t.Fatalf("%s missing %s property", tool.Name, field)
	}
	var property struct {
		Type []string `json:"type"`
		Enum []any    `json:"enum"`
	}
	if err := json.Unmarshal(propertyRaw, &property); err != nil {
		t.Fatal(err)
	}
	wantEnum := make([]any, 0, len(values)+1)
	for _, value := range values {
		wantEnum = append(wantEnum, value)
	}
	wantEnum = append(wantEnum, nil)
	if !reflect.DeepEqual(property.Type, []string{"string", "null"}) || !reflect.DeepEqual(property.Enum, wantEnum) {
		t.Fatalf("%s %s schema = %#v, want nullable string enum %v", tool.Name, field, property, wantEnum)
	}
}

func assertIssueIdentifierProperty(t *testing.T, tool *sdkmcp.Tool, field string) {
	t.Helper()
	data, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	propertyRaw, ok := schema.Properties[field]
	if !ok {
		t.Fatalf("%s missing %s property", tool.Name, field)
	}
	var property struct {
		Pattern     string `json:"pattern"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(propertyRaw, &property); err != nil {
		t.Fatal(err)
	}
	if property.Pattern == "" || !strings.Contains(property.Description, "ULID") || !strings.Contains(property.Description, "ISSUE-N") {
		t.Fatalf("%s %s schema = %#v", tool.Name, field, property)
	}
}

func assertPropertyPresent(t *testing.T, tool *sdkmcp.Tool, field string) {
	t.Helper()
	data, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	if _, ok := schema.Properties[field]; !ok {
		t.Fatalf("%s missing %s property", tool.Name, field)
	}
}

func assertPropertyAbsent(t *testing.T, tool *sdkmcp.Tool, field string) {
	t.Helper()
	data, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	if _, ok := schema.Properties[field]; ok {
		t.Fatalf("%s unexpectedly exposes %s", tool.Name, field)
	}
}

func toolNamed(t *testing.T, tools []*sdkmcp.Tool, name string) *sdkmcp.Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("missing tool %q", name)
	return nil
}

func truncationSectionList(values []any) int {
	return len(values)
}

func containsString(values []any, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// TestProjectOutputAdvertisedContractIsDerived verifies that the MCP server
// advertises vocabularies and limits derived from domain slices, not copied.
func TestProjectOutputAdvertisedContractIsDerived(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	// Call get_project to retrieve the advertised contract
	result, err := client.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "get_project",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("get_project failed: %v", err)
	}

	var projectOutput struct {
		SupportedIssueTypes    []string `json:"supported_issue_types"`
		SupportedStatuses      []string `json:"supported_statuses"`
		SupportedRelationTypes []string `json:"supported_relation_types"`
		SupportedPriorities    []string `json:"supported_priorities"`
		Limits                 struct {
			DefaultIssueListLimit int `json:"default_issue_list_limit"`
			DefaultLabelListLimit int `json:"default_label_list_limit"`
			MaxCollectionLimit    int `json:"max_collection_limit"`
		} `json:"limits"`
	}

	decodeStructured(t, result, &projectOutput)

	// Verify supported_issue_types matches domain.IssueTypeNames()
	expectedIssueTypes := domain.IssueTypeNames()
	if !reflect.DeepEqual(projectOutput.SupportedIssueTypes, expectedIssueTypes) {
		t.Errorf("supported_issue_types = %v, want %v (from domain.IssueTypeNames())", projectOutput.SupportedIssueTypes, expectedIssueTypes)
	}

	// Verify supported_statuses matches domain.StatusNames()
	expectedStatuses := domain.StatusNames()
	if !reflect.DeepEqual(projectOutput.SupportedStatuses, expectedStatuses) {
		t.Errorf("supported_statuses = %v, want %v (from domain.StatusNames())", projectOutput.SupportedStatuses, expectedStatuses)
	}

	// Verify supported_relation_types matches domain.RelationTypeNames()
	expectedRelationTypes := domain.RelationTypeNames()
	if !reflect.DeepEqual(projectOutput.SupportedRelationTypes, expectedRelationTypes) {
		t.Errorf("supported_relation_types = %v, want %v (from domain.RelationTypeNames())", projectOutput.SupportedRelationTypes, expectedRelationTypes)
	}

	// Verify supported_priorities matches domain.PriorityNames()
	expectedPriorities := domain.PriorityNames()
	if !reflect.DeepEqual(projectOutput.SupportedPriorities, expectedPriorities) {
		t.Errorf("supported_priorities = %v, want %v (from domain.PriorityNames())", projectOutput.SupportedPriorities, expectedPriorities)
	}

	// Verify each supported value round-trips through the domain parse functions
	for i, issueType := range projectOutput.SupportedIssueTypes {
		if _, err := domain.ParseType(issueType); err != nil {
			t.Errorf("supported_issue_types[%d] = %q does not round-trip through domain.ParseType: %v", i, issueType, err)
		}
	}

	for i, status := range projectOutput.SupportedStatuses {
		if _, err := domain.ParseStatus(status); err != nil {
			t.Errorf("supported_statuses[%d] = %q does not round-trip through domain.ParseStatus: %v", i, status, err)
		}
	}

	for i, relationType := range projectOutput.SupportedRelationTypes {
		if _, err := domain.ParseRelationType(relationType); err != nil {
			t.Errorf("supported_relation_types[%d] = %q does not round-trip through domain.ParseRelationType: %v", i, relationType, err)
		}
	}

	for i, priority := range projectOutput.SupportedPriorities {
		if _, err := domain.ParsePriority(priority); err != nil {
			t.Errorf("supported_priorities[%d] = %q does not round-trip through domain.ParsePriority: %v", i, priority, err)
		}
	}

	// Verify limits match domain constants
	if projectOutput.Limits.DefaultIssueListLimit != domain.DefaultIssueListLimit {
		t.Errorf("default_issue_list_limit = %d, want %d (from domain.DefaultIssueListLimit)", projectOutput.Limits.DefaultIssueListLimit, domain.DefaultIssueListLimit)
	}
	if projectOutput.Limits.DefaultLabelListLimit != domain.DefaultLabelListLimit {
		t.Errorf("default_label_list_limit = %d, want %d (from domain.DefaultLabelListLimit)", projectOutput.Limits.DefaultLabelListLimit, domain.DefaultLabelListLimit)
	}
	if projectOutput.Limits.MaxCollectionLimit != domain.MaxCollectionLimit {
		t.Errorf("max_collection_limit = %d, want %d (from domain.MaxCollectionLimit)", projectOutput.Limits.MaxCollectionLimit, domain.MaxCollectionLimit)
	}
}

// ISSUE-228: cancelling a claimed review request through the MCP surface must
// revoke the bound reviewer's authority. Before the fix, cancellation only
// cleared active_attempt_id, so the still-active review lease looked like an
// unbound optional review and could finish with review_outcome=approved,
// driving the reviewed issue to done after its review had been called off.
func TestCancelReviewRequestRevokesClaimedReviewerAuthority(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "review-cancel-authority.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	created := call(t, client, "create_issue", map[string]any{"type": "task", "title": "Cancelled review target", "status": "review"})
	var issue struct {
		ID string `json:"id"`
	}
	decodeStructured(t, created, &issue)
	if created.IsError || issue.ID == "" {
		t.Fatalf("create_issue = %#v", created)
	}

	reviewRepository, err := sqlite.NewReviewRepository(db)
	if err != nil {
		t.Fatalf("new review repository: %v", err)
	}
	targetVersion, targetEventID := currentReviewTargetPosition(t, db, issue.ID)
	createdReview, err := reviewRepository.CreateReviewRequest(ctx, ports.CreateReviewRequestCommand{
		Purposes:           []string{"implementation"},
		RequestID:          "01ARZ3NDEKTSV4RRFFQ69G5FB1",
		TargetID:           "01ARZ3NDEKTSV4RRFFQ69G5FB2",
		IssueID:            issue.ID,
		TargetIssueVersion: targetVersion,
		TargetEventID:      targetEventID,
		OccurredAt:         source.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("create review request: %v", err)
	}

	claimed := call(t, client, "claim_issue", map[string]any{"issue_id": issue.ID, "lease_seconds": 60})
	var claim struct {
		Attempt struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"attempt"`
		LeaseToken string `json:"lease_token"`
	}
	decodeStructured(t, claimed, &claim)
	if claimed.IsError || claim.Attempt.Kind != "review" || claim.LeaseToken == "" {
		t.Fatalf("claim_issue on a review issue = %#v", claimed)
	}

	bound := call(t, client, "get_review_request", map[string]any{"review_request_id": createdReview.Request.ID})
	var boundOutput struct {
		Status          string  `json:"status"`
		ActiveAttemptID *string `json:"active_attempt_id"`
		Version         int64   `json:"version"`
	}
	decodeStructured(t, bound, &boundOutput)
	if bound.IsError || boundOutput.Status != "claimed" || boundOutput.ActiveAttemptID == nil || *boundOutput.ActiveAttemptID != claim.Attempt.ID {
		t.Fatalf("claim_issue did not bind the review request: %#v", boundOutput)
	}

	cancelled := call(t, client, "cancel_review_request", map[string]any{
		"review_request_id": createdReview.Request.ID, "expected_version": boundOutput.Version,
	})
	var cancelledOutput struct {
		Status          string  `json:"status"`
		ActiveAttemptID *string `json:"active_attempt_id"`
	}
	decodeStructured(t, cancelled, &cancelledOutput)
	if cancelled.IsError || cancelledOutput.Status != "cancelled" || cancelledOutput.ActiveAttemptID != nil {
		t.Fatalf("cancel_review_request on a claimed request = %#v, output = %#v", cancelled, cancelledOutput)
	}

	approved := call(t, client, "finish_attempt", map[string]any{
		"attempt_id": claim.Attempt.ID, "lease_token": claim.LeaseToken, "outcome": "completed",
		"result_summary": "approving after my review was cancelled", "review_outcome": "approved",
	})
	if !approved.IsError {
		t.Fatalf("finish_attempt with review_outcome=approved after cancellation = %#v, want an error", approved)
	}
	renewed := call(t, client, "renew_attempt", map[string]any{
		"attempt_id": claim.Attempt.ID, "lease_token": claim.LeaseToken, "lease_seconds": 60,
	})
	if !renewed.IsError {
		t.Fatalf("renew_attempt after cancellation = %#v, want an error", renewed)
	}

	after := call(t, client, "get_issue", map[string]any{"issue_id": issue.ID})
	var afterOutput struct {
		Status string `json:"status"`
	}
	decodeStructured(t, after, &afterOutput)
	if after.IsError || afterOutput.Status != "review" {
		t.Fatalf("reviewed issue after a cancelled reviewer tried to approve = %#v", afterOutput)
	}
}

func TestOpenProjectByProjectIDTrackingRouterAndLeaseRelease(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "project.db"))
	defer db.Close(ctx)
	leaseDB, leaseSource := openDatabase(t, filepath.Join(t.TempDir(), "project-lease.db"))
	defer leaseDB.Close(ctx)
	leaseServices := servicesFromOptions(t, composeServices(t, leaseDB, leaseSource))

	releaseCount := 0
	lease := &trackingLease{ProjectLease: projectrouting.NewStaticLease(projectID, leaseServices), releaseCount: &releaseCount}
	router := &trackingRouter{lease: lease}
	options := composeServices(t, db, source)
	options.ProjectRouter = router
	client, stop := newClient(t, options)
	defer stop()

	beforeAcquires := router.acquireCount
	beforeOpens := router.openProjectCount
	beforeReleases := releaseCount

	result := call(t, client, "open_project", map[string]any{"project_id": projectID})
	if result.IsError {
		t.Fatalf("open_project(project_id) = %#v", result)
	}
	assertValidOpenProjectOutput(t, result)
	var out struct {
		ProjectRef string `json:"project_ref"`
		Project    struct {
			ID string `json:"id"`
		} `json:"project"`
	}
	decodeStructured(t, result, &out)
	if out.ProjectRef != projectID || out.Project.ID != projectID {
		t.Fatalf("output = %#v, want project_ref=%s and project.id=%s", out, projectID, projectID)
	}
	if router.acquireCount != beforeAcquires+1 || router.openProjectCount != beforeOpens {
		t.Fatalf("router acquires/opens = %d/%d, want %d/%d", router.acquireCount, router.openProjectCount, beforeAcquires+1, beforeOpens)
	}
	if router.lastAcquireRef == nil || *router.lastAcquireRef != projectID {
		t.Fatalf("lastAcquireRef = %v, want %q", router.lastAcquireRef, projectID)
	}
	if releaseCount != beforeReleases+1 {
		t.Fatalf("releaseCount = %d, want %d", releaseCount, beforeReleases+1)
	}
}

func TestOpenProjectByProjectIDSharedAndPinnedRouters(t *testing.T) {
	ctx := context.Background()
	tempDir := t.TempDir()
	dataRoot := filepath.Join(tempDir, "data")
	if err := os.MkdirAll(dataRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	repoA := filepath.Join(tempDir, "repo-a")
	repoB := filepath.Join(tempDir, "repo-b")
	idA := initRepoAndSeedDB(t, ctx, repoA, dataRoot)
	idB := initRepoAndSeedDB(t, ctx, repoB, dataRoot)
	unknownID := projectID
	if idA == unknownID || idB == unknownID {
		unknownID = "01ARZ3NDEKTSV4RRFFQ69G5FAW"
	}

	routerOptions := func(router projectrouting.ProjectRouter) mcpadapter.Options {
		return mcpadapter.Options{
			ProjectRouter:   router,
			ServerName:      "test-server",
			ServerVersion:   "test-version",
			ConfigVersion:   1,
			ExportDirectory: t.TempDir(),
		}
	}

	t.Run("shared_router", func(t *testing.T) {
		router := compose.NewRouter(dataRoot, clock.RealClock{}, sqlite.Options{}, nil)
		defer router.Close(ctx)
		client, stop := newClient(t, routerOptions(router))
		defer stop()

		resByID := call(t, client, "open_project", map[string]any{"project_id": idA})
		if resByID.IsError {
			t.Fatalf("open_project(project_id) = %#v", resByID)
		}
		assertValidOpenProjectOutput(t, resByID)

		resByRoot := call(t, client, "open_project", map[string]any{"project_root": repoA})
		if resByRoot.IsError {
			t.Fatalf("open_project(project_root) = %#v", resByRoot)
		}
		var outByID, outByRoot map[string]any
		decodeStructured(t, resByID, &outByID)
		decodeStructured(t, resByRoot, &outByRoot)
		if !reflect.DeepEqual(outByID, outByRoot) {
			t.Fatalf("open_project(project_id) = %#v, want identical to open_project(project_root) = %#v", outByID, outByRoot)
		}

		resB := call(t, client, "open_project", map[string]any{"project_id": idB})
		if resB.IsError {
			t.Fatalf("open_project(idB) = %#v", resB)
		}
		var outB struct {
			ProjectRef string `json:"project_ref"`
		}
		decodeStructured(t, resB, &outB)
		if created := call(t, client, "create_issue", map[string]any{
			"project_ref": outB.ProjectRef,
			"type":        "task",
			"title":       "opened via marker id",
			"status":      "ready",
		}); created.IsError {
			t.Fatalf("create_issue via project_id project_ref = %#v", created)
		}
		listed := call(t, client, "list_issues", map[string]any{
			"project_ref": outB.ProjectRef,
			"limit":       10,
		})
		if listed.IsError {
			t.Fatalf("list_issues via project_id project_ref = %#v", listed)
		}

		entriesBefore, err := os.ReadDir(dataRoot)
		if err != nil {
			t.Fatal(err)
		}
		unknownRes := call(t, client, "open_project", map[string]any{"project_id": unknownID})
		assertDomainError(t, unknownRes, domain.CodeProjectNotFound, false)
		entriesAfter, err := os.ReadDir(dataRoot)
		if err != nil {
			t.Fatal(err)
		}
		if len(entriesBefore) != len(entriesAfter) {
			t.Fatalf("dataRoot entries changed from %d to %d after unknown project_id", len(entriesBefore), len(entriesAfter))
		}

		for _, tc := range []struct {
			name string
			args map[string]any
		}{
			{name: "empty", args: map[string]any{}},
			{name: "null_root", args: map[string]any{"project_root": nil}},
			{name: "null_id", args: map[string]any{"project_id": nil}},
			{name: "both", args: map[string]any{"project_root": repoA, "project_id": idA}},
		} {
			res := call(t, client, "open_project", tc.args)
			assertDomainError(t, res, domain.CodeInvalidArgument, false)
			var errOut struct {
				Details []domain.Detail `json:"details"`
			}
			decodeStructured(t, res, &errOut)
			codes := make(map[string]string, len(errOut.Details))
			for _, d := range errOut.Details {
				codes[d.Field] = d.Code
			}
			if codes["project_root"] != "EXACTLY_ONE_SELECTOR_REQUIRED" || codes["project_id"] != "EXACTLY_ONE_SELECTOR_REQUIRED" {
				t.Fatalf("%s details = %#v, want both selectors EXACTLY_ONE_SELECTOR_REQUIRED", tc.name, errOut.Details)
			}
		}

		overflowRes := call(t, client, "open_project", map[string]any{"project_id": "ZZZZZZZZZZZZZZZZZZZZZZZZZZ"})
		assertDomainError(t, overflowRes, domain.CodeInvalidArgument, false)
		var overflowErr struct {
			Details []domain.Detail `json:"details"`
		}
		decodeStructured(t, overflowRes, &overflowErr)
		if len(overflowErr.Details) != 1 || overflowErr.Details[0].Field != "project_id" || overflowErr.Details[0].Code != "INVALID_ULID" {
			t.Fatalf("overflow ULID details = %#v", overflowErr.Details)
		}
	})

	t.Run("pinned_compose_router", func(t *testing.T) {
		defaultBundle, _, err := compose.Open(ctx, repoA, projectconfig.PathInputs{}, dataRoot)
		if err != nil {
			t.Fatal(err)
		}
		defer defaultBundle.Close(ctx)
		router := compose.NewRouter(dataRoot, clock.RealClock{}, sqlite.Options{}, defaultBundle)
		defer router.Close(ctx)
		client, stop := newClient(t, routerOptions(router))
		defer stop()

		resByID := call(t, client, "open_project", map[string]any{"project_id": idA})
		resByRoot := call(t, client, "open_project", map[string]any{"project_root": repoA})
		if resByID.IsError || resByRoot.IsError {
			t.Fatalf("pinned compose open_project errors: byID=%#v byRoot=%#v", resByID, resByRoot)
		}
		var outByID, outByRoot map[string]any
		decodeStructured(t, resByID, &outByID)
		decodeStructured(t, resByRoot, &outByRoot)
		if !reflect.DeepEqual(outByID, outByRoot) {
			t.Fatalf("pinned compose outputs differ:\nbyID=%#v\nbyRoot=%#v", outByID, outByRoot)
		}
		unknownRes := call(t, client, "open_project", map[string]any{"project_id": unknownID})
		assertDomainError(t, unknownRes, domain.CodeProjectNotFound, false)
	})

	t.Run("pinned_static_router", func(t *testing.T) {
		defaultBundle, rtProj, err := compose.Open(ctx, repoA, projectconfig.PathInputs{}, dataRoot)
		if err != nil {
			t.Fatal(err)
		}
		defer defaultBundle.Close(ctx)
		staticRouter := projectrouting.NewStaticProjectRouter(idA, rtProj.Root, defaultBundle.Bundle())
		client, stop := newClient(t, routerOptions(staticRouter))
		defer stop()

		resByID := call(t, client, "open_project", map[string]any{"project_id": idA})
		resByRoot := call(t, client, "open_project", map[string]any{"project_root": rtProj.Root})
		if resByID.IsError || resByRoot.IsError {
			t.Fatalf("static router open_project errors: byID=%#v byRoot=%#v", resByID, resByRoot)
		}
		var outByID, outByRoot map[string]any
		decodeStructured(t, resByID, &outByID)
		decodeStructured(t, resByRoot, &outByRoot)
		if !reflect.DeepEqual(outByID, outByRoot) {
			t.Fatalf("static router outputs differ:\nbyID=%#v\nbyRoot=%#v", outByID, outByRoot)
		}
		unknownRes := call(t, client, "open_project", map[string]any{"project_id": unknownID})
		assertDomainError(t, unknownRes, domain.CodeProjectNotFound, false)
	})
}

func initRepoAndSeedDB(t *testing.T, ctx context.Context, root, dataRoot string) string {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	gen, err := ids.NewGenerator(clock.RealClock{}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := projectconfig.Initialize(root, gen, dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	services, _, err := compose.Open(ctx, root, projectconfig.PathInputs{}, dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := services.Close(ctx); err != nil {
		t.Fatal(err)
	}
	return proj.Identity.ProjectID
}

func assertValidOpenProjectOutput(t *testing.T, result *sdkmcp.CallToolResult) {
	t.Helper()
	schema := mcpadapter.StrictOutputSchemaForTest("open_project")
	if schema == nil {
		t.Fatal("open_project strict output schema missing")
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve open_project strict schema: %v", err)
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var payload any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	if err := resolved.Validate(payload); err != nil {
		t.Fatalf("open_project output schema validation failed: %v", err)
	}
}

func referenceCompactAdvertisedNode(node any) any {
	switch typed := node.(type) {
	case map[string]any:
		if comment, ok := typed["$comment"].(string); ok && strings.HasPrefix(comment, "advertise-shallow:") {
			return map[string]any{"type": "object", "description": strings.TrimPrefix(comment, "advertise-shallow:")}
		}
		delete(typed, "required")
		delete(typed, "additionalProperties")
		if branches, ok := typed["oneOf"]; ok {
			typed["anyOf"] = branches
			delete(typed, "oneOf")
		}
		for key, value := range typed {
			typed[key] = referenceCompactAdvertisedNode(value)
		}
		return typed
	case []any:
		for index, value := range typed {
			typed[index] = referenceCompactAdvertisedNode(value)
		}
		return typed
	default:
		return node
	}
}

func TestAdvertisedOutputSchemaMatchesReferenceCompaction(t *testing.T) {
	ctx := context.Background()
	db, source := openDatabase(t, filepath.Join(t.TempDir(), "advertised-parity.db"))
	defer db.Close(ctx)
	client, stop := newClient(t, composeServices(t, db, source))
	defer stop()

	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	if len(tools.Tools) == 0 {
		t.Fatal("expected registered tools")
	}
	for _, tool := range tools.Tools {
		strict := mcpadapter.StrictOutputSchemaForTest(tool.Name)
		if strict == nil {
			t.Fatalf("%s strict output schema missing", tool.Name)
		}
		strictBytes, err := json.Marshal(strict)
		if err != nil {
			t.Fatalf("marshal %s strict schema: %v", tool.Name, err)
		}
		var tree any
		if err := json.Unmarshal(strictBytes, &tree); err != nil {
			t.Fatalf("unmarshal %s strict tree: %v", tool.Name, err)
		}
		tree = referenceCompactAdvertisedNode(tree)
		wantBytes, err := json.Marshal(tree)
		if err != nil {
			t.Fatalf("marshal %s reference schema: %v", tool.Name, err)
		}
		var want, got any
		if err := json.Unmarshal(wantBytes, &want); err != nil {
			t.Fatalf("unmarshal %s want: %v", tool.Name, err)
		}
		gotBytes, err := json.Marshal(tool.OutputSchema)
		if err != nil {
			t.Fatalf("marshal %s got schema: %v", tool.Name, err)
		}
		if err := json.Unmarshal(gotBytes, &got); err != nil {
			t.Fatalf("unmarshal %s got: %v", tool.Name, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s advertised schema differs from reference compaction:\ngot:  %s\nwant: %s", tool.Name, gotBytes, wantBytes)
		}
	}
}

func BenchmarkNewServerStartup(b *testing.B) {
	ctx := context.Background()
	root := b.TempDir()
	dataRoot := b.TempDir()
	gen, err := ids.NewGenerator(clock.RealClock{}, rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	proj, err := projectconfig.Initialize(root, gen, dataRoot)
	if err != nil {
		b.Fatal(err)
	}
	services, _, err := compose.Open(ctx, root, projectconfig.PathInputs{}, dataRoot)
	if err != nil {
		b.Fatal(err)
	}
	defer services.Close(ctx)
	opts := mcpadapter.Options{
		ProjectRouter: projectrouting.NewStaticProjectRouter(proj.Identity.ProjectID, root, services.Bundle()),
		ServerName:    "rhizome-mcp",
		ServerVersion: "bench",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := mcpadapter.NewServer(opts); err != nil {
			b.Fatal(err)
		}
	}
}
