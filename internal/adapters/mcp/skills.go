package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	segmentiojson "github.com/segmentio/encoding/json"
)

const (
	skillsExtensionName = "io.modelcontextprotocol/skills"
	skillsProtocolFloor = "2026-07-28"
)

type skillsListParams struct {
	sdkmcp.ParamsBase
	Cursor json.RawMessage `json:"cursor,omitempty"`
}

type skillsGetParams struct {
	sdkmcp.ParamsBase
	URI json.RawMessage `json:"uri"`
}

func (p *skillsListParams) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' {
		// Non-object params cannot carry the required modern request metadata.
		*p = skillsListParams{}
		return nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return err
	}
	*p = skillsListParams{}
	if cursor, ok := object["cursor"]; ok {
		p.Cursor = cursor
	}
	p.SetMeta(decodeSkillsMeta(data))
	return nil
}

func (p *skillsGetParams) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' {
		*p = skillsGetParams{}
		return nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return err
	}
	*p = skillsGetParams{}
	if uri, ok := object["uri"]; ok {
		p.URI = uri
	}
	p.SetMeta(decodeSkillsMeta(data))
	return nil
}

func decodeSkillsMeta(data []byte) sdkmcp.Meta {
	// Match the pinned SDK's metadata extraction: public Segmentio Parse,
	// exact field names, and the SDK's anonymous Meta shape.
	var extracted struct {
		Meta sdkmcp.Meta `json:"_meta"`
	}
	if _, err := segmentiojson.Parse(data, &extracted, segmentiojson.DontMatchCaseInsensitiveStructFields); err != nil {
		return nil
	}
	return extracted.Meta
}

type skillsListResult struct {
	sdkmcp.ResultBase
	sdkmcp.Cacheable
	ResultType string  `json:"resultType"`
	Skills     []Skill `json:"skills"`
}

type skillsGetResult struct {
	sdkmcp.ResultBase
	sdkmcp.Cacheable
	ResultType string `json:"resultType"`
	Skill      Skill  `json:"skill"`
}

func registerSkills(server *sdkmcp.Server, catalog *SkillCatalog) error {
	if err := sdkmcp.AddReceivingCustomMethod(server, "skills/list",
		func(_ context.Context, _ *sdkmcp.ServerSession, params *skillsListParams) (*skillsListResult, error) {
			if params == nil || !skillModernParams(params) {
				return nil, &jsonrpc.Error{
					Code:    jsonrpc.CodeMethodNotFound,
					Message: "skills/list is not supported by the legacy protocol",
				}
			}
			if len(params.Cursor) != 0 {
				var cursor string
				rawCursor := bytes.TrimSpace(params.Cursor)
				if len(rawCursor) == 0 || rawCursor[0] != '"' || json.Unmarshal(rawCursor, &cursor) != nil || cursor != "" {
					return nil, &jsonrpc.Error{
						Code:    jsonrpc.CodeInvalidParams,
						Message: "skills/list cursor must be empty",
					}
				}
			}
			return &skillsListResult{
				Cacheable:  sdkmcp.Cacheable{TTLMs: 0, CacheScope: "public"},
				ResultType: "complete",
				Skills:     catalog.List(),
			}, nil
		}); err != nil {
		return err
	}

	if err := sdkmcp.AddReceivingCustomMethod(server, "skills/get",
		func(_ context.Context, _ *sdkmcp.ServerSession, params *skillsGetParams) (*skillsGetResult, error) {
			if params == nil || !skillModernParams(params) {
				return nil, &jsonrpc.Error{
					Code:    jsonrpc.CodeMethodNotFound,
					Message: "skills/get is not supported by the legacy protocol",
				}
			}
			var uri string
			rawURI := bytes.TrimSpace(params.URI)
			if len(rawURI) == 0 || rawURI[0] != '"' || json.Unmarshal(rawURI, &uri) != nil {
				return nil, &jsonrpc.Error{
					Code:    jsonrpc.CodeInvalidParams,
					Message: "unknown skill URI",
				}
			}
			skill, ok := catalog.Get(uri)
			if !ok {
				return nil, &jsonrpc.Error{
					Code:    jsonrpc.CodeInvalidParams,
					Message: "unknown skill URI",
				}
			}
			return &skillsGetResult{
				Cacheable:  sdkmcp.Cacheable{TTLMs: 0, CacheScope: "public"},
				ResultType: "complete",
				Skill:      skill,
			}, nil
		}); err != nil {
		return err
	}
	return nil
}

func skillsReceivingMiddleware(catalog *SkillCatalog) sdkmcp.Middleware {
	return func(next sdkmcp.MethodHandler) sdkmcp.MethodHandler {
		return func(ctx context.Context, method string, request sdkmcp.Request) (sdkmcp.Result, error) {
			switch method {
			case "initialize":
				result, err := next(ctx, method, request)
				if err != nil {
					return result, err
				}
				initialize, ok := result.(*sdkmcp.InitializeResult)
				if !ok {
					return result, nil
				}
				cloned := *initialize
				if initialize.Capabilities != nil {
					capabilities := *initialize.Capabilities
					capabilities.Extensions = maps.Clone(initialize.Capabilities.Extensions)
					delete(capabilities.Extensions, skillsExtensionName)
					if len(capabilities.Extensions) == 0 {
						capabilities.Extensions = nil
					}
					cloned.Capabilities = &capabilities
				}
				return &cloned, nil

			case "resources/read":
				read, ok := request.(*sdkmcp.ReadResourceRequest)
				if ok && read != nil && read.Params != nil && strings.HasPrefix(read.Params.URI, "skill://") {
					if !skillModernParams(read.Params) {
						return nil, &jsonrpc.Error{
							Code:    jsonrpc.CodeInvalidParams,
							Message: "Skill resources require a supported modern protocol",
						}
					}
					file, found := catalog.Read(read.Params.URI)
					if !found {
						return nil, sdkmcp.ResourceNotFoundError(read.Params.URI)
					}
					return &sdkmcp.ReadResourceResult{
						Cacheable: sdkmcp.Cacheable{TTLMs: 0, CacheScope: "public"},
						Contents: []*sdkmcp.ResourceContents{{
							URI:      file.URI,
							MIMEType: file.MIMEType,
							Text:     string(file.Data),
						}},
					}, nil
				}
			}
			return next(ctx, method, request)
		}
	}
}

func skillModernParams(params sdkmcp.Params) bool {
	if params == nil {
		return false
	}
	meta := params.GetMeta()
	if meta == nil {
		return false
	}
	protocol, ok := meta[sdkmcp.MetaKeyProtocolVersion].(string)
	if !ok || protocol < skillsProtocolFloor || !slices.Contains(sdkmcp.SupportedProtocolVersions(), protocol) {
		return false
	}
	capabilities, exists := meta[sdkmcp.MetaKeyClientCapabilities]
	if !exists || capabilities == nil {
		return false
	}
	switch capabilities.(type) {
	case map[string]any, *sdkmcp.ClientCapabilities, sdkmcp.ClientCapabilities:
		return true
	default:
		return false
	}
}
