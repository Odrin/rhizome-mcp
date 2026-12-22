package domain_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"

	"rhizome-mcp/internal/domain"
)

func TestLogicalProjectReviewSourcePayloadIncludedRequestTargetValidation(t *testing.T) {
	t.Run("valid included event with no review_events array", func(t *testing.T) {
		targetID, requestID := ulid.Make().String(), ulid.Make().String()
		document := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 2
			issueID := document["issues"].([]any)[0].(map[string]any)["id"]
			document["review_targets"] = []any{map[string]any{"id": targetID, "issue_id": issueID, "issue_version": 1, "latest_event_id": 0, "artifact_ids": []any{}, "created_at": "2026-07-17T18:24:05Z"}}
			document["review_requests"] = []any{map[string]any{"id": requestID, "target_id": targetID, "issue_id": issueID, "target_issue_version": 1, "target_event_id": 0, "artifact_ids": []any{}, "status": "open", "supersedes_id": nil, "created_at": "2026-07-17T18:24:06Z", "resolved_at": nil}}
			document["review_outcomes"] = []any{}
			document["review_events"] = []any{}
			event := document["events"].([]any)[0].(map[string]any)
			event["source"] = "review"
			event["event_type"] = "review_requested"
			event["payload"] = map[string]any{"request_id": requestID, "target_id": targetID, "opaque": "preserved"}
		})
		if _, err := domain.ParseLogicalProjectImportPlan(document); err != nil {
			t.Fatalf("valid included event rejected: %v", err)
		}
	})

	cases := []struct {
		name, code, field string
		payload           func(targetID, requestID string) any
	}{
		{"missing target", "REQUIRED", "$.events[0].payload.target_id", func(_, requestID string) any { return map[string]any{"request_id": requestID} }},
		{"wrong target type", "INVALID_JSON_TYPE", "$.events[0].payload.target_id", func(_, requestID string) any { return map[string]any{"request_id": requestID, "target_id": 7} }},
		{"dangling target", "INVALID_REFERENCE", "$.events[0].payload.target_id", func(_, requestID string) any {
			return map[string]any{"request_id": requestID, "target_id": ulid.Make().String()}
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			targetID, requestID := ulid.Make().String(), ulid.Make().String()
			document := buildLogicalProjectDocument(func(document map[string]any) {
				document["version"] = 2
				issueID := document["issues"].([]any)[0].(map[string]any)["id"]
				document["review_targets"] = []any{map[string]any{"id": targetID, "issue_id": issueID, "issue_version": 1, "latest_event_id": 0, "artifact_ids": []any{}, "created_at": "2026-07-17T18:24:05Z"}}
				document["review_requests"] = []any{map[string]any{"id": requestID, "target_id": targetID, "issue_id": issueID, "target_issue_version": 1, "target_event_id": 0, "artifact_ids": []any{}, "status": "open", "supersedes_id": nil, "created_at": "2026-07-17T18:24:06Z", "resolved_at": nil}}
				document["review_outcomes"] = []any{}
				document["review_events"] = []any{}
				event := document["events"].([]any)[0].(map[string]any)
				event["source"] = "review"
				event["event_type"] = "review_requested"
				event["payload"] = testCase.payload(targetID, requestID)
			})
			_, err := domain.ParseLogicalProjectImportPlan(document)
			assertDetail(t, err, testCase.code, testCase.field)
		})
	}

	t.Run("different included target is rejected", func(t *testing.T) {
		targetID, otherTargetID, requestID := ulid.Make().String(), ulid.Make().String(), ulid.Make().String()
		document := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 2
			issueID := document["issues"].([]any)[0].(map[string]any)["id"]
			document["review_targets"] = []any{
				map[string]any{"id": targetID, "issue_id": issueID, "issue_version": 1, "latest_event_id": 0, "artifact_ids": []any{}, "created_at": "2026-07-17T18:24:05Z"},
				map[string]any{"id": otherTargetID, "issue_id": issueID, "issue_version": 1, "latest_event_id": 0, "artifact_ids": []any{}, "created_at": "2026-07-17T18:24:05Z"},
			}
			document["review_requests"] = []any{map[string]any{"id": requestID, "target_id": targetID, "issue_id": issueID, "target_issue_version": 1, "target_event_id": 0, "artifact_ids": []any{}, "status": "open", "supersedes_id": nil, "created_at": "2026-07-17T18:24:06Z", "resolved_at": nil}}
			document["review_outcomes"] = []any{}
			document["review_events"] = []any{}
			event := document["events"].([]any)[0].(map[string]any)
			event["source"] = "review"
			event["event_type"] = "review_requested"
			event["payload"] = map[string]any{"request_id": requestID, "target_id": otherTargetID}
		})
		_, err := domain.ParseLogicalProjectImportPlan(document)
		assertDetail(t, err, "INCONSISTENT_REFERENCE", "$.events[0].payload.target_id")
	})

	t.Run("unknown event type for an included request is rejected", func(t *testing.T) {
		targetID, requestID := ulid.Make().String(), ulid.Make().String()
		document := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 2
			issueID := document["issues"].([]any)[0].(map[string]any)["id"]
			document["review_targets"] = []any{map[string]any{"id": targetID, "issue_id": issueID, "issue_version": 1, "latest_event_id": 0, "artifact_ids": []any{}, "created_at": "2026-07-17T18:24:05Z"}}
			document["review_requests"] = []any{map[string]any{"id": requestID, "target_id": targetID, "issue_id": issueID, "target_issue_version": 1, "target_event_id": 0, "artifact_ids": []any{}, "status": "open", "supersedes_id": nil, "created_at": "2026-07-17T18:24:06Z", "resolved_at": nil}}
			event := document["events"].([]any)[0].(map[string]any)
			event["source"] = "review"
			event["event_type"] = "unexpected"
			event["payload"] = map[string]any{"request_id": requestID, "target_id": targetID}
		})
		_, err := domain.ParseLogicalProjectImportPlan(document)
		assertDetail(t, err, "INVALID_ENUM", "$.events[0].event_type")
	})

	t.Run("excluded request history remains importable", func(t *testing.T) {
		document := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 2
			document["review_targets"] = []any{}
			document["review_requests"] = []any{}
			document["review_outcomes"] = []any{}
			document["review_events"] = []any{}
			event := document["events"].([]any)[0].(map[string]any)
			event["source"] = "review"
			event["event_type"] = "review_requested"
			event["payload"] = map[string]any{"request_id": ulid.Make().String()}
		})
		plan, err := domain.ParseLogicalProjectImportPlan(document)
		if err != nil {
			t.Fatalf("excluded request history rejected: %v", err)
		}
		if len(plan.Document.Events) != 1 || plan.Document.Events[0].Payload == nil {
			t.Fatalf("excluded history changed: %+v", plan.Document.Events)
		}
	})

	t.Run("typed review event target must match included request", func(t *testing.T) {
		targetID, otherTargetID, requestID := ulid.Make().String(), ulid.Make().String(), ulid.Make().String()
		document := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 2
			issueID := document["issues"].([]any)[0].(map[string]any)["id"]
			document["review_targets"] = []any{
				map[string]any{"id": targetID, "issue_id": issueID, "issue_version": 1, "latest_event_id": 0, "artifact_ids": []any{}, "created_at": "2026-07-17T18:24:05Z"},
				map[string]any{"id": otherTargetID, "issue_id": issueID, "issue_version": 1, "latest_event_id": 0, "artifact_ids": []any{}, "created_at": "2026-07-17T18:24:05Z"},
			}
			document["review_requests"] = []any{map[string]any{"id": requestID, "target_id": targetID, "issue_id": issueID, "target_issue_version": 1, "target_event_id": 0, "artifact_ids": []any{}, "status": "open", "supersedes_id": nil, "created_at": "2026-07-17T18:24:06Z", "resolved_at": nil}}
			document["review_outcomes"] = []any{}
			document["review_events"] = []any{map[string]any{"source_id": 1, "request_id": requestID, "target_id": otherTargetID, "attempt_id": nil, "event_type": "review_requested", "payload": map[string]any{"request_id": requestID, "target_id": otherTargetID}, "created_at": "2026-07-17T18:24:06Z"}}
		})
		_, err := domain.ParseLogicalProjectImportPlan(document)
		assertDetail(t, err, "INCONSISTENT_REFERENCE", "$.review_events[0].target_id")
	})
}

func TestParseLogicalProjectImportPlanJSONDepthAndDuplicateKeys(t *testing.T) {
	t.Run("accepts depth 64", func(t *testing.T) {
		payload := buildLogicalProjectDocumentWithNestedPayload(t, 60)
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("depth 64 rejected: %v", err)
		}
	})

	t.Run("rejects depth 65", func(t *testing.T) {
		payload := buildLogicalProjectDocumentWithNestedPayload(t, 61)
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "MAX_DEPTH", "$.document")
	})

	t.Run("rejects escaped duplicate keys", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 2
			document["review_targets"] = []any{}
			document["review_requests"] = []any{}
			document["review_outcomes"] = []any{}
			document["review_events"] = []any{}
			document["extensions"] = map[string]any{"x": nil}
		})
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(payload, &raw); err != nil {
			t.Fatal(err)
		}
		raw["extensions"] = json.RawMessage(`{"x":{"a":1,"\u0061":2}}`)
		payload, err := json.Marshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		_, err = domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "DUPLICATE_KEY", "$.extensions.x.a")
	})

	t.Run("rejects duplicate extension namespaces", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 2
			document["extensions"] = json.RawMessage(`{"gates":{},"\u0067ates":{}}`)
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "DUPLICATE_KEY", "$.extensions.gates")
	})

	t.Run("rejects text NUL with JSON path", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issues := document["issues"].([]any)
			issues[1].(map[string]any)["title"] = "bad\x00title"
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "NUL_NOT_ALLOWED", "$.issues[1].title")
	})

	t.Run("rejects oversized issue title", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issues := document["issues"].([]any)
			issues[1].(map[string]any)["title"] = strings.Repeat("界", domain.MaxTitleRunes+1)
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDomainErrorDetail(t, err, domain.CodeLimitExceeded, "MAX_RUNES", "$.issues[1].title")
	})

	t.Run("rejects invalid UTF-8", func(t *testing.T) {
		payload := buildLogicalProjectDocument(nil)
		payload = append(payload, 0xff)
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "INVALID_UTF8", "$.document")
	})
}

