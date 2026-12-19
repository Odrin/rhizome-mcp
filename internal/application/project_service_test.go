package application_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"rhizome-mcp/internal/application"
	"rhizome-mcp/internal/domain"
)

type recordingProjectRepository struct {
	project        domain.Project
	export         domain.LogicalProjectDocument
	err            error
	called         bool
	hasContent     bool
	applyResult    domain.LogicalProjectImportApplyResult
	applyPlan      domain.LogicalProjectImportPlan
	applyCalls     int
	applyResultErr error
}

func (repository *recordingProjectRepository) GetProject(context.Context) (domain.Project, error) {
	repository.called = true
	return repository.project, repository.err
}

func (repository *recordingProjectRepository) ExportLogicalProject(context.Context) (domain.LogicalProjectDocument, error) {
	repository.called = true
	return repository.export, repository.err
}

func (repository *recordingProjectRepository) HasLogicalProjectImportDestinationContent(context.Context) (bool, error) {
	repository.called = true
	return repository.hasContent, repository.err
}

func (repository *recordingProjectRepository) ApplyLogicalProjectImport(context.Context, domain.LogicalProjectImportPlan) (domain.LogicalProjectImportApplyResult, error) {
	repository.applyCalls++
	return repository.applyResult, repository.applyResultErr
}

func TestProjectServiceGetsProjectMetadata(t *testing.T) {
	repository := &recordingProjectRepository{
		project: domain.Project{
			ID:            "01ARZ3NDEKTSV4RRFFQ69G5FAV",
			SchemaVersion: 1,
			LatestEventID: 7,
			CreatedAt:     time.Unix(1, 0).UTC(),
			UpdatedAt:     time.Unix(2, 0).UTC(),
		},
	}
	service, err := application.NewProjectService(repository, fixedIDGenerator{id: "01ARZ3NDEKTSV4RRFFQ69G5FA1"})
	if err != nil {
		t.Fatalf("NewProjectService() error = %v", err)
	}

	got, err := service.GetProject(context.Background())
	if err != nil {
		t.Fatalf("GetProject() error = %v", err)
	}
	if !repository.called || got != repository.project {
		t.Fatalf("called=%v, project=%#v, want %#v", repository.called, got, repository.project)
	}
}

func TestProjectServicePropagatesRepositoryError(t *testing.T) {
	want := errors.New("repository failed")
	service, err := application.NewProjectService(&recordingProjectRepository{err: want}, fixedIDGenerator{id: "01ARZ3NDEKTSV4RRFFQ69G5FA1"})
	if err != nil {
		t.Fatalf("NewProjectService() error = %v", err)
	}
	if _, err := service.GetProject(context.Background()); !errors.Is(err, want) {
		t.Fatalf("GetProject() error = %v, want %v", err, want)
	}
}

func TestProjectServiceExportsLogicalProjectDocument(t *testing.T) {
	repository := &recordingProjectRepository{export: domain.LogicalProjectDocument{Format: "rhizome-logical-project", Version: 1}}
	service, err := application.NewProjectService(repository, fixedIDGenerator{id: "01ARZ3NDEKTSV4RRFFQ69G5FA1"})
	if err != nil {
		t.Fatalf("NewProjectService() error = %v", err)
	}
	got, err := service.ExportLogicalProject(context.Background())
	if err != nil {
		t.Fatalf("ExportLogicalProject() error = %v", err)
	}
	if !repository.called {
		t.Fatal("repository was not called")
	}
	if !strings.Contains(string(got), "\"format\": \"rhizome-logical-project\"") ||
		!strings.Contains(string(got), "\"version\": 1") ||
		!strings.Contains(string(got), "\"issues\": []") ||
		!strings.Contains(string(got), "\"project\": {") {
		t.Fatalf("export bytes = %s", string(got))
	}
}

