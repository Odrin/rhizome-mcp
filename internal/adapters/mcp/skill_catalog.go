package mcp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const (
	skillURIPrefix = "skill://"
	maxSkillFiles  = 512
	maxSkillBytes  = int64(16 << 20)
)

var approvedSkillPaths = []string{
	"rhizome-task-workflow/SKILL.md",
	"rhizome-task-workflow/references/agent-workflow.md",
	"rhizome-task-workflow/references/issue-lifecycle.md",
	"rhizome-task-workflow/references/multi-agent-handoff.md",
	"rhizome-execution-plan/SKILL.md",
	"rhizome-execution-plan/references/execution-note.md",
	"rhizome-execution-plan/references/plan-map.md",
	"rhizome-execution-plan/references/routing.md",
	"rhizome-execution-plan/scripts/plan_snapshot.py",
}

type SkillResource struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

type Skill struct {
	URI         string          `json:"uri"`
	Frontmatter map[string]any  `json:"frontmatter"`
	Resources   []SkillResource `json:"resources"`
}

type SkillFile struct {
	URI      string
	MIMEType string
	Data     []byte
}

type SkillCatalog struct {
	skills []Skill
	byURI  map[string]Skill
	files  map[string]SkillFile
}

func NewSkillCatalog(source fs.FS) (*SkillCatalog, error) {
	if source == nil {
		return nil, fmt.Errorf("skill catalog: nil filesystem")
	}

	found := make(map[string][]byte, len(approvedSkillPaths))
	for _, relativePath := range approvedSkillPaths {
		raw, err := fs.ReadFile(source, relativePath)
		if err != nil {
			return nil, fmt.Errorf("skill catalog: read %q: %w", relativePath, err)
		}
		if !utf8.Valid(raw) {
			return nil, fmt.Errorf("skill catalog: invalid UTF-8 in %q", relativePath)
		}
		found[relativePath] = raw
	}

	skillsByName := []string{"rhizome-execution-plan", "rhizome-task-workflow"}
	catalog := &SkillCatalog{
		skills: make([]Skill, 0, len(skillsByName)),
		byURI:  make(map[string]Skill),
		files:  make(map[string]SkillFile),
	}

	for _, skillName := range skillsByName {
		prefix := skillName + "/"
		resourcePaths := make([]string, 0, maxSkillFiles)
		totalBytes := int64(0)
		for relativePath, raw := range found {
			if strings.HasPrefix(relativePath, prefix) {
				resourcePaths = append(resourcePaths, relativePath)
				totalBytes += int64(len(raw))
			}
		}
		if len(resourcePaths) > maxSkillFiles {
			return nil, fmt.Errorf("skill catalog: skill %q has %d files, maximum is %d", skillName, len(resourcePaths), maxSkillFiles)
		}
		if totalBytes > maxSkillBytes {
			return nil, fmt.Errorf("skill catalog: skill %q exceeds 16 MiB", skillName)
		}

		sort.Strings(resourcePaths)
		resources := make([]SkillResource, 0, len(resourcePaths))
		for _, relativePath := range resourcePaths {
			raw := found[relativePath]
			uri := skillURIPrefix + relativePath
			sum := sha256.Sum256(raw)
			resources = append(resources, SkillResource{
				URI:    uri,
				Digest: "sha256:" + hex.EncodeToString(sum[:]),
				Size:   int64(len(raw)),
			})
			catalog.files[uri] = SkillFile{
				URI:      uri,
				MIMEType: mimeForPath(relativePath),
				Data:     append([]byte(nil), raw...),
			}
		}
		sort.Slice(resources, func(i, j int) bool {
			return resources[i].URI < resources[j].URI
		})

		skillFilePath := prefix + "SKILL.md"
		rawSkillFile, ok := found[skillFilePath]
		if !ok {
			return nil, fmt.Errorf("skill catalog: missing asset %q", skillFilePath)
		}
		frontmatter, err := parseSkillFrontmatter(rawSkillFile, skillName)
		if err != nil {
			return nil, fmt.Errorf("skill catalog: %s: %w", skillName, err)
		}

		skillURI := skillURIPrefix + skillFilePath
		skill := Skill{
			URI:         skillURI,
			Frontmatter: frontmatter,
			Resources:   resources,
		}
		catalog.skills = append(catalog.skills, skill)
		catalog.byURI[skillURI] = skill
	}

	sort.Slice(catalog.skills, func(i, j int) bool {
		return catalog.skills[i].URI < catalog.skills[j].URI
	})
	return catalog, nil
}