func TestLogicalProjectVersion4ReviewStalenessCompatibility(t *testing.T) {
	metadata := `{ "value": 1e1000, "value":"<&>", "deep":` + strings.Repeat("[", 70) + "0" + strings.Repeat("]", 70) + ` }`
	makeDocument := func(version int, knownMarker, approvalMarker any) []byte {
		return buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = version
			issueID := document["issues"].([]any)[0].(map[string]any)["id"]
			targetID, requestID := ulid.Make().String(), ulid.Make().String()
			document["review_targets"] = []any{map[string]any{
				"id": targetID, "issue_id": issueID, "issue_version": 1, "latest_event_id": 0,
				"artifact_ids": []any{}, "created_at": "2026-07-17T18:24:05Z",
			}}
			document["review_requests"] = []any{map[string]any{
				"id": requestID, "target_id": targetID, "issue_id": issueID, "target_issue_version": 1,
				"target_event_id": 0, "artifact_ids": []any{}, "status": "open", "supersedes_id": nil,
				"created_at": "2026-07-17T18:24:06Z", "resolved_at": nil, "known_stale": knownMarker, "approval_stale": approvalMarker,
			}}
			document["artifacts"] = []any{map[string]any{
				"id": ulid.Make().String(), "issue_id": issueID, "attempt_id": nil,
				"type": "file", "uri": "docs/readme.md", "title": nil,
				"metadata": metadata, "created_at": "2026-07-17T18:24:06Z",
			}}
		})
	}
	plan, err := domain.ParseLogicalProjectImportPlan(makeDocument(4, true, true))
	if err != nil {
		t.Fatalf("version 4 stale marker rejected: %v", err)
	}
	if string(plan.Document.Artifacts[0].Metadata) != metadata {
		t.Fatal("version 4 lost encoded artifact metadata")
	}
	plan.Document.Version = 2
	wire, err := domain.MarshalLogicalProjectDocument(plan.Document)
	if err != nil {
		t.Fatal(err)
	}
	reparsed, err := domain.ParseLogicalProjectImportPlan(wire)
	if err != nil || reparsed.Document.Version != 4 || !reparsed.Document.ReviewRequests[0].KnownStale || !reparsed.Document.ReviewRequests[0].ApprovalStale ||
		string(reparsed.Document.Artifacts[0].Metadata) != metadata {
		t.Fatalf("version 4 marker and metadata did not round trip: version=%d error=%v", reparsed.Document.Version, err)
	}
	for _, invalid := range []any{nil, "true", 1} {
		if _, err := domain.ParseLogicalProjectImportPlan(makeDocument(4, invalid, true)); err == nil {
			t.Errorf("version 4 accepted invalid stale marker %#v", invalid)
		}
		if _, err := domain.ParseLogicalProjectImportPlan(makeDocument(4, true, invalid)); err == nil {
			t.Errorf("version 4 accepted invalid approval marker %#v", invalid)
		}
	}
	if _, err := domain.ParseLogicalProjectImportPlan(makeDocument(4, false, true)); err == nil {
		t.Fatal("version 4 accepted an actionable request with a stale-approval marker")
	}
	if _, err := domain.ParseLogicalProjectImportPlan(makeDocument(3, true, true)); err == nil {
		t.Fatal("version 3 accepted the version 4 stale marker")
	}
}

func TestGatesApprovalStalenessFieldsAreVersionedAndStrict(t *testing.T) {
	for _, tt := range []struct {
		name    string
		version int
		record  string
		wantErr bool
	}{
		{name: "v4 markers", version: 4, record: `{"known_stale":true,"future_cursor_offset":2}`},
		{name: "v3 rejects marker", version: 3, record: `{"known_stale":false}`, wantErr: true},
		{name: "v3 rejects offset", version: 3, record: `{"future_cursor_offset":1}`, wantErr: true},
		{name: "null marker", version: 4, record: `{"known_stale":null}`, wantErr: true},
		{name: "case variant", version: 4, record: `{"Known_Stale":true}`, wantErr: true},
		{name: "zero offset", version: 4, record: `{"future_cursor_offset":0}`, wantErr: true},
		{name: "negative offset", version: 4, record: `{"future_cursor_offset":-1}`, wantErr: true},
		{name: "fractional offset", version: 4, record: `{"future_cursor_offset":1.5}`, wantErr: true},
		{name: "null offset", version: 4, record: `{"future_cursor_offset":null}`, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			document := domain.LogicalProjectDocument{
				Version: tt.version,
				Extensions: map[string]json.RawMessage{
					"gates": json.RawMessage(`{"version":1,"review_approvals":[` + tt.record + `]}`),
				},
			}
			_, err := document.DecodeGatesExtension()
			if (err != nil) != tt.wantErr {
				t.Fatalf("DecodeGatesExtension() error = %v, want error %t", err, tt.wantErr)
			}
		})
	}
}

func TestLogicalProjectLegacyLargeNumbers(t *testing.T) {
	const metadata = `{"value":1e1000}`
	for _, version := range []int{1, 2} {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = version
			document["artifacts"] = []any{map[string]any{
				"id": ulid.Make().String(), "issue_id": document["issues"].([]any)[0].(map[string]any)["id"],
				"attempt_id": nil, "type": "file", "uri": "result.json", "title": nil,
				"metadata": json.RawMessage(metadata), "created_at": "2026-07-17T18:24:06Z",
			}}
			document["events"].([]any)[0].(map[string]any)["payload"] = json.RawMessage(`-1e1000`)
		})
		plan, err := domain.ParseLogicalProjectImportPlan(payload)
		if err != nil {
			t.Fatalf("v%d: %v", version, err)
		}
		if string(plan.Document.Artifacts[0].Metadata) != metadata || string(plan.Document.Events[0].Payload) != "-1e1000" {
			t.Fatalf("v%d changed opaque numbers", version)
		}
		invalid := bytes.Replace(payload, []byte(`"source_id":1`), []byte(`"source_id":1e1000`), 1)
		if _, err := domain.ParseLogicalProjectImportPlan(invalid); err == nil {
			t.Fatalf("v%d accepted an overflowing integer", version)
		}
	}
}