func TestProjectServiceLogicalDocumentByteLimits(t *testing.T) {
	const limit = 10 * 1024 * 1024
	const stamp = "2026-07-17T18:24:06Z"
	ctx := context.Background()
	instructions := ""
	repository := &recordingProjectRepository{export: domain.LogicalProjectDocument{
		Format: "rhizome-logical-project", Version: 2, ExportedAt: stamp,
		Project: domain.LogicalProjectProject{
			ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", CreatedAt: stamp, UpdatedAt: stamp, Instructions: &instructions,
		},
	}}
	service, err := application.NewProjectService(repository, fixedIDGenerator{id: "01ARZ3NDEKTSV4RRFFQ69G5FA1"})
	if err != nil {
		t.Fatal(err)
	}
	checkLimit := func(err error) {
		t.Helper()
		var e *domain.Error
		if !errors.As(err, &e) || e.Code != domain.CodeLimitExceeded || e.Retryable || !strings.Contains(e.Message, "10485760 bytes") ||
			len(e.Details) != 1 || e.Details[0].Code != "MAX_BYTES" || e.Details[0].Field != "$.document" || e.Details[0].Message != "maximum 10485760" {
			t.Fatalf("unexpected logical size error: %+v", e)
		}
	}
	base, err := service.ExportLogicalProject(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The limit counts rendered bytes, including escaped characters.
	padding := "<" + strings.Repeat("x", limit-len(base)-6+1)
	instructions = padding[:len(padding)-1]
	exact, err := service.ExportLogicalProject(ctx)
	if err != nil || len(exact) != limit {
		t.Fatalf("export at limit: %d bytes, %v", len(exact), err)
	}
	if _, err := service.ApplyLogicalProjectImport(ctx, exact); err != nil || repository.applyCalls != 1 {
		t.Fatalf("apply at limit: calls=%d err=%v", repository.applyCalls, err)
	}
	instructions = padding
	data, err := service.ExportLogicalProject(ctx)
	checkLimit(err)
	if data != nil {
		t.Fatalf("oversized export returned %d bytes", len(data))
	}
	over := append(exact, ' ')
	repository.called = false
	_, err = service.ValidateLogicalProjectImport(ctx, over)
	checkLimit(err)
	_, err = service.ApplyLogicalProjectImport(ctx, over)
	checkLimit(err)
	if repository.called || repository.applyCalls != 1 {
		t.Fatal("oversized import reached the destination")
	}
}

func TestNewProjectServiceRequiresRepository(t *testing.T) {
	if _, err := application.NewProjectService(nil, fixedIDGenerator{id: "01ARZ3NDEKTSV4RRFFQ69G5FA1"}); !errors.Is(err, &domain.Error{Code: domain.CodeInvalidArgument}) {
		t.Fatalf("NewProjectService(nil) error = %v, want invalid argument", err)
	}
}

func TestProjectServiceValidatesLogicalProjectImportAndReportsDestinationConflict(t *testing.T) {
	repository := &recordingProjectRepository{hasContent: true}
	service, err := application.NewProjectService(repository, fixedIDGenerator{id: "01ARZ3NDEKTSV4RRFFQ69G5FA1"})
	if err != nil {
		t.Fatalf("NewProjectService() error = %v", err)
	}
	result, err := service.ValidateLogicalProjectImport(context.Background(), []byte(`{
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
	}`))
	if err != nil {
		t.Fatalf("ValidateLogicalProjectImport() error = %v", err)
	}
	if result.Counts.Project != 1 || result.Counts.Issues != 0 || result.Writes.Count != 0 {
		t.Fatalf("dry run counts = %#v, writes = %#v", result.Counts, result.Writes)
	}
	if len(result.Conflicts) != 1 || result.Conflicts[0].Code != "empty_destination_required" || result.Conflicts[0].Field != "$.destination" {
		t.Fatalf("conflicts = %#v", result.Conflicts)
	}
}

func TestProjectServiceRejectsMalformedLogicalProjectImport(t *testing.T) {
	repository := &recordingProjectRepository{}
	service, err := application.NewProjectService(repository, fixedIDGenerator{id: "01ARZ3NDEKTSV4RRFFQ69G5FA1"})
	if err != nil {
		t.Fatalf("NewProjectService() error = %v", err)
	}
	if _, err := service.ValidateLogicalProjectImport(context.Background(), []byte(`{"format":"rhizome-logical-project"}`)); err == nil {
		t.Fatal("ValidateLogicalProjectImport() succeeded for malformed document")
	}
}

func TestProjectServiceAppliesLogicalProjectImport(t *testing.T) {
	repository := &recordingProjectRepository{applyResult: domain.LogicalProjectImportApplyResult{LatestEventID: 12}}
	service, err := application.NewProjectService(repository, fixedIDGenerator{id: "01ARZ3NDEKTSV4RRFFQ69G5FA1"})
	if err != nil {
		t.Fatalf("NewProjectService() error = %v", err)
	}
	result, err := service.ApplyLogicalProjectImport(context.Background(), []byte(`{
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
	}`))
	if err != nil {
		t.Fatalf("ApplyLogicalProjectImport() error = %v", err)
	}
	if repository.applyCalls != 1 || result.LatestEventID != 12 {
		t.Fatalf("apply calls = %d, result = %#v", repository.applyCalls, result)
	}
}