func (catalog *SkillCatalog) List() []Skill {
	if catalog == nil {
		return nil
	}
	result := make([]Skill, len(catalog.skills))
	for i := range catalog.skills {
		result[i] = cloneSkill(catalog.skills[i])
	}
	return result
}

func (catalog *SkillCatalog) Get(uri string) (Skill, bool) {
	if catalog == nil {
		return Skill{}, false
	}
	skill, ok := catalog.byURI[uri]
	if !ok {
		return Skill{}, false
	}
	return cloneSkill(skill), true
}

func (catalog *SkillCatalog) Read(uri string) (SkillFile, bool) {
	if catalog == nil {
		return SkillFile{}, false
	}
	file, ok := catalog.files[uri]
	if !ok {
		return SkillFile{}, false
	}
	return SkillFile{
		URI:      file.URI,
		MIMEType: file.MIMEType,
		Data:     append([]byte(nil), file.Data...),
	}, true
}

func mimeForPath(relativePath string) string {
	if strings.HasSuffix(relativePath, ".py") {
		return "text/x-python"
	}
	if strings.HasSuffix(relativePath, ".md") {
		return "text/markdown"
	}
	return "application/octet-stream"
}

func parseSkillFrontmatter(raw []byte, parentName string) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("malformed frontmatter")
	}
	lines := bytes.Split(raw, []byte{'\n'})
	if len(lines) == 0 {
		return nil, fmt.Errorf("malformed frontmatter")
	}
	opening := strings.TrimSuffix(string(lines[0]), "\r")
	if opening != "---" {
		return nil, fmt.Errorf("malformed frontmatter: missing opening delimiter")
	}

	closingIndex := -1
	for i := 1; i < len(lines); i++ {
		line := strings.TrimSuffix(string(lines[i]), "\r")
		if line == "---" {
			closingIndex = i
			break
		}
	}
	if closingIndex < 0 {
		return nil, fmt.Errorf("malformed frontmatter: missing closing delimiter")
	}

	yamlBytes := bytes.Join(lines[1:closingIndex], []byte{'\n'})
	decoder := yaml.NewDecoder(bytes.NewReader(yamlBytes))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		if err == io.EOF {
			return nil, fmt.Errorf("malformed frontmatter")
		}
		return nil, fmt.Errorf("malformed frontmatter: %w", err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		if err != nil {
			return nil, fmt.Errorf("malformed frontmatter: %w", err)
		}
		return nil, fmt.Errorf("malformed frontmatter: multiple YAML documents")
	}
	if document.Kind != yaml.DocumentNode || len(document.Content) != 1 {
		return nil, fmt.Errorf("malformed frontmatter")
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("malformed frontmatter: root must be a mapping")
	}
	if err := validateYAMLNode(root, make(map[*yaml.Node]bool)); err != nil {
		return nil, err
	}

	var frontmatter map[string]any
	if err := root.Decode(&frontmatter); err != nil {
		return nil, fmt.Errorf("malformed frontmatter: %w", err)
	}
	normalized, err := normalizeJSONCompatible(frontmatter)
	if err != nil {
		return nil, err
	}
	frontmatter = normalized.(map[string]any)

	name, ok := frontmatter["name"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid or absent name")
	}
	if !validSkillName(name) {
		return nil, fmt.Errorf("invalid name %q", name)
	}
	if name != parentName {
		return nil, fmt.Errorf("name %q does not match parent skill %q", name, parentName)
	}

	description, ok := frontmatter["description"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid or absent description")
	}
	descriptionLength := utf8.RuneCountInString(description)
	if strings.TrimSpace(description) == "" || descriptionLength > 1024 {
		return nil, fmt.Errorf("invalid description")
	}

	return frontmatter, nil
}