func TestParseLogicalProjectImportPlanVersion3ArtifactMetadata(t *testing.T) {
	t.Run("real SQLite nesting boundary for decoded metadata", func(t *testing.T) {
		makeMetadata := func(depth int) string {
			metadata := "0"
			for index := 0; index < depth; index++ {
				metadata = `{"x":` + metadata + `}`
			}
			return metadata
		}
		for _, version := range []int{3, 4} {
			payload := buildLogicalProjectDocument(func(document map[string]any) {
				document["version"] = version
				issueID := document["issues"].([]any)[0].(map[string]any)["id"]
				document["artifacts"] = []any{map[string]any{
					"id": ulid.Make().String(), "issue_id": issueID, "attempt_id": nil,
					"type": "file", "uri": "docs/readme.md", "title": nil,
					"metadata":   makeMetadata(domain.MaxSQLiteArtifactMetadataDepth),
					"created_at": "2026-07-17T18:24:06Z",
				}}
				if version == 4 {
					document["review_targets"] = []any{}
					document["review_requests"] = []any{}
					document["review_outcomes"] = []any{}
					document["review_events"] = []any{}
				}
			})
			if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
				t.Fatalf("version %d metadata at SQLite depth limit rejected: %v", version, err)
			}

			payload = buildLogicalProjectDocument(func(document map[string]any) {
				document["version"] = version
				issueID := document["issues"].([]any)[0].(map[string]any)["id"]
				document["artifacts"] = []any{map[string]any{
					"id": ulid.Make().String(), "issue_id": issueID, "attempt_id": nil,
					"type": "file", "uri": "docs/readme.md", "title": nil,
					"metadata":   makeMetadata(domain.MaxSQLiteArtifactMetadataDepth + 1),
					"created_at": "2026-07-17T18:24:06Z",
				}}
				if version == 4 {
					document["review_targets"] = []any{}
					document["review_requests"] = []any{}
					document["review_outcomes"] = []any{}
					document["review_events"] = []any{}
				}
			})
			_, err := domain.ParseLogicalProjectImportPlan(payload)
			assertDetail(t, err, "MAX_DEPTH", "$.artifacts[0].metadata")
		}
	})

	t.Run("brackets in strings and escapes do not affect nesting", func(t *testing.T) {
		metadata := `{"text":"brackets [ ] and escaped quote \" and slash \\","ok":true}`
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 3
			issueID := document["issues"].([]any)[0].(map[string]any)["id"]
			document["artifacts"] = []any{map[string]any{
				"id": ulid.Make().String(), "issue_id": issueID, "attempt_id": nil,
				"type": "file", "uri": "docs/readme.md", "title": nil,
				"metadata": metadata, "created_at": "2026-07-17T18:24:06Z",
			}}
		})
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("brackets inside metadata string rejected: %v", err)
		}
	})

	t.Run("preserves valid metadata with large JSON number", func(t *testing.T) {
		metadata := `{"value":1e1000}`
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 3
			issueID := document["issues"].([]any)[0].(map[string]any)["id"]
			document["artifacts"] = []any{map[string]any{
				"id": ulid.Make().String(), "issue_id": issueID, "attempt_id": nil,
				"type": "file", "uri": "docs/readme.md", "title": nil,
				"metadata": metadata, "created_at": "2026-07-17T18:24:06Z",
			}}
		})
		plan, err := domain.ParseLogicalProjectImportPlan(payload)
		if err != nil {
			t.Fatalf("valid metadata rejected: %v", err)
		}
		if string(plan.Document.Artifacts[0].Metadata) != metadata {
			t.Fatal("metadata changed")
		}
	})
	t.Run("legacy v1 and v2 metadata stay object or null", func(t *testing.T) {
		for _, version := range []int{1, 2} {
			payload := buildLogicalProjectDocument(func(document map[string]any) {
				document["version"] = version
				issueID := document["issues"].([]any)[0].(map[string]any)["id"]
				document["artifacts"] = []any{map[string]any{
					"id": ulid.Make().String(), "issue_id": issueID, "attempt_id": nil,
					"type": "file", "uri": "docs/readme.md", "title": nil,
					"metadata":   map[string]any{"duplicate": "allowed", "nested": []any{map[string]any{"ok": true}}},
					"created_at": "2026-07-17T18:24:06Z",
				}}
				if version == 2 {
					document["review_targets"] = []any{}
					document["review_requests"] = []any{}
					document["review_outcomes"] = []any{}
					document["review_events"] = []any{}
				}
			})
			if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
				t.Fatalf("version %d object metadata rejected: %v", version, err)
			}

			payload = buildLogicalProjectDocument(func(document map[string]any) {
				document["version"] = version
				issueID := document["issues"].([]any)[0].(map[string]any)["id"]
				document["artifacts"] = []any{map[string]any{
					"id": ulid.Make().String(), "issue_id": issueID, "attempt_id": nil,
					"type": "file", "uri": "docs/readme.md", "title": nil,
					"metadata": nil, "created_at": "2026-07-17T18:24:06Z",
				}}
			})
			if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
				t.Fatalf("version %d null metadata rejected: %v", version, err)
			}
		}
	})

	t.Run("v3 string metadata is decoded without losing duplicates or bytes", func(t *testing.T) {
		rawMetadata := []byte(`{"first":1,"first":2,"deep":{"items":[true,false]}}`)
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 3
			issueID := document["issues"].([]any)[0].(map[string]any)["id"]
			document["artifacts"] = []any{map[string]any{
				"id": ulid.Make().String(), "issue_id": issueID, "attempt_id": nil,
				"type": "file", "uri": "docs/readme.md", "title": nil,
				"metadata": string(rawMetadata), "created_at": "2026-07-17T18:24:06Z",
			}}
		})
		plan, err := domain.ParseLogicalProjectImportPlan(payload)
		if err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
		if !bytes.Equal(plan.Document.Artifacts[0].Metadata, rawMetadata) {
			t.Fatalf("decoded metadata changed: got %q, want %q", plan.Document.Artifacts[0].Metadata, rawMetadata)
		}

		reencoded, err := domain.MarshalLogicalProjectDocument(plan.Document)
		if err != nil {
			t.Fatalf("MarshalLogicalProjectDocument() error = %v", err)
		}
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(reencoded, &wire); err != nil {
			t.Fatal(err)
		}
		var artifacts []struct {
			Metadata json.RawMessage `json:"metadata"`
		}
		if err := json.Unmarshal(wire["artifacts"], &artifacts); err != nil {
			t.Fatal(err)
		}
		var encodedMetadata string
		if err := json.Unmarshal(artifacts[0].Metadata, &encodedMetadata); err != nil {
			t.Fatalf("re-encoded metadata is not a string: %v", err)
		}
		if encodedMetadata != string(rawMetadata) {
			t.Fatalf("re-encoded metadata changed: got %q, want %q", encodedMetadata, rawMetadata)
		}
	})

	t.Run("v3 null metadata remains null", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 3
			issueID := document["issues"].([]any)[0].(map[string]any)["id"]
			document["artifacts"] = []any{map[string]any{
				"id": ulid.Make().String(), "issue_id": issueID, "attempt_id": nil,
				"type": "file", "uri": "docs/readme.md", "title": nil,
				"metadata": nil, "created_at": "2026-07-17T18:24:06Z",
			}}
		})
		plan, err := domain.ParseLogicalProjectImportPlan(payload)
		if err != nil {
			t.Fatalf("v3 null metadata rejected: %v", err)
		}
		if plan.Document.Artifacts[0].Metadata != nil {
			t.Fatalf("v3 null metadata decoded as %q", plan.Document.Artifacts[0].Metadata)
		}
	})

	t.Run("v3 rejects object number array and invalid decoded metadata", func(t *testing.T) {
		tests := []struct {
			name      string
			metadata  any
			wantCode  string
			wantField string
		}{
			{name: "object", metadata: map[string]any{"x": 1}, wantCode: "INVALID_JSON_TYPE", wantField: "$.artifacts[0].metadata"},
			{name: "number", metadata: 1, wantCode: "INVALID_JSON_TYPE", wantField: "$.artifacts[0].metadata"},
			{name: "array", metadata: []any{1}, wantCode: "INVALID_JSON_TYPE", wantField: "$.artifacts[0].metadata"},
			{name: "invalid JSON", metadata: "{]", wantCode: "INVALID_JSON", wantField: "$.artifacts[0].metadata"},
			{name: "decoded array", metadata: "[]", wantCode: "INVALID_JSON_TYPE", wantField: "$.artifacts[0].metadata"},
			{name: "decoded null", metadata: "null", wantCode: "INVALID_JSON_TYPE", wantField: "$.artifacts[0].metadata"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				payload := buildLogicalProjectDocument(func(document map[string]any) {
					document["version"] = 3
					issueID := document["issues"].([]any)[0].(map[string]any)["id"]
					document["artifacts"] = []any{map[string]any{
						"id": ulid.Make().String(), "issue_id": issueID, "attempt_id": nil,
						"type": "file", "uri": "docs/readme.md", "title": nil,
						"metadata": tt.metadata, "created_at": "2026-07-17T18:24:06Z",
					}}
				})
				_, err := domain.ParseLogicalProjectImportPlan(payload)
				assertDetail(t, err, tt.wantCode, tt.wantField)
			})
		}
	})

	t.Run("decoded metadata exact size boundary", func(t *testing.T) {
		makeMetadata := func(size int) string {
			prefix, suffix := `{"x":"`, `"}`
			padding := size - len(prefix) - len(suffix)
			if padding < 0 {
				t.Fatal("invalid metadata test size")
			}
			return prefix + strings.Repeat("x", padding) + suffix
		}
		for _, tc := range []struct {
			size    int
			wantErr bool
		}{
			{size: domain.MaxArtifactMetadataBytes, wantErr: false},
			{size: domain.MaxArtifactMetadataBytes + 1, wantErr: true},
		} {
			rawMetadata := makeMetadata(tc.size)
			payload := buildLogicalProjectDocument(func(document map[string]any) {
				document["version"] = 3
				issueID := document["issues"].([]any)[0].(map[string]any)["id"]
				document["artifacts"] = []any{map[string]any{
					"id": ulid.Make().String(), "issue_id": issueID, "attempt_id": nil,
					"type": "file", "uri": "docs/readme.md", "title": nil,
					"metadata": rawMetadata, "created_at": "2026-07-17T18:24:06Z",
				}}
			})
			_, err := domain.ParseLogicalProjectImportPlan(payload)
			if tc.wantErr {
				assertDetail(t, err, "MAX_BYTES", "$.artifacts[0].metadata")
			} else if err != nil {
				t.Fatalf("8192-byte metadata rejected: %v", err)
			}
		}
	})

	t.Run("deep metadata in v3 string bypasses outer container nesting", func(t *testing.T) {
		nested := "0"
		for index := 0; index < 70; index++ {
			nested = `{"x":` + nested + `}`
		}
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 3
			issueID := document["issues"].([]any)[0].(map[string]any)["id"]
			document["artifacts"] = []any{map[string]any{
				"id": ulid.Make().String(), "issue_id": issueID, "attempt_id": nil,
				"type": "file", "uri": "docs/readme.md", "title": nil,
				"metadata": nested, "created_at": "2026-07-17T18:24:06Z",
			}}
		})
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("deep v3 metadata string rejected: %v", err)
		}
	})

	t.Run("duplicate outer key is rejected in v3", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 3
		})
		payload = []byte(strings.Replace(string(payload),
			`"format":"rhizome-logical-project"`,
			`"format":"rhizome-logical-project","format":"rhizome-logical-project"`,
			1))
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "DUPLICATE_KEY", "$.format")
	})
}

func TestMarshalLogicalProjectDocumentVersion3Promotion(t *testing.T) {
	t.Run("no metadata stays v2", func(t *testing.T) {
		document := domain.LogicalProjectDocument{
			Format: "rhizome-logical-project", Version: 2,
			Artifacts: []domain.LogicalArtifact{{Metadata: nil}},
		}
		data, err := domain.MarshalLogicalProjectDocument(document)
		if err != nil {
			t.Fatal(err)
		}
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(data, &wire); err != nil {
			t.Fatal(err)
		}
		if string(wire["version"]) != "2" {
			t.Fatalf("version = %s, want 2", wire["version"])
		}
	})

	t.Run("v2 metadata promotes to v3 without mutating caller", func(t *testing.T) {
		raw := json.RawMessage(`{"a":1,"a":2,"deep":{"x":[1,2,3]}}`)
		callerCopy := append(json.RawMessage(nil), raw...)
		document := domain.LogicalProjectDocument{
			Format: "rhizome-logical-project", Version: 2,
			Artifacts: []domain.LogicalArtifact{{Metadata: raw}},
		}
		data, err := domain.MarshalLogicalProjectDocument(document)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(raw, callerCopy) {
			t.Fatalf("Marshal changed caller metadata: got %q, want %q", raw, callerCopy)
		}
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(data, &wire); err != nil {
			t.Fatal(err)
		}
		if string(wire["version"]) != "3" {
			t.Fatalf("version = %s, want 3", wire["version"])
		}
		var artifacts []struct {
			Metadata json.RawMessage `json:"metadata"`
		}
		if err := json.Unmarshal(wire["artifacts"], &artifacts); err != nil {
			t.Fatal(err)
		}
		var metadataString string
		if err := json.Unmarshal(artifacts[0].Metadata, &metadataString); err != nil {
			t.Fatalf("metadata is not a string: %v", err)
		}
		if metadataString != string(raw) {
			t.Fatalf("metadata string = %q, want %q", metadataString, raw)
		}
	})

	t.Run("v1 manual encoding does not promote", func(t *testing.T) {
		raw := json.RawMessage(`{"v":1}`)
		document := domain.LogicalProjectDocument{
			Format: "rhizome-logical-project", Version: 1,
			Artifacts: []domain.LogicalArtifact{{Metadata: raw}},
		}
		data, err := domain.MarshalLogicalProjectDocument(document)
		if err != nil {
			t.Fatal(err)
		}
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(data, &wire); err != nil {
			t.Fatal(err)
		}
		if string(wire["version"]) != "1" {
			t.Fatalf("version = %s, want 1", wire["version"])
		}
		var artifacts []struct {
			Metadata json.RawMessage `json:"metadata"`
		}
		if err := json.Unmarshal(wire["artifacts"], &artifacts); err != nil {
			t.Fatal(err)
		}
		if artifacts[0].Metadata[0] != '{' {
			t.Fatalf("v1 metadata representation = %s, want object", artifacts[0].Metadata)
		}
	})
}

func TestParseLogicalProjectImportPlanV3RetainsReviewAndGateValidation(t *testing.T) {
	payload := buildGatesDocument(nil)
	var document map[string]any
	if err := json.Unmarshal(payload, &document); err != nil {
		t.Fatal(err)
	}
	document["version"] = 3
	payload, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
		t.Fatalf("valid v3 gates document rejected: %v", err)
	}

	document["version"] = 3
	gates := document["extensions"].(map[string]any)["gates"].(map[string]any)
	gates["attempt_snapshots"].([]any)[0].(map[string]any)["fingerprint"] = "short"
	payload, err = json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := domain.ParseLogicalProjectImportPlan(payload); err == nil {
		t.Fatal("invalid v3 gates document accepted")
	}
}

func TestParseLogicalProjectImportPlanSupersedesGraph(t *testing.T) {
	t.Run("accepts reversed forward decisions", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issues := document["issues"].([]any)
			issueID := issues[1].(map[string]any)["id"]
			one := ulid.Make().String()
			two := ulid.Make().String()
			document["decisions"] = []any{
				map[string]any{"id": two, "issue_id": issueID, "title": "Two", "summary": "S", "content": "C", "status": "active", "supersedes_id": one, "created_by_session_id": nil, "created_at": "2026-07-17T18:24:06Z"},
				map[string]any{"id": one, "issue_id": issueID, "title": "One", "summary": "S", "content": "C", "status": "superseded", "supersedes_id": nil, "created_by_session_id": nil, "created_at": "2026-07-17T18:24:05Z"},
			}
		})
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("forward decision supersede rejected: %v", err)
		}
	})

	t.Run("rejects self decision supersede", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issues := document["issues"].([]any)
			issueID := issues[1].(map[string]any)["id"]
			id := ulid.Make().String()
			document["decisions"] = []any{
				map[string]any{"id": id, "issue_id": issueID, "title": "One", "summary": "S", "content": "C", "status": "active", "supersedes_id": id, "created_by_session_id": nil, "created_at": "2026-07-17T18:24:05Z"},
			}
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "SUPERSEDES_SELF", "$.decisions[0].supersedes_id")
	})

	t.Run("rejects decision cycle", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issues := document["issues"].([]any)
			issueID := issues[1].(map[string]any)["id"]
			one := ulid.Make().String()
			two := ulid.Make().String()
			document["decisions"] = []any{
				map[string]any{"id": one, "issue_id": issueID, "title": "One", "summary": "S", "content": "C", "status": "active", "supersedes_id": two, "created_by_session_id": nil, "created_at": "2026-07-17T18:24:05Z"},
				map[string]any{"id": two, "issue_id": issueID, "title": "Two", "summary": "S", "content": "C", "status": "active", "supersedes_id": one, "created_by_session_id": nil, "created_at": "2026-07-17T18:24:06Z"},
			}
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "SUPERSEDES_CYCLE", "$.decisions[0].supersedes_id")
	})

	t.Run("rejects cross scope decision", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issues := document["issues"].([]any)
			oneIssue := issues[0].(map[string]any)["id"]
			twoIssue := issues[1].(map[string]any)["id"]
			one := ulid.Make().String()
			two := ulid.Make().String()
			document["decisions"] = []any{
				map[string]any{"id": one, "issue_id": oneIssue, "title": "One", "summary": "S", "content": "C", "status": "active", "supersedes_id": two, "created_by_session_id": nil, "created_at": "2026-07-17T18:24:05Z"},
				map[string]any{"id": two, "issue_id": twoIssue, "title": "Two", "summary": "S", "content": "C", "status": "superseded", "supersedes_id": nil, "created_by_session_id": nil, "created_at": "2026-07-17T18:24:06Z"},
			}
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "INVALID_REFERENCE", "$.decisions[0].supersedes_id")
	})
}

func TestParseLogicalProjectImportPlanReviewRequestSupersedesGraph(t *testing.T) {
	t.Run("accepts valid forward reference", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issues := document["issues"].([]any)
			issueID := issues[1].(map[string]any)["id"]
			target := ulid.Make().String()
			one := ulid.Make().String()
			two := ulid.Make().String()
			document["version"] = 2
			document["review_targets"] = []any{map[string]any{"id": target, "issue_id": issueID, "issue_version": 1, "latest_event_id": 0, "artifact_ids": []any{}, "created_at": "2026-07-17T18:24:05Z"}}
			document["review_requests"] = []any{
				map[string]any{"id": two, "target_id": target, "issue_id": issueID, "target_issue_version": 1, "target_event_id": 0, "artifact_ids": []any{}, "status": "open", "supersedes_id": one, "created_at": "2026-07-17T18:24:07Z", "resolved_at": nil},
				map[string]any{"id": one, "target_id": target, "issue_id": issueID, "target_issue_version": 1, "target_event_id": 0, "artifact_ids": []any{}, "status": "approved", "supersedes_id": nil, "created_at": "2026-07-17T18:24:06Z", "resolved_at": "2026-07-17T18:24:07Z"},
			}
			document["review_outcomes"] = []any{}
			document["review_events"] = []any{}
		})
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("forward review supersede rejected: %v", err)
		}
	})

	t.Run("rejects cycle", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issues := document["issues"].([]any)
			issueID := issues[1].(map[string]any)["id"]
			target := ulid.Make().String()
			one := ulid.Make().String()
			two := ulid.Make().String()
			document["version"] = 2
			document["review_targets"] = []any{map[string]any{"id": target, "issue_id": issueID, "issue_version": 1, "latest_event_id": 0, "artifact_ids": []any{}, "created_at": "2026-07-17T18:24:05Z"}}
			document["review_requests"] = []any{
				map[string]any{"id": one, "target_id": target, "issue_id": issueID, "target_issue_version": 1, "target_event_id": 0, "artifact_ids": []any{}, "status": "open", "supersedes_id": two, "created_at": "2026-07-17T18:24:06Z", "resolved_at": nil},
				map[string]any{"id": two, "target_id": target, "issue_id": issueID, "target_issue_version": 1, "target_event_id": 0, "artifact_ids": []any{}, "status": "open", "supersedes_id": one, "created_at": "2026-07-17T18:24:07Z", "resolved_at": nil},
			}
			document["review_outcomes"] = []any{}
			document["review_events"] = []any{}
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "SUPERSEDES_CYCLE", "$.review_requests[0].supersedes_id")
	})
}