func validateYAMLNode(node *yaml.Node, active map[*yaml.Node]bool) error {
	if node == nil {
		return fmt.Errorf("malformed YAML")
	}
	if active[node] {
		return fmt.Errorf("malformed YAML: alias cycle")
	}

	switch node.Kind {
	case yaml.DocumentNode:
		for _, child := range node.Content {
			if err := validateYAMLNode(child, active); err != nil {
				return err
			}
		}
	case yaml.MappingNode:
		active[node] = true
		defer delete(active, node)
		seen := make(map[string]struct{})
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i]
			value := node.Content[i+1]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
				return fmt.Errorf("malformed YAML: mapping key must be a string")
			}
			if _, duplicate := seen[key.Value]; duplicate {
				return fmt.Errorf("malformed YAML: duplicate key %q", key.Value)
			}
			seen[key.Value] = struct{}{}
			if err := validateYAMLNode(value, active); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		active[node] = true
		defer delete(active, node)
		for _, child := range node.Content {
			if err := validateYAMLNode(child, active); err != nil {
				return err
			}
		}
	case yaml.AliasNode:
		if node.Alias == nil {
			return fmt.Errorf("malformed YAML: unresolved alias")
		}
		if err := validateYAMLNode(node.Alias, active); err != nil {
			return err
		}
	case yaml.ScalarNode:
		switch node.Tag {
		case "!!timestamp", "!!binary":
			return fmt.Errorf("malformed YAML: value type %s is not JSON-compatible", strings.TrimPrefix(node.Tag, "!!"))
		case "!!float":
			var value float64
			if err := node.Decode(&value); err != nil {
				return fmt.Errorf("malformed YAML: invalid float: %w", err)
			}
			if math.IsInf(value, 0) || math.IsNaN(value) {
				return fmt.Errorf("malformed YAML: non-finite float")
			}
		case "!!null", "!!bool", "!!int", "!!str":
			// JSON-compatible scalar types.
		default:
			return fmt.Errorf("malformed YAML: scalar tag %s is not JSON-compatible", node.Tag)
		}
	}
	return nil
}

func normalizeJSONCompatible(value any) (any, error) {
	switch value := value.(type) {
	case nil, bool, string:
		return value, nil
	case int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, float32, float64:
		if floatValue, ok := value.(float64); ok && (math.IsInf(floatValue, 0) || math.IsNaN(floatValue)) {
			return nil, fmt.Errorf("malformed frontmatter: non-finite number")
		}
		if floatValue, ok := value.(float32); ok && (math.IsInf(float64(floatValue), 0) || math.IsNaN(float64(floatValue))) {
			return nil, fmt.Errorf("malformed frontmatter: non-finite number")
		}
		return value, nil
	case map[string]any:
		result := make(map[string]any, len(value))
		for key, child := range value {
			normalized, err := normalizeJSONCompatible(child)
			if err != nil {
				return nil, err
			}
			result[key] = normalized
		}
		return result, nil
	case []any:
		result := make([]any, len(value))
		for i, child := range value {
			normalized, err := normalizeJSONCompatible(child)
			if err != nil {
				return nil, err
			}
			result[i] = normalized
		}
		return result, nil
	default:
		return nil, fmt.Errorf("malformed frontmatter: value type %T is not JSON-compatible", value)
	}
}

func validSkillName(name string) bool {
	if len(name) < 1 || len(name) > 64 {
		return false
	}
	if name[0] == '-' || name[len(name)-1] == '-' {
		return false
	}
	previousHyphen := false
	for i := 0; i < len(name); i++ {
		character := name[i]
		if character == '-' {
			if previousHyphen {
				return false
			}
			previousHyphen = true
			continue
		}
		previousHyphen = false
		if (character < 'a' || character > 'z') && (character < '0' || character > '9') {
			return false
		}
	}
	return true
}

func cloneSkill(skill Skill) Skill {
	return Skill{
		URI:         skill.URI,
		Frontmatter: cloneJSONMap(skill.Frontmatter),
		Resources:   append([]SkillResource(nil), skill.Resources...),
	}
}

func cloneJSONMap(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	result := make(map[string]any, len(source))
	for key, value := range source {
		result[key] = cloneJSONValue(value)
	}
	return result
}

func cloneJSONValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return cloneJSONMap(value)
	case []any:
		result := make([]any, len(value))
		for i, child := range value {
			result[i] = cloneJSONValue(child)
		}
		return result
	default:
		return value
	}
}