func TestParseLogicalProjectImportPlanRejectsMismatchedReviewTargets(t *testing.T) {
	for _, field := range []string{"issue_id", "target_issue_version", "target_event_id", "artifact_ids", "artifact_order"} {
		t.Run(field, func(t *testing.T) {
			plan, err := domain.ParseLogicalProjectImportPlan(buildGatesDocument(nil))
			if err != nil {
				t.Fatal(err)
			}
			document := plan.Document
			request := &document.ReviewRequests[0]
			switch field {
			case "issue_id":
				request.IssueID = document.Issues[1].ID
			case "target_issue_version":
				request.TargetIssueVersion++
			case "target_event_id":
				request.TargetEventID++
			case "artifact_ids":
				id := ulid.Make().String()
				document.Artifacts = append(document.Artifacts, domain.LogicalArtifact{
					ID: id, IssueID: request.IssueID, Type: "file", URI: "evidence.txt", CreatedAt: document.ExportedAt,
				})
				request.ArtifactIDs = []string{id}
			case "artifact_order":
				first, second := ulid.Make().String(), ulid.Make().String()
				document.Artifacts = append(document.Artifacts,
					domain.LogicalArtifact{ID: first, IssueID: request.IssueID, Type: "file", URI: "first.txt", CreatedAt: document.ExportedAt},
					domain.LogicalArtifact{ID: second, IssueID: request.IssueID, Type: "file", URI: "second.txt", CreatedAt: document.ExportedAt},
				)
				document.ReviewTargets[0].ArtifactIDs = []string{first, second}
				request.ArtifactIDs = []string{second, first}
				field = "artifact_ids"
			}
			encoded, err := domain.MarshalLogicalProjectDocument(document)
			if err != nil {
				t.Fatal(err)
			}
			_, err = domain.ParseLogicalProjectImportPlan(encoded)
			assertDetail(t, err, "INCONSISTENT_REFERENCE", "$.review_requests[0]."+field)
		})
	}
}

func TestLogicalProjectReviewOutcomeAlias(t *testing.T) {
	makeDocument := func() domain.LogicalProjectDocument {
		t.Helper()
		plan, err := domain.ParseLogicalProjectImportPlan(buildGatesDocument(nil))
		if err != nil {
			t.Fatal(err)
		}
		d := plan.Document
		d.Extensions = nil
		d.Attempts[0].Kind = "review"
		d.ReviewOutcomes = []domain.LogicalReviewOutcome{{
			ID: d.Attempts[0].ID, AttemptID: d.Attempts[0].ID, RequestID: d.ReviewRequests[0].ID,
			Outcome: "approved", CreatedAt: *d.ReviewRequests[0].ResolvedAt,
		}}
		return d
	}
	parse := func(d domain.LogicalProjectDocument) error {
		t.Helper()
		wire, err := domain.MarshalLogicalProjectDocument(d)
		if err != nil {
			t.Fatal(err)
		}
		_, err = domain.ParseLogicalProjectImportPlan(wire)
		return err
	}
	for _, version := range []int{2, 3, 4} {
		d := makeDocument()
		d.Version = version
		if err := parse(d); err != nil {
			t.Fatalf("v%d rejected valid alias: %v", version, err)
		}
		d.ReviewOutcomes[0].ID = ulid.Make().String()
		if err := parse(d); err != nil {
			t.Fatalf("v%d rejected distinct outcome: %v", version, err)
		}
	}
	for _, tc := range []struct {
		name   string
		mutate func(*domain.LogicalProjectDocument)
	}{
		{"work", func(d *domain.LogicalProjectDocument) { d.Attempts[0].Kind = "work" }},
		{"interrupted", func(d *domain.LogicalProjectDocument) { d.Attempts[0].Status = "interrupted" }},
		{"other issue", func(d *domain.LogicalProjectDocument) { d.Attempts[0].IssueID = d.Issues[1].ID }},
		{"unresolved", func(d *domain.LogicalProjectDocument) { d.ReviewRequests[0].ResolvedAt = nil }},
		{"wrong resolution", func(d *domain.LogicalProjectDocument) { d.ReviewRequests[0].Status = "blocked" }},
		{"other entity", func(d *domain.LogicalProjectDocument) { d.ReviewOutcomes[0].ID = d.ReviewTargets[0].ID }},
		{"other attempt", func(d *domain.LogicalProjectDocument) {
			other := d.Attempts[0]
			other.ID = ulid.Make().String()
			d.Attempts = append(d.Attempts, other)
			d.ReviewOutcomes[0].ID = other.ID
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := makeDocument()
			tc.mutate(&d)
			assertDetail(t, parse(d), "DUPLICATE_ID", "$.review_outcomes[0].id")
		})
	}
	d := makeDocument()
	d.ReviewOutcomes = append(d.ReviewOutcomes, d.ReviewOutcomes[0])
	assertDetail(t, parse(d), "DUPLICATE_ID", "$.review_outcomes[1].id")
}

func TestParseLogicalProjectImportPlanAcceptsLegacyNullReviewArtifacts(t *testing.T) {
	plan, err := domain.ParseLogicalProjectImportPlan(buildGatesDocument(nil))
	if err != nil {
		t.Fatal(err)
	}
	plan.Document.ReviewTargets[0].ArtifactIDs = nil
	encoded, err := domain.MarshalLogicalProjectDocument(plan.Document)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := domain.ParseLogicalProjectImportPlan(encoded); err != nil {
		t.Fatalf("legacy null review artifacts rejected: %v", err)
	}
}

func TestParseLogicalProjectImportPlanSupersedesInvalidReferences(t *testing.T) {
	for _, tt := range []struct {
		name, entity, reference, code string
	}{
		{"missing decision", "decisions", "missing", "INVALID_REFERENCE"},
		{"self review", "review_requests", "self", "SUPERSEDES_SELF"},
		{"missing review", "review_requests", "missing", "INVALID_REFERENCE"},
		{"cross-scope review", "review_requests", "other", "INVALID_REFERENCE"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			payload := buildLogicalProjectDocument(func(document map[string]any) {
				issues := document["issues"].([]any)
				issue1, issue2 := issues[0].(map[string]any)["id"], issues[1].(map[string]any)["id"]
				one, two, missing := ulid.Make().String(), ulid.Make().String(), ulid.Make().String()
				target1, target2 := ulid.Make().String(), ulid.Make().String()
				reference := map[string]string{"self": one, "missing": missing, "other": two}[tt.reference]
				if tt.entity == "decisions" {
					document["decisions"] = []any{
						map[string]any{"id": one, "issue_id": issue1, "title": "One", "summary": "S", "content": "C", "status": "active", "supersedes_id": reference, "created_by_session_id": nil, "created_at": "2026-07-17T18:24:05Z"},
					}
					return
				}
				document["version"] = 2
				document["review_targets"] = []any{
					map[string]any{"id": target1, "issue_id": issue1, "issue_version": 1, "latest_event_id": 0, "artifact_ids": []any{}, "created_at": "2026-07-17T18:24:05Z"},
					map[string]any{"id": target2, "issue_id": issue2, "issue_version": 1, "latest_event_id": 0, "artifact_ids": []any{}, "created_at": "2026-07-17T18:24:05Z"},
				}
				document["review_requests"] = []any{
					map[string]any{"id": one, "target_id": target1, "issue_id": issue1, "target_issue_version": 1, "target_event_id": 0, "artifact_ids": []any{}, "status": "open", "supersedes_id": reference, "created_at": "2026-07-17T18:24:06Z", "resolved_at": nil},
					map[string]any{"id": two, "target_id": target2, "issue_id": issue2, "target_issue_version": 1, "target_event_id": 0, "artifact_ids": []any{}, "status": "open", "supersedes_id": nil, "created_at": "2026-07-17T18:24:06Z", "resolved_at": nil},
				}
			})
			_, err := domain.ParseLogicalProjectImportPlan(payload)
			assertDetail(t, err, tt.code, "$."+tt.entity+"[0].supersedes_id")
		})
	}
}

func TestParseLogicalProjectImportPlanValidationRules(t *testing.T) {
	t.Run("accepts null session references", func(t *testing.T) {
		payload := buildLogicalProjectDocument(nil)
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
	})

	t.Run("rejects non-null session references", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issues := document["issues"].([]any)
			issue := issues[0].(map[string]any)
			issue["created_by_session_id"] = ulid.Make().String()
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "UNSUPPORTED_SESSION_REFERENCE", "$.issues[0].created_by_session_id")
	})

	t.Run("rejects event session references", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			events := document["events"].([]any)
			event := events[0].(map[string]any)
			event["session_id"] = ulid.Make().String()
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "UNSUPPORTED_SESSION_REFERENCE", "$.events[0].session_id")
	})

	t.Run("accepts valid issue hierarchy", func(t *testing.T) {
		payload := buildLogicalProjectDocument(nil)
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
	})

	t.Run("rejects child issues that are not task or bug", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issues := document["issues"].([]any)
			issue := issues[1].(map[string]any)
			issue["type"] = "epic"
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "INVALID_PARENT", "$.issues[1].parent_id")
	})

	t.Run("rejects parent references to non-epic issues", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issues := document["issues"].([]any)
			issue := issues[1].(map[string]any)
			issue["parent_id"] = issue["id"]
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "INVALID_PARENT", "$.issues[1].parent_id")
	})

	t.Run("rejects epic parent references", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issues := document["issues"].([]any)
			issue := issues[0].(map[string]any)
			issue["parent_id"] = issues[1].(map[string]any)["id"]
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "INVALID_PARENT", "$.issues[0].parent_id")
	})

	t.Run("accepts unique label names", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			labels := document["labels"].([]any)
			labels = append(labels, map[string]any{
				"id":          ulid.Make().String(),
				"name":        "Beta",
				"description": nil,
				"created_at":  "2026-07-17T18:24:06Z",
			})
			document["labels"] = labels
		})
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
	})

	t.Run("rejects duplicate label names case-insensitively", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			labels := document["labels"].([]any)
			labels = append(labels, map[string]any{
				"id":          ulid.Make().String(),
				"name":        "alpha",
				"description": nil,
				"created_at":  "2026-07-17T18:24:06Z",
			})
			document["labels"] = labels
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "DUPLICATE_LABEL_NAME", "$.labels[1].name")
	})

	t.Run("accepts unique issue-label tuples", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issueLabels := document["issue_labels"].([]any)
			issues := document["issues"].([]any)
			labels := document["labels"].([]any)
			issueLabels = append(issueLabels, map[string]any{
				"issue_id": issues[1].(map[string]any)["id"],
				"label_id": labels[0].(map[string]any)["id"],
			})
			document["issue_labels"] = issueLabels
		})
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
	})

	t.Run("rejects duplicate issue-label tuples", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			issueLabels := document["issue_labels"].([]any)
			issues := document["issues"].([]any)
			labels := document["labels"].([]any)
			issueLabels = append(issueLabels, map[string]any{
				"issue_id": issues[1].(map[string]any)["id"],
				"label_id": labels[0].(map[string]any)["id"],
			})
			issueLabels = append(issueLabels, map[string]any{
				"issue_id": issues[1].(map[string]any)["id"],
				"label_id": labels[0].(map[string]any)["id"],
			})
			document["issue_labels"] = issueLabels
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "DUPLICATE_ISSUE_LABEL", "$.issue_labels[1]")
	})

	t.Run("accepts canonical relation ordering", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			relations := document["relations"].([]any)
			issues := document["issues"].([]any)
			relations = append(relations, map[string]any{
				"id":                    ulid.Make().String(),
				"source_issue_id":       issues[0].(map[string]any)["id"],
				"target_issue_id":       issues[1].(map[string]any)["id"],
				"type":                  "related_to",
				"created_by_session_id": nil,
				"created_at":            "2026-07-17T18:24:06Z",
			})
			document["relations"] = relations
		})
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
	})

	t.Run("rejects noncanonical related_to ordering", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			relations := document["relations"].([]any)
			issues := document["issues"].([]any)
			relations = append(relations, map[string]any{
				"id":                    ulid.Make().String(),
				"source_issue_id":       issues[1].(map[string]any)["id"],
				"target_issue_id":       issues[0].(map[string]any)["id"],
				"type":                  "related_to",
				"created_by_session_id": nil,
				"created_at":            "2026-07-17T18:24:06Z",
			})
			document["relations"] = relations
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "NONCANONICAL_RELATION", "$.relations[0].target_issue_id")
	})

	t.Run("rejects duplicate relation identities", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			relations := document["relations"].([]any)
			issues := document["issues"].([]any)
			relations = append(relations, map[string]any{
				"id":                    ulid.Make().String(),
				"source_issue_id":       issues[0].(map[string]any)["id"],
				"target_issue_id":       issues[1].(map[string]any)["id"],
				"type":                  "blocks",
				"created_by_session_id": nil,
				"created_at":            "2026-07-17T18:24:06Z",
			})
			relations = append(relations, map[string]any{
				"id":                    ulid.Make().String(),
				"source_issue_id":       issues[0].(map[string]any)["id"],
				"target_issue_id":       issues[1].(map[string]any)["id"],
				"type":                  "blocks",
				"created_by_session_id": nil,
				"created_at":            "2026-07-17T18:24:06Z",
			})
			document["relations"] = relations
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "DUPLICATE_RELATION", "$.relations[1]")
	})

	t.Run("accepts safe artifact URIs", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			artifacts := document["artifacts"].([]any)
			issues := document["issues"].([]any)
			artifacts = append(artifacts, map[string]any{
				"id":         ulid.Make().String(),
				"issue_id":   issues[1].(map[string]any)["id"],
				"attempt_id": nil,
				"type":       "file",
				"uri":        "docs/readme.md",
				"title":      nil,
				"metadata":   nil,
				"created_at": "2026-07-17T18:24:06Z",
			})
			document["artifacts"] = artifacts
		})
		if _, err := domain.ParseLogicalProjectImportPlan(payload); err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
	})

	t.Run("rejects traversing artifact paths", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			artifacts := document["artifacts"].([]any)
			issues := document["issues"].([]any)
			artifacts = append(artifacts, map[string]any{
				"id":         ulid.Make().String(),
				"issue_id":   issues[1].(map[string]any)["id"],
				"attempt_id": nil,
				"type":       "file",
				"uri":        "../outside.txt",
				"title":      nil,
				"metadata":   nil,
				"created_at": "2026-07-17T18:24:06Z",
			})
			document["artifacts"] = artifacts
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "INVALID_PATH", "$.artifacts[0].uri")
	})

	t.Run("rejects credentialed artifact URLs", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			artifacts := document["artifacts"].([]any)
			issues := document["issues"].([]any)
			artifacts = append(artifacts, map[string]any{
				"id":         ulid.Make().String(),
				"issue_id":   issues[1].(map[string]any)["id"],
				"attempt_id": nil,
				"type":       "url",
				"uri":        "https://user@example.com/path",
				"title":      nil,
				"metadata":   nil,
				"created_at": "2026-07-17T18:24:06Z",
			})
			document["artifacts"] = artifacts
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "INVALID_URL", "$.artifacts[0].uri")
	})
}

func TestParseLogicalProjectImportPlanRejectsMalformedJSONAndUnsupportedVersion(t *testing.T) {
	t.Run("rejects malformed JSON", func(t *testing.T) {
		_, err := domain.ParseLogicalProjectImportPlan([]byte(`{"format":"rhizome-logical-project","version":1`))
		assertDetail(t, err, "INVALID_JSON", "$")
	})

	t.Run("rejects unsupported versions", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 5
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDomainErrorDetail(t, err, domain.CodeUnsupportedFormatVersion, domain.CodeUnsupportedFormatVersion, "$.version")
	})
}

// ISSUE-215: the per-event `source` tag is a version 2 field. v1's key table
// is frozen and must keep rejecting it; v2 accepts it as optional and
// validates its value.
func TestParseLogicalProjectImportPlanEventSourceIsVersionGated(t *testing.T) {
	withEvent := func(version int, event map[string]any) []byte {
		return buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = version
			issues := document["issues"].([]any)
			base := map[string]any{
				"source_id":  1,
				"issue_id":   issues[0].(map[string]any)["id"],
				"event_type": "issue_created",
				"session_id": nil,
				"attempt_id": nil,
				"payload":    map[string]any{},
				"created_at": "2026-07-17T18:24:06Z",
			}
			for key, value := range event {
				base[key] = value
			}
			document["events"] = []any{base}
		})
	}

	t.Run("version 1 rejects the source key", func(t *testing.T) {
		_, err := domain.ParseLogicalProjectImportPlan(withEvent(1, map[string]any{"source": "review"}))
		assertDomainErrorDetail(t, err, domain.CodeUnsupportedField, domain.CodeUnsupportedField, "$.events[0].source")
	})

	t.Run("version 2 accepts a review source", func(t *testing.T) {
		plan, err := domain.ParseLogicalProjectImportPlan(withEvent(2, map[string]any{"source": "review"}))
		if err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
		if got := plan.Document.Events[0].Source; got != domain.LogicalEventSourceReview {
			t.Fatalf("event source = %q, want %q", got, domain.LogicalEventSourceReview)
		}
	})

	t.Run("version 2 treats an absent source as unset", func(t *testing.T) {
		plan, err := domain.ParseLogicalProjectImportPlan(withEvent(2, nil))
		if err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
		if got := plan.Document.Events[0].Source; got != "" {
			t.Fatalf("event source = %q, want empty (storage applies the 'issue' default)", got)
		}
	})

	t.Run("version 2 rejects an unknown source", func(t *testing.T) {
		_, err := domain.ParseLogicalProjectImportPlan(withEvent(2, map[string]any{"source": "gate"}))
		assertDetail(t, err, "INVALID_ENUM", "$.events[0].source")
	})
}

func TestParseLogicalProjectImportPlanRejectsBlockCyclesAndActiveAttempts(t *testing.T) {
	t.Run("rejects blocks cycles", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			relations := document["relations"].([]any)
			issues := document["issues"].([]any)
			relations = append(relations, map[string]any{
				"id":                    ulid.Make().String(),
				"source_issue_id":       issues[0].(map[string]any)["id"],
				"target_issue_id":       issues[1].(map[string]any)["id"],
				"type":                  "blocks",
				"created_by_session_id": nil,
				"created_at":            "2026-07-17T18:24:06Z",
			})
			relations = append(relations, map[string]any{
				"id":                    ulid.Make().String(),
				"source_issue_id":       issues[1].(map[string]any)["id"],
				"target_issue_id":       issues[0].(map[string]any)["id"],
				"type":                  "blocks",
				"created_by_session_id": nil,
				"created_at":            "2026-07-17T18:24:07Z",
			})
			document["relations"] = relations
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "BLOCKS_CYCLE", "$.relations")
	})

	t.Run("rejects active attempts", func(t *testing.T) {
		payload := buildLogicalProjectDocument(func(document map[string]any) {
			attempts := document["attempts"].([]any)
			attempts = append(attempts, map[string]any{
				"id":                        ulid.Make().String(),
				"issue_id":                  document["issues"].([]any)[0].(map[string]any)["id"],
				"session_id":                nil,
				"agent_label":               nil,
				"kind":                      "work",
				"status":                    "active",
				"issue_version_at_start":    1,
				"context_event_id_at_start": 0,
				"lease_expires_at":          "2026-07-17T18:24:07Z",
				"started_at":                "2026-07-17T18:24:07Z",
				"last_heartbeat_at":         "2026-07-17T18:24:07Z",
				"finished_at":               nil,
				"result_summary":            nil,
				"next_steps":                []any{},
				"verification":              []any{},
				"failure_reason_code":       nil,
				"interruption_reason_code":  nil,
				"reason_details":            nil,
			})
			document["attempts"] = attempts
		})
		_, err := domain.ParseLogicalProjectImportPlan(payload)
		assertDetail(t, err, "UNSUPPORTED_ACTIVE_ATTEMPT", "$.attempts[0].status")
	})
}

func TestParseLogicalProjectImportPlanStructuredArtifactReferences(t *testing.T) {
	for _, holder := range []string{"review_targets", "review_requests", "gate_evidence"} {
		for _, scenario := range []string{"same issue", "empty", "unknown", "wrong issue"} {
			t.Run(holder+"/"+scenario, func(t *testing.T) {
				plan, err := domain.ParseLogicalProjectImportPlan(buildGatesDocument(nil))
				if err != nil {
					t.Fatal(err)
				}
				document := plan.Document
				artifactID := ulid.Make().String()
				foreignArtifactID := ulid.Make().String()
				document.Artifacts = []domain.LogicalArtifact{
					{ID: artifactID, IssueID: document.Issues[0].ID, Type: "file", URI: "evidence.txt", CreatedAt: document.ExportedAt},
					{ID: foreignArtifactID, IssueID: document.Issues[1].ID, Type: "file", URI: "other.txt", CreatedAt: document.ExportedAt},
				}
				references := []string{artifactID, artifactID}
				wantCode := ""
				switch scenario {
				case "empty":
					references = []string{}
				case "unknown":
					references[1] = ulid.Make().String()
					wantCode = "INVALID_REFERENCE"
				case "wrong issue":
					references[1] = foreignArtifactID
					wantCode = "INCONSISTENT_REFERENCE"
				}
				path := "$." + holder + "[0].artifact_ids[1]"
				switch holder {
				case "review_targets":
					document.ReviewTargets[0].ArtifactIDs = references
					if scenario == "same issue" {
						document.ReviewRequests[0].ArtifactIDs = references
					}
				case "review_requests":
					document.ReviewRequests[0].ArtifactIDs = references
					if scenario == "same issue" {
						document.ReviewTargets[0].ArtifactIDs = references
					}
				case "gate_evidence":
					gates := plan.Gates
					gates.Evidence = append([]domain.LogicalGateEvidence(nil), gates.Evidence...)
					gates.Evidence[0].ArtifactIDs = references
					encoded, err := json.Marshal(gates)
					if err != nil {
						t.Fatal(err)
					}
					document.Extensions = map[string]json.RawMessage{domain.LogicalGatesExtensionKey: encoded}
					path = "$.extensions.gates.evidence[0].artifact_ids[1]"
				}
				encoded, err := domain.MarshalLogicalProjectDocument(document)
				if err != nil {
					t.Fatal(err)
				}
				_, err = domain.ParseLogicalProjectImportPlan(encoded)
				if wantCode != "" {
					assertDetail(t, err, wantCode, path)
				} else if err != nil {
					t.Fatalf("valid references rejected: %v", err)
				}
			})
		}
	}
}

func buildLogicalProjectDocumentWithNestedPayload(t *testing.T, wraps int) []byte {
	t.Helper()
	nested := "[]"
	for index := 0; index < wraps; index++ {
		nested = "[" + nested + "]"
	}
	return buildLogicalProjectDocument(func(document map[string]any) {
		document["events"].([]any)[0].(map[string]any)["payload"] = json.RawMessage(nested)
	})
}

func buildLogicalProjectDocument(mutator func(map[string]any)) []byte {
	projectID := ulid.Make().String()
	epicID := ulid.Make().String()
	taskID := ulid.Make().String()
	document := map[string]any{
		"format":      "rhizome-logical-project",
		"version":     1,
		"exported_at": "2026-07-17T18:24:06Z",
		"project":     map[string]any{"id": projectID, "name": nil, "instructions": nil, "created_at": "2026-07-17T18:24:06Z", "updated_at": "2026-07-17T18:24:06Z"},
		"issues": []any{
			map[string]any{
				"id":                    epicID,
				"type":                  "epic",
				"title":                 "Epic",
				"description":           nil,
				"acceptance_criteria":   nil,
				"status":                "ready",
				"priority":              "high",
				"parent_id":             nil,
				"blocked_reason":        nil,
				"created_by_session_id": nil,
				"created_at":            "2026-07-17T18:24:06Z",
				"updated_at":            "2026-07-17T18:24:06Z",
				"closed_at":             nil,
			},
			map[string]any{
				"id":                    taskID,
				"type":                  "task",
				"title":                 "Task",
				"description":           nil,
				"acceptance_criteria":   nil,
				"status":                "ready",
				"priority":              "high",
				"parent_id":             epicID,
				"blocked_reason":        nil,
				"created_by_session_id": nil,
				"created_at":            "2026-07-17T18:24:06Z",
				"updated_at":            "2026-07-17T18:24:06Z",
				"closed_at":             nil,
			},
		},
		"labels": []any{
			map[string]any{
				"id":          ulid.Make().String(),
				"name":        "Alpha",
				"description": nil,
				"created_at":  "2026-07-17T18:24:06Z",
			},
		},
		"issue_labels":  []any{},
		"relations":     []any{},
		"comments":      []any{},
		"decisions":     []any{},
		"attempts":      []any{},
		"attempt_notes": []any{},
		"artifacts":     []any{},
		"events":        []any{map[string]any{"source_id": 1, "issue_id": epicID, "event_type": "created", "session_id": nil, "attempt_id": nil, "payload": map[string]any{"kind": "created"}, "created_at": "2026-07-17T18:24:06Z"}},
	}
	if mutator != nil {
		mutator(document)
	}
	payload, err := json.Marshal(document)
	if err != nil {
		panic(err)
	}
	return payload
}

func assertDomainErrorDetail(t *testing.T, err error, wantDomainCode, wantCode, wantField string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected parse error")
	}
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) {
		t.Fatalf("ParseLogicalProjectImportPlan() error = %T, want *domain.Error", err)
	}
	if domainErr.Code != wantDomainCode {
		t.Fatalf("ParseLogicalProjectImportPlan() error code = %q, want %q", domainErr.Code, wantDomainCode)
	}
	if len(domainErr.Details) == 0 {
		t.Fatalf("ParseLogicalProjectImportPlan() error details = %v", domainErr.Details)
	}
	detail := domainErr.Details[0]
	if detail.Code != wantCode {
		t.Fatalf("ParseLogicalProjectImportPlan() error detail code = %q, want %q", detail.Code, wantCode)
	}
	if detail.Field != wantField {
		t.Fatalf("ParseLogicalProjectImportPlan() error detail field = %q, want %q", detail.Field, wantField)
	}
}

func assertDetail(t *testing.T, err error, wantCode, wantField string) {
	assertDomainErrorDetail(t, err, domain.CodeInvalidArgument, wantCode, wantField)
}

// TestParseLogicalProjectImportPlanIssueVersionIsVersionGated covers
// ISSUE-230 AC3/AC4: the issue version is a version 2 addition with the same
// per-version key-table gate events[].source has, and an absent one keeps
// version 1's meaning (every issue restores at version 1).
func TestParseLogicalProjectImportPlanIssueVersionIsVersionGated(t *testing.T) {
	withIssueVersion := func(documentVersion int, issueVersion any) []byte {
		return buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = documentVersion
			if issueVersion != nil {
				document["issues"].([]any)[0].(map[string]any)["version"] = issueVersion
			}
		})
	}

	t.Run("version 1 rejects the version key", func(t *testing.T) {
		_, err := domain.ParseLogicalProjectImportPlan(withIssueVersion(1, 4))
		assertDomainErrorDetail(t, err, domain.CodeUnsupportedField, domain.CodeUnsupportedField, "$.issues[0].version")
	})

	t.Run("version 2 carries the issue version", func(t *testing.T) {
		plan, err := domain.ParseLogicalProjectImportPlan(withIssueVersion(2, 4))
		if err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
		carried := plan.Document.Issues[0].Version
		if carried == nil || *carried != 4 {
			t.Fatalf("issue version = %v, want 4", carried)
		}
		if got := domain.LogicalIssueVersionForImport(carried); got != 4 {
			t.Fatalf("LogicalIssueVersionForImport() = %d, want 4", got)
		}
	})

	t.Run("an absent version restores at the default", func(t *testing.T) {
		plan, err := domain.ParseLogicalProjectImportPlan(withIssueVersion(2, nil))
		if err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
		if plan.Document.Issues[0].Version != nil {
			t.Fatalf("issue version = %v, want absent", plan.Document.Issues[0].Version)
		}
		if got := domain.LogicalIssueVersionForImport(nil); got != domain.DefaultLogicalIssueVersion {
			t.Fatalf("LogicalIssueVersionForImport(nil) = %d, want %d", got, domain.DefaultLogicalIssueVersion)
		}
	})

	t.Run("version 2 rejects a version below one", func(t *testing.T) {
		_, err := domain.ParseLogicalProjectImportPlan(withIssueVersion(2, 0))
		assertDetail(t, err, "INVALID", "$.issues[0].version")
	})
}

// TestParseLogicalProjectImportPlanRejectsCursorsAboveTheIssueVersion covers
// ISSUE-230 AC1: once a document states an issue's version, no frozen
// issue-version cursor may name a position the destination can never reach.
func TestParseLogicalProjectImportPlanRejectsCursorsAboveTheIssueVersion(t *testing.T) {
	reviewedDocument := func(issueVersion any, targetIssueVersion, requestIssueVersion, attemptIssueVersion int) []byte {
		return buildLogicalProjectDocument(func(document map[string]any) {
			document["version"] = 2
			issue := document["issues"].([]any)[0].(map[string]any)
			if issueVersion != nil {
				issue["version"] = issueVersion
			}
			issueID := issue["id"]
			attemptID := ulid.Make().String()
			targetID := ulid.Make().String()
			document["attempts"] = []any{map[string]any{
				"id": attemptID, "issue_id": issueID, "session_id": nil, "agent_label": nil,
				"kind": "review", "status": "completed",
				"issue_version_at_start": attemptIssueVersion, "context_event_id_at_start": 0,
				"lease_expires_at": "2026-07-17T18:24:07Z", "started_at": "2026-07-17T18:24:07Z",
				"last_heartbeat_at": "2026-07-17T18:24:07Z", "finished_at": "2026-07-17T18:24:08Z",
				"result_summary": nil, "next_steps": []any{}, "verification": []any{},
				"failure_reason_code": nil, "interruption_reason_code": nil, "reason_details": nil,
			}}
			document["review_targets"] = []any{map[string]any{
				"id": targetID, "issue_id": issueID, "issue_version": targetIssueVersion,
				"latest_event_id": 0, "artifact_ids": []any{}, "created_at": "2026-07-17T18:24:07Z",
			}}
			document["review_requests"] = []any{map[string]any{
				"id": ulid.Make().String(), "target_id": targetID, "issue_id": issueID,
				"target_issue_version": requestIssueVersion, "target_event_id": 0,
				"artifact_ids": []any{}, "status": "open", "supersedes_id": nil,
				"created_at": "2026-07-17T18:24:08Z", "resolved_at": nil,
			}}
		})
	}

	t.Run("a consistent document is accepted", func(t *testing.T) {
		if _, err := domain.ParseLogicalProjectImportPlan(reviewedDocument(3, 3, 3, 2)); err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
	})

	t.Run("rejects a review target above the issue version", func(t *testing.T) {
		_, err := domain.ParseLogicalProjectImportPlan(reviewedDocument(2, 3, 2, 2))
		assertDetail(t, err, "INCONSISTENT_ISSUE_VERSION", "$.review_targets[0].issue_version")
	})

	t.Run("rejects a review request above the issue version", func(t *testing.T) {
		_, err := domain.ParseLogicalProjectImportPlan(reviewedDocument(2, 2, 3, 2))
		assertDetail(t, err, "INCONSISTENT_ISSUE_VERSION", "$.review_requests[0].target_issue_version")
	})

	t.Run("rejects an attempt above the issue version", func(t *testing.T) {
		_, err := domain.ParseLogicalProjectImportPlan(reviewedDocument(2, 2, 2, 3))
		assertDetail(t, err, "INCONSISTENT_ISSUE_VERSION", "$.attempts[0].issue_version_at_start")
	})

	t.Run("a document that states no issue version keeps its cursors", func(t *testing.T) {
		// The documented fallback: a pre-ISSUE-230 document imported before
		// and must keep importing, stale cursors and all.
		if _, err := domain.ParseLogicalProjectImportPlan(reviewedDocument(nil, 3, 3, 3)); err != nil {
			t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
		}
	})
}

func buildSlice1BenchDocument() []byte {
	const extraIssues = 80
	return buildLogicalProjectDocument(func(document map[string]any) {
		document["version"] = 2
		issues := document["issues"].([]any)
		baseIssue := issues[1].(map[string]any)
		baseID := baseIssue["id"].(string)
		prevID := baseID
		relations := make([]any, 0, extraIssues)
		for i := 0; i < extraIssues; i++ {
			id := ulid.Make().String()
			issues = append(issues, map[string]any{
				"id": id, "type": "task", "title": "Chain task", "description": "bench",
				"acceptance_criteria": nil, "status": "ready", "blocked_reason": nil,
				"priority": "medium", "parent_id": nil, "created_by_session_id": nil,
				"created_at": "2026-07-17T18:24:05Z", "updated_at": "2026-07-17T18:24:05Z",
				"closed_at": nil,
			})
			relations = append(relations, map[string]any{
				"id": ulid.Make().String(), "source_issue_id": prevID, "target_issue_id": id,
				"type": "blocks", "created_by_session_id": nil, "created_at": "2026-07-17T18:24:06Z",
			})
			prevID = id
		}
		document["issues"] = issues
		document["relations"] = relations
		attemptID := ulid.Make().String()
		document["attempts"] = []any{map[string]any{
			"id": attemptID, "issue_id": baseID, "session_id": nil, "agent_label": nil,
			"kind": "work", "status": "completed", "issue_version_at_start": 1,
			"context_event_id_at_start": 0, "lease_expires_at": "2026-07-17T18:24:07Z",
			"started_at": "2026-07-17T18:24:07Z", "last_heartbeat_at": "2026-07-17T18:24:07Z",
			"finished_at": "2026-07-17T18:24:08Z", "result_summary": nil,
			"next_steps": []any{}, "verification": []any{},
			"failure_reason_code": nil, "interruption_reason_code": nil, "reason_details": nil,
		}}
		reservations := make([]any, 0, 20)
		for i := 0; i < 20; i++ {
			reservations = append(reservations, map[string]any{
				"id": ulid.Make().String(), "issue_id": baseID, "attempt_id": attemptID,
				"kind": "file", "display_value": "src/main.go", "comparison_value": "src/main.go",
				"normalized_json": map[string]any{"kind": "file", "segments": []any{"src", "main.go"}},
				"status": "released", "created_at": "2026-07-17T18:24:07Z",
				"released_at": "2026-07-17T18:24:08Z", "release_reason": "completed",
			})
		}
		policies := make([]any, 0, 10)
		for i := 0; i < 10; i++ {
			policyID := ulid.Make().String()
			policies = append(policies, map[string]any{
				"id":            policyID,
				"selector_json": map[string]any{"issue_types": []any{"task"}},
				"requirements_json": []any{map[string]any{
					"key": "impl", "kind": "attempt_evidence", "evidence_key": "impl",
				}},
				"status": "active", "version": 1,
				"created_at": "2026-07-17T18:24:07Z", "updated_at": "2026-07-17T18:24:07Z",
			})
		}
		document["review_targets"] = []any{}
		document["review_requests"] = []any{}
		document["review_outcomes"] = []any{}
		document["review_events"] = []any{}
		document["extensions"] = map[string]any{
			domain.LogicalReservationsExtensionKey: map[string]any{"version": 1, "records": reservations},
			domain.LogicalGatesExtensionKey: map[string]any{
				"version": 1, "policies": policies, "policy_events": []any{},
				"attempt_snapshots": []any{}, "review_target_snapshots": []any{},
				"evidence": []any{}, "evidence_events": []any{}, "review_approvals": []any{},
			},
		}
	})
}

func BenchmarkMatchWorkflowPolicies(b *testing.B) {
	policies := make([]domain.WorkflowPolicy, 0, 40)
	for i := 0; i < 40; i++ {
		policies = append(policies, domain.WorkflowPolicy{
			ID:     ulid.Make().String(),
			Status: domain.PolicyStatusActive,
			Selector: domain.PolicySelector{
				IssueTypes: []domain.Type{domain.TypeTask},
				LabelsAll:  []string{"backend", "security", "api"},
			},
			Requirements: []domain.PolicyRequirement{{PolicyID: ulid.Make().String(), Key: "req", Kind: domain.RequirementKindIssueFieldNonblank, Field: "acceptance_criteria"}},
		})
	}
	labels := []string{"Backend", "Security", "API", "Perf", "SQLite", "MCP", "CLI", "Docs"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = domain.MatchWorkflowPolicies(policies, domain.TypeTask, labels)
	}
}

func BenchmarkLogicalProjectImportPlanAndIDs(b *testing.B) {
	payload := buildSlice1BenchDocument()
	gen := func() (string, error) { return ulid.Make().String(), nil }
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		plan, err := domain.ParseLogicalProjectImportPlan(payload)
		if err != nil {
			b.Fatalf("parse failed: %#v", err)
		}
		if _, err := domain.NewLogicalProjectImportDestinationIDs(plan, gen); err != nil {
			b.Fatal(err)
		}
	}
}

func TestParseLogicalProjectImportPlanStripsDecodedExtensions(t *testing.T) {
	plan, err := domain.ParseLogicalProjectImportPlan(buildSlice1BenchDocument())
	if err != nil {
		t.Fatalf("ParseLogicalProjectImportPlan() error = %v", err)
	}
	if len(plan.Reservations) != 20 {
		t.Fatalf("plan.Reservations len = %d, want 20", len(plan.Reservations))
	}
	if len(plan.Gates.Policies) != 10 {
		t.Fatalf("plan.Gates.Policies len = %d, want 10", len(plan.Gates.Policies))
	}
	if _, hasRaw := plan.Document.Extensions[domain.LogicalReservationsExtensionKey]; hasRaw {
		t.Fatal("plan.Document.Extensions retained raw reservations key")
	}
	if _, hasRaw := plan.Document.Extensions[domain.LogicalGatesExtensionKey]; hasRaw {
		t.Fatal("plan.Document.Extensions retained raw gates key")
	}
	if plan.DryRun.Counts.Reservations != len(plan.Reservations) || plan.DryRun.Counts.WorkflowPolicies != len(plan.Gates.Policies) {
		t.Fatalf("dry-run counts mismatch: %+v", plan.DryRun.Counts)
	}
}
