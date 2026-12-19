//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestIntegrationConnectClaudeCreatesConfig(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)

	output := runIntegrationCommand(t, env, "--data-root", env.dataRoot, "connect", "claude")

	mcpJSONPath := filepath.Join(env.repository, ".mcp.json")
	if _, err := os.Stat(mcpJSONPath); err != nil {
		t.Fatalf(".mcp.json was not created: %v", err)
	}

	data, err := os.ReadFile(mcpJSONPath)
	if err != nil {
		t.Fatalf("read .mcp.json: %v", err)
	}

	var config map[string]interface{}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("parse .mcp.json: %v", err)
	}

	servers, ok := config["mcpServers"].(map[string]interface{})
	if !ok {
		t.Fatalf("mcpServers is not a map")
	}

	rhizome, ok := servers["rhizome-mcp"].(map[string]interface{})
	if !ok {
		t.Fatalf("rhizome-mcp entry is not a map")
	}

	if rhizome["type"] != "stdio" {
		t.Errorf("type = %v, want stdio", rhizome["type"])
	}

	command, ok := rhizome["command"].(string)
	if !ok || command == "" {
		t.Errorf("command is empty or not a string: %v", rhizome["command"])
	}

	if !filepath.IsAbs(command) {
		t.Errorf("command is not an absolute path: %s", command)
	}

	args, ok := rhizome["args"].([]interface{})
	wantArgs := []interface{}{"serve", "--project-root", env.repository, "--data-root", env.dataRoot}
	if !ok || !reflect.DeepEqual(args, wantArgs) {
		t.Errorf("args = %v, want %v", rhizome["args"], wantArgs)
	}

	_ = output
}

func TestIntegrationConnectClaudePrintDoesNotWrite(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)

	runIntegrationCommand(t, env, "--data-root", env.dataRoot, "connect", "claude", "--print")

	mcpJSONPath := filepath.Join(env.repository, ".mcp.json")
	if _, err := os.Stat(mcpJSONPath); err == nil {
		t.Fatalf(".mcp.json should not exist after --print")
	}
}

func TestIntegrationConnectClaudeIdempotent(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)

	runIntegrationCommand(t, env, "--data-root", env.dataRoot, "connect", "claude")

	mcpJSONPath := filepath.Join(env.repository, ".mcp.json")
	firstData, err := os.ReadFile(mcpJSONPath)
	if err != nil {
		t.Fatalf("read .mcp.json first time: %v", err)
	}

	_, stderr, err := runIntegrationCommandWithEnv(t, env.repository, nil, "--data-root", env.dataRoot, "connect", "claude")
	if err != nil {
		if expectedWindowsAuditRefusal(t, mcpJSONPath, firstData, stderr) {
			return
		}
		t.Fatalf("second connect failed: %v\nstderr:\n%s", err, stderr)
	}

	secondData, err := os.ReadFile(mcpJSONPath)
	if err != nil {
		t.Fatalf("read .mcp.json second time: %v", err)
	}

	if !bytes.Equal(firstData, secondData) {
		t.Errorf("file changed on second run:\nfirst:\n%s\nsecond:\n%s", string(firstData), string(secondData))
	}
}

func TestIntegrationConnectClaudePreservesOtherEntries(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)

	mcpJSONPath := filepath.Join(env.repository, ".mcp.json")
	initialConfig := map[string]interface{}{
		"mcpServers": map[string]interface{}{
			"other-server": map[string]interface{}{
				"type":    "stdio",
				"command": "other",
				"args":    []string{"run"},
			},
		},
		"otherKey": "value",
	}
	initialData, _ := json.MarshalIndent(initialConfig, "", "  ")
	if err := os.WriteFile(mcpJSONPath, initialData, 0o644); err != nil {
		t.Fatalf("write initial config: %v", err)
	}

	_, stderr, err := runIntegrationCommandWithEnv(t, env.repository, nil, "--data-root", env.dataRoot, "connect", "claude")
	if err != nil {
		if expectedWindowsAuditRefusal(t, mcpJSONPath, initialData, stderr) {
			return
		}
		t.Fatalf("connect failed: %v\nstderr:\n%s", err, stderr)
	}

	data, err := os.ReadFile(mcpJSONPath)
	if err != nil {
		t.Fatalf("read .mcp.json: %v", err)
	}

	var config map[string]interface{}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("parse .mcp.json: %v", err)
	}

	if config["otherKey"] != "value" {
		t.Errorf("otherKey was not preserved")
	}

	servers := config["mcpServers"].(map[string]interface{})
	if _, ok := servers["other-server"]; !ok {
		t.Errorf("other-server entry was not preserved")
	}

	if _, ok := servers["rhizome-mcp"]; !ok {
		t.Errorf("rhizome-mcp entry was not added")
	}
}

func TestIntegrationConnectVSCodeCreatesConfig(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)

	runIntegrationCommand(t, env, "--data-root", env.dataRoot, "connect", "vscode")

	mcpJSONPath := filepath.Join(env.repository, ".vscode", "mcp.json")
	if _, err := os.Stat(mcpJSONPath); err != nil {
		t.Fatalf(".vscode/mcp.json was not created: %v", err)
	}

	data, err := os.ReadFile(mcpJSONPath)
	if err != nil {
		t.Fatalf("read .vscode/mcp.json: %v", err)
	}

	var config map[string]interface{}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("parse .vscode/mcp.json: %v", err)
	}

	servers, ok := config["servers"].(map[string]interface{})
	if !ok {
		t.Fatalf("servers is not a map")
	}

	rhizome, ok := servers["rhizome-mcp"].(map[string]interface{})
	if !ok {
		t.Fatalf("rhizome-mcp entry is not a map")
	}

	command, ok := rhizome["command"].(string)
	if !ok || command == "" {
		t.Errorf("command is empty or not a string: %v", rhizome["command"])
	}

	if !filepath.IsAbs(command) {
		t.Errorf("command is not an absolute path: %s", command)
	}

	args, ok := rhizome["args"].([]interface{})
	wantArgs := []interface{}{"serve", "--project-root", env.repository, "--data-root", env.dataRoot}
	if !ok || !reflect.DeepEqual(args, wantArgs) {
		t.Errorf("args = %v, want %v", rhizome["args"], wantArgs)
	}
}

func TestIntegrationConnectVSCodeIdempotent(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)

	runIntegrationCommand(t, env, "--data-root", env.dataRoot, "connect", "vscode")

	mcpJSONPath := filepath.Join(env.repository, ".vscode", "mcp.json")
	firstData, err := os.ReadFile(mcpJSONPath)
	if err != nil {
		t.Fatalf("read .vscode/mcp.json first time: %v", err)
	}

	_, stderr, err := runIntegrationCommandWithEnv(t, env.repository, nil, "--data-root", env.dataRoot, "connect", "vscode")
	if err != nil {
		if expectedWindowsAuditRefusal(t, mcpJSONPath, firstData, stderr) {
			return
		}
		t.Fatalf("second connect failed: %v\nstderr:\n%s", err, stderr)
	}

	secondData, err := os.ReadFile(mcpJSONPath)
	if err != nil {
		t.Fatalf("read .vscode/mcp.json second time: %v", err)
	}

	if !bytes.Equal(firstData, secondData) {
		t.Errorf("file changed on second run")
	}
}

func TestIntegrationConnectCodexPrint(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)

	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()

	command := exec.CommandContext(ctx, integrationBinary, "--data-root", env.dataRoot, "connect", "codex", "--print")
	command.Dir = env.repository
	var stdout bytes.Buffer
	command.Stdout = &stdout
	if err := command.Run(); err != nil {
		t.Fatalf("connect codex --print failed: %v", err)
	}

	output := stdout.String()
	if !strings.Contains(output, "[mcp_servers.rhizome-mcp]") {
		t.Errorf("output doesn't contain TOML section header")
	}
	if !strings.Contains(output, "command =") {
		t.Errorf("output doesn't contain command assignment")
	}
	wantArgs := fmt.Sprintf("args = [%q, %q, %q, %q, %q]", "serve", "--project-root", env.repository, "--data-root", env.dataRoot)
	if !strings.Contains(output, wantArgs) {
		t.Errorf("output = %s, want an args assignment containing %s (codex must agree with the other targets on pinning --project-root)", output, wantArgs)
	}
}

func TestIntegrationConnectJSON(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)

	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()

	command := exec.CommandContext(ctx, integrationBinary, "--data-root", env.dataRoot, "connect", "json")
	command.Dir = env.repository
	var stdout bytes.Buffer
	command.Stdout = &stdout
	if err := command.Run(); err != nil {
		t.Fatalf("connect json failed: %v", err)
	}

	var config map[string]interface{}
	if err := json.Unmarshal(stdout.Bytes(), &config); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}

	servers, ok := config["mcpServers"].(map[string]interface{})
	if !ok {
		t.Fatalf("mcpServers key not found in output")
	}
	rhizome, ok := servers["rhizome-mcp"].(map[string]interface{})
	if !ok {
		t.Fatalf("rhizome-mcp entry is not a map")
	}
	args, ok := rhizome["args"].([]interface{})
	wantArgs := []interface{}{"serve", "--project-root", env.repository, "--data-root", env.dataRoot}
	if !ok || !reflect.DeepEqual(args, wantArgs) {
		t.Errorf("args = %v, want %v", rhizome["args"], wantArgs)
	}
}

func TestIntegrationConnectUnknownTarget(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)

	_, stderr, err := runIntegrationCommandExpectingFailure(t, env.repository, "--data-root", env.dataRoot, "connect", "unknown")
	if err == nil {
		t.Fatalf("expected connect unknown to fail")
	}

	if !strings.Contains(stderr, "unsupported target") {
		t.Errorf("stderr doesn't mention unsupported target: %s", stderr)
	}

	for _, target := range []string{"claude", "codex", "vscode", "cursor", "windsurf", "zed", "gemini", "json"} {
		if !strings.Contains(stderr, target) {
			t.Errorf("stderr doesn't list supported target %s: %s", target, stderr)
		}
	}
}

// TestIntegrationConnectFromSubdirectoryUsesDiscoveredRoot is a regression
// test for ISSUE-206 AC1/AC4: connect must discover the actual project root
// (walking up from cwd) and write the config there, not at whatever
// subdirectory it was invoked from.
func TestIntegrationConnectFromSubdirectoryUsesDiscoveredRoot(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	subdirectory := filepath.Join(env.repository, "nested", "deeper")
	if err := os.MkdirAll(subdirectory, 0o755); err != nil {
		t.Fatalf("create subdirectory: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, integrationBinary, "--data-root", env.dataRoot, "connect", "claude")
	command.Dir = subdirectory
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("connect from subdirectory failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}

	mcpJSONPath := filepath.Join(env.repository, ".mcp.json")
	data, err := os.ReadFile(mcpJSONPath)
	if err != nil {
		t.Fatalf(".mcp.json was not written at the discovered root %s: %v", env.repository, err)
	}
	if _, err := os.Stat(filepath.Join(subdirectory, ".mcp.json")); err == nil {
		t.Fatalf(".mcp.json was unexpectedly written at the subdirectory %s, not the discovered root", subdirectory)
	}

	var config map[string]interface{}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("parse .mcp.json: %v", err)
	}
	servers := config["mcpServers"].(map[string]interface{})
	rhizome := servers["rhizome-mcp"].(map[string]interface{})
	args := rhizome["args"].([]interface{})
	if !reflect.DeepEqual(args, []interface{}{"serve", "--project-root", env.repository, "--data-root", env.dataRoot}) {
		t.Fatalf("args = %v, want --project-root pinned to the discovered root %s, not the subdirectory", args, env.repository)
	}
}

// TestIntegrationConnectOutsideProjectFailsClearly is a regression test for
// ISSUE-206 AC1: connect must fail with a clear, actionable error when no
// project identity is found at or above the starting directory, rather
// than silently writing a config for a project that does not exist.
func TestIntegrationConnectOutsideProjectFailsClearly(t *testing.T) {
	t.Parallel()
	outsideDir := t.TempDir()
	dataRoot := filepath.Join(t.TempDir(), "data")

	_, stderr, err := runIntegrationCommandExpectingFailure(t, outsideDir, "--data-root", dataRoot, "connect", "claude")
	if err == nil {
		t.Fatal("expected connect outside any project to fail")
	}
	if !strings.Contains(stderr, "no rhizome-mcp project found") && !strings.Contains(stderr, "init") {
		t.Errorf("stderr = %q, want a clear message pointing at `rhizome-mcp init`", stderr)
	}
	if _, statErr := os.Stat(filepath.Join(outsideDir, ".mcp.json")); !os.IsNotExist(statErr) {
		t.Fatalf(".mcp.json stat error = %v, want not-exist (nothing should be written on failure)", statErr)
	}
}

// TestIntegrationConnectAllTargetsAgreeOnProjectRootPinning is a regression
// test for ISSUE-206 AC2/AC4: all four connect targets must pin
// --project-root to the same discovered root, using the same shared
// command-resolution logic, modulo each target's own envelope shape.
func TestIntegrationConnectAllTargetsAgreeOnProjectRootPinning(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)

	extractArgs := func(t *testing.T, target string) []interface{} {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer cancel()
		command := exec.CommandContext(ctx, integrationBinary, "--data-root", env.dataRoot, "connect", target, "--print")
		command.Dir = env.repository
		var stdout, stderr bytes.Buffer
		command.Stdout = &stdout
		command.Stderr = &stderr
		if err := command.Run(); err != nil {
			t.Fatalf("connect %s --print failed: %v\nstderr:\n%s", target, err, stderr.String())
		}
		switch target {
		case "codex":
			output := stdout.String()
			wantArgs := fmt.Sprintf("args = [%q, %q, %q, %q, %q]", "serve", "--project-root", env.repository, "--data-root", env.dataRoot)
			if !strings.Contains(output, wantArgs) {
				t.Fatalf("codex output = %s, want %s", output, wantArgs)
			}
			return []interface{}{"serve", "--project-root", env.repository, "--data-root", env.dataRoot}
		case "vscode":
			var config map[string]interface{}
			if err := json.Unmarshal(stdout.Bytes(), &config); err != nil {
				t.Fatalf("parse vscode output: %v", err)
			}
			servers := config["servers"].(map[string]interface{})
			rhizome := servers["rhizome-mcp"].(map[string]interface{})
			return rhizome["args"].([]interface{})
		case "zed":
			var config map[string]interface{}
			if err := json.Unmarshal(stdout.Bytes(), &config); err != nil {
				t.Fatalf("parse zed output: %v", err)
			}
			servers := config["context_servers"].(map[string]interface{})
			rhizome := servers["rhizome-mcp"].(map[string]interface{})
			return rhizome["args"].([]interface{})
		default:
			var config map[string]interface{}
			if err := json.Unmarshal(stdout.Bytes(), &config); err != nil {
				t.Fatalf("parse %s output: %v", target, err)
			}
			servers := config["mcpServers"].(map[string]interface{})
			rhizome := servers["rhizome-mcp"].(map[string]interface{})
			return rhizome["args"].([]interface{})
		}
	}

	want := []interface{}{"serve", "--project-root", env.repository, "--data-root", env.dataRoot}
	for _, target := range []string{"claude", "vscode", "cursor", "windsurf", "zed", "gemini", "json"} {
		got := extractArgs(t, target)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("target %s args = %v, want %v", target, got, want)
		}
	}
	extractArgs(t, "codex") // asserts internally; codex's envelope isn't JSON so it can't share the []interface{} comparison above.
}

// TestIntegrationConnectEmitsNpxFormUnderLauncherEnvVar is a regression
// test for ISSUE-206 AC3/AC4: when launched via the npm wrapper
// (RHIZOME_MCP_NPX=1), connect must emit an "npx rhizome-mcp" command
// instead of this resolved binary's absolute path, which points into the
// npx cache and goes stale on eviction or a version bump.
func TestIntegrationConnectEmitsNpxFormUnderLauncherEnvVar(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)

	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, integrationBinary, "--data-root", env.dataRoot, "connect", "claude", "--print")
	command.Dir = env.repository
	command.Env = append(os.Environ(), "RHIZOME_MCP_NPX=1")
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("connect under RHIZOME_MCP_NPX=1 failed: %v\nstderr:\n%s", err, stderr.String())
	}

	var config map[string]interface{}
	if err := json.Unmarshal(stdout.Bytes(), &config); err != nil {
		t.Fatalf("parse output: %v", err)
	}
	servers := config["mcpServers"].(map[string]interface{})
	rhizome := servers["rhizome-mcp"].(map[string]interface{})
	if rhizome["command"] != "npx" {
		t.Fatalf("command = %v, want npx", rhizome["command"])
	}
	args := rhizome["args"].([]interface{})
	want := []interface{}{"-y", "rhizome-mcp", "serve", "--project-root", env.repository, "--data-root", env.dataRoot}
	if len(args) != len(want) {
		t.Fatalf("args = %v, want %v", args, want)
	}
	for index := range want {
		if args[index] != want[index] {
			t.Fatalf("args = %v, want %v", args, want)
		}
	}
}

func TestIntegrationConnectCustomDataRootRegistrationsLaunch(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	resolvedDataRoot, err := filepath.EvalSymlinks(env.dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	env.dataRoot = resolvedDataRoot
	seedSession := env.connect(t)
	issue := mustCreateBoardIssue(t, seedSession, map[string]any{"type": "task", "title": "Custom-root sentinel"})
	relativeRoot, err := filepath.Rel(env.repository, env.dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	type registration struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	for _, rootCase := range []struct {
		name string
		root string
	}{{name: "absolute", root: env.dataRoot}, {name: "relative", root: relativeRoot}} {
		for _, target := range []string{"claude", "vscode", "cursor", "windsurf", "zed", "gemini", "json", "codex"} {
			t.Run(rootCase.name+"/"+target, func(t *testing.T) {
				output := runIntegrationCommand(t, env, "--data-root", rootCase.root, "connect", target, "--print")
				var emitted registration
				if target == "codex" {
					for _, line := range strings.Split(string(output), "\n") {
						key, value, found := strings.Cut(line, " = ")
						if !found {
							continue
						}
						switch key {
						case "command":
							if err := json.Unmarshal([]byte(value), &emitted.Command); err != nil {
								t.Fatal(err)
							}
						case "args":
							if err := json.Unmarshal([]byte(value), &emitted.Args); err != nil {
								t.Fatal(err)
							}
						}
					}
				} else {
					var config map[string]map[string]registration
					if err := json.Unmarshal(output, &config); err != nil {
						t.Fatal(err)
					}
					key := "mcpServers"
					if target == "vscode" {
						key = "servers"
					} else if target == "zed" {
						key = "context_servers"
					}
					emitted = config[key]["rhizome-mcp"]
				}
				wantArgs := []string{"serve", "--project-root", env.repository, "--data-root", env.dataRoot}
				if emitted.Command == "" || !slices.Equal(emitted.Args, wantArgs) {
					t.Fatalf("registration = %#v, want args %q", emitted, wantArgs)
				}
				home := t.TempDir()
				ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
				defer cancel()
				command := exec.Command(emitted.Command, emitted.Args...)
				command.Dir = t.TempDir()
				command.Env = append(os.Environ(), "RHIZOME_MCP_NPX=0", "HOME="+home, "USERPROFILE="+home,
					"XDG_DATA_HOME="+filepath.Join(home, "xdg"), "LOCALAPPDATA="+filepath.Join(home, "local"))
				client := mcp.NewClient(&mcp.Implementation{Name: "connect-registration-test", Version: "test"}, nil)
				session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: integrationTimeout}, nil)
				if err != nil {
					t.Fatalf("launch emitted registration: %v", err)
				}
				t.Cleanup(func() {
					if err := session.Close(); err != nil {
						t.Errorf("close emitted registration: %v", err)
					}
				})
				result := callIntegrationTool(t, session, "list_issues", map[string]any{})
				if result.IsError {
					t.Fatalf("list issues: %#v", result.StructuredContent)
				}
				var listed struct {
					Items []struct {
						ID string `json:"id"`
					} `json:"items"`
				}
				decodeIntegrationResult(t, result, &listed)
				if len(listed.Items) != 1 || listed.Items[0].ID != issue.ID {
					t.Fatalf("custom-root issue not visible: %#v, want %s", listed.Items, issue.ID)
				}
				if err := filepath.Walk(home, func(path string, info os.FileInfo, err error) error {
					if err == nil && !info.IsDir() && info.Name() == "tasks.db" {
						return fmt.Errorf("unexpected default-root database: %s", path)
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func expectedWindowsAuditRefusal(t *testing.T, path string, original []byte, stderr string) bool {
	t.Helper()
	if runtime.GOOS != "windows" ||
		(!strings.Contains(stderr, "cannot inspect config audit ACL; security privilege or access is required") &&
			!strings.Contains(stderr, "cannot safely preserve config audit ACL")) {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, original) {
		t.Fatalf("Windows audit refusal changed config: %v", err)
	}
	return true
}

func runIntegrationCommandWithHome(t *testing.T, dir, home string, args ...string) (string, string, error) {
	return runIntegrationCommandWithEnv(t, dir, map[string]string{
		"HOME":            home,
		"USERPROFILE":     home,
		"XDG_CONFIG_HOME": "",
		"APPDATA":         "",
		"RHIZOME_MCP_NPX": "0",
	}, args...)
}

func runIntegrationCommandWithEnv(t *testing.T, dir string, overrides map[string]string, args ...string) (string, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()

	command := exec.CommandContext(ctx, integrationBinary, args...)
	command.Dir = dir
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if _, overridden := overrides[key]; overridden {
			continue
		}
		env = append(env, entry)
	}
	for key, value := range overrides {
		if value == "" && key != "RHIZOME_MCP_NPX" {
			continue
		}
		env = append(env, key+"="+value)
	}
	command.Env = env
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	return stdout.String(), stderr.String(), err
}

func TestIntegrationConnectNewTargetsCreateAndMergeConfigs(t *testing.T) {
	t.Parallel()

	targets := []struct {
		name          string
		configKey     string
		configPath    func(env integrationEnvironment, home string) string
		unrelatedKeys map[string]any
	}{
		{
			name:      "cursor",
			configKey: "mcpServers",
			configPath: func(env integrationEnvironment, _ string) string {
				return filepath.Join(env.repository, ".cursor", "mcp.json")
			},
			unrelatedKeys: map[string]any{
				"cursorOption": "preserve-me",
			},
		},
		{
			name:      "windsurf",
			configKey: "mcpServers",
			configPath: func(_ integrationEnvironment, home string) string {
				return filepath.Join(home, ".codeium", "windsurf", "mcp_config.json")
			},
			unrelatedKeys: map[string]any{
				"windsurfOption": true,
			},
		},
		{
			name:      "zed",
			configKey: "context_servers",
			configPath: func(env integrationEnvironment, _ string) string {
				return filepath.Join(env.repository, ".zed", "settings.json")
			},
			unrelatedKeys: map[string]any{
				"theme":    "One Dark",
				"tab_size": float64(4),
			},
		},
		{
			name:      "gemini",
			configKey: "mcpServers",
			configPath: func(env integrationEnvironment, _ string) string {
				return filepath.Join(env.repository, ".gemini", "settings.json")
			},
			unrelatedKeys: map[string]any{
				"selectedAuthType": "oauth-personal",
			},
		},
	}

	for _, tc := range targets {
		t.Run(tc.name+"/create_and_idempotent", func(t *testing.T) {
			t.Parallel()
			env := newIntegrationEnvironment(t)
			home := filepath.Join(t.TempDir(), "home")
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatalf("create home dir: %v", err)
			}

			configPath := tc.configPath(env, home)
			if _, stderr, err := runIntegrationCommandWithHome(t, env.repository, home, "--data-root", env.dataRoot, "connect", tc.name, "--print"); err != nil {
				t.Fatalf("connect %s --print failed: %v\nstderr:\n%s", tc.name, err, stderr)
			}
			if _, err := os.Stat(configPath); !os.IsNotExist(err) {
				t.Fatalf("connect %s --print unexpectedly created %s", tc.name, configPath)
			}

			if _, stderr, err := runIntegrationCommandWithHome(t, env.repository, home, "--data-root", env.dataRoot, "connect", tc.name); err != nil {
				t.Fatalf("connect %s failed: %v\nstderr:\n%s", tc.name, err, stderr)
			}
			firstData, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatalf("read %s: %v", configPath, err)
			}
			var parsed map[string]any
			if err := json.Unmarshal(firstData, &parsed); err != nil {
				t.Fatalf("parse %s: %v", configPath, err)
			}
			servers := parsed[tc.configKey].(map[string]any)
			entry := servers["rhizome-mcp"].(map[string]any)
			if _, hasType := entry["type"]; hasType {
				t.Fatalf("%s unexpectedly included type field: %#v", tc.name, entry)
			}
			wantArgs := []any{"serve", "--project-root", env.repository, "--data-root", env.dataRoot}
			if !reflect.DeepEqual(entry["args"], wantArgs) {
				t.Fatalf("%s args = %#v, want %#v", tc.name, entry["args"], wantArgs)
			}

			if _, stderr, err := runIntegrationCommandWithHome(t, env.repository, home, "--data-root", env.dataRoot, "connect", tc.name); err != nil {
				if expectedWindowsAuditRefusal(t, configPath, firstData, stderr) {
					return
				}
				t.Fatalf("second connect %s failed: %v\nstderr:\n%s", tc.name, err, stderr)
			}
			secondData, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatalf("read %s second time: %v", configPath, err)
			}
			if !bytes.Equal(firstData, secondData) {
				t.Fatalf("%s changed on second run", tc.name)
			}
		})

		t.Run(tc.name+"/preserves_unrelated_settings_and_servers", func(t *testing.T) {
			t.Parallel()
			env := newIntegrationEnvironment(t)
			home := filepath.Join(t.TempDir(), "home")
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatalf("create home dir: %v", err)
			}
			configPath := tc.configPath(env, home)
			if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
				t.Fatalf("create config parent dir: %v", err)
			}

			seed := map[string]any{
				tc.configKey: map[string]any{
					"other-server": map[string]any{"command": "other", "args": []string{"run"}},
				},
			}
			for k, v := range tc.unrelatedKeys {
				seed[k] = v
			}
			seedData, _ := json.MarshalIndent(seed, "", "  ")
			if err := os.WriteFile(configPath, seedData, 0o644); err != nil {
				t.Fatalf("write seed %s: %v", configPath, err)
			}

			if _, stderr, err := runIntegrationCommandWithHome(t, env.repository, home, "--data-root", env.dataRoot, "connect", tc.name); err != nil {
				if expectedWindowsAuditRefusal(t, configPath, seedData, stderr) {
					return
				}
				t.Fatalf("connect %s failed: %v\nstderr:\n%s", tc.name, err, stderr)
			}
			data, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatalf("read %s: %v", configPath, err)
			}
			var merged map[string]any
			if err := json.Unmarshal(data, &merged); err != nil {
				t.Fatalf("parse %s: %v", configPath, err)
			}
			for k, want := range tc.unrelatedKeys {
				if merged[k] != want {
					t.Fatalf("%s top-level key %q = %#v, want %#v", tc.name, k, merged[k], want)
				}
			}
			servers := merged[tc.configKey].(map[string]any)
			if _, ok := servers["other-server"]; !ok {
				t.Fatalf("%s lost existing other-server entry", tc.name)
			}
			if _, ok := servers["rhizome-mcp"]; !ok {
				t.Fatalf("%s missing rhizome-mcp entry", tc.name)
			}
		})
	}
}

func TestIntegrationConnectGlobalTargets(t *testing.T) {
	t.Parallel()
	outsideDir := t.TempDir()
	dataRoot := filepath.Join(t.TempDir(), "data")

	zedRelPath := []string{".config", "zed", "settings.json"}
	if runtime.GOOS == "windows" {
		zedRelPath = []string{"AppData", "Roaming", "Zed", "settings.json"}
	}

	globalFiles := []struct {
		target    string
		configKey string
		wantType  bool
		relPath   []string
	}{
		{target: "claude", configKey: "mcpServers", wantType: true, relPath: []string{".claude.json"}},
		{target: "cursor", configKey: "mcpServers", wantType: false, relPath: []string{".cursor", "mcp.json"}},
		{target: "windsurf", configKey: "mcpServers", wantType: false, relPath: []string{".codeium", "windsurf", "mcp_config.json"}},
		{target: "zed", configKey: "context_servers", wantType: false, relPath: zedRelPath},
		{target: "gemini", configKey: "mcpServers", wantType: false, relPath: []string{".gemini", "settings.json"}},
	}

	for _, tc := range globalFiles {
		t.Run(tc.target, func(t *testing.T) {
			t.Parallel()
			home := filepath.Join(t.TempDir(), "home")
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatalf("create home dir: %v", err)
			}
			targetPath := filepath.Join(append([]string{home}, tc.relPath...)...)
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
				t.Fatalf("create parent dir: %v", err)
			}

			seed := []byte(`{"keepMe":true}`)
			for _, updating := range []bool{false, true} {
				if updating {
					// Seed the config created by connect so its private Windows ACL stays intact.
					if err := os.WriteFile(targetPath, seed, 0o644); err != nil {
						t.Fatalf("write seed global config: %v", err)
					}
				}
				if _, stderr, err := runIntegrationCommandWithHome(t, outsideDir, home, "--data-root", dataRoot, "connect", tc.target, "--global"); err != nil {
					if updating && expectedWindowsAuditRefusal(t, targetPath, seed, stderr) {
						return
					}
					t.Fatalf("connect %s --global failed (updating=%v): %v\nstderr:\n%s", tc.target, updating, err, stderr)
				}
				data, err := os.ReadFile(targetPath)
				if err != nil {
					t.Fatalf("read %s: %v", targetPath, err)
				}
				var cfg map[string]any
				if err := json.Unmarshal(data, &cfg); err != nil {
					t.Fatalf("parse %s: %v", targetPath, err)
				}
				if updating && cfg["keepMe"] != true {
					t.Fatalf("%s lost keepMe top-level key", tc.target)
				}
				servers, ok := cfg[tc.configKey].(map[string]any)
				if !ok {
					t.Fatalf("%s missing %s object in %s", tc.target, tc.configKey, targetPath)
				}
				entry, ok := servers["rhizome-mcp"].(map[string]any)
				if !ok {
					t.Fatalf("%s missing rhizome-mcp object in %s", tc.target, targetPath)
				}
				if tc.wantType && entry["type"] != "stdio" {
					t.Fatalf("%s global type = %v, want stdio", tc.target, entry["type"])
				}
				wantArgs := []any{"serve", "--data-root", dataRoot}
				if !reflect.DeepEqual(entry["args"], wantArgs) {
					t.Fatalf("%s global args = %#v, want %#v", tc.target, entry["args"], wantArgs)
				}
			}
		})
	}

	t.Run("vscode_global_errors_without_print", func(t *testing.T) {
		t.Parallel()
		home := filepath.Join(t.TempDir(), "home")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatalf("create home dir: %v", err)
		}
		_, stderr, err := runIntegrationCommandWithHome(t, outsideDir, home, "connect", "vscode", "--global")
		if err == nil {
			t.Fatal("expected connect vscode --global without --print to fail")
		}
		if !strings.Contains(stderr, "workspace-scoped") || !strings.Contains(stderr, "--print") {
			t.Fatalf("stderr = %q, want workspace-scoped message mentioning --print", stderr)
		}
	})

	t.Run("vscode_global_print_succeeds", func(t *testing.T) {
		t.Parallel()
		home := filepath.Join(t.TempDir(), "home")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatalf("create home dir: %v", err)
		}
		stdout, stderr, err := runIntegrationCommandWithHome(t, outsideDir, home, "--data-root", dataRoot, "connect", "vscode", "--global", "--print")
		if err != nil {
			t.Fatalf("connect vscode --global --print failed: %v\nstderr:\n%s", err, stderr)
		}
		var cfg map[string]any
		if err := json.Unmarshal([]byte(stdout), &cfg); err != nil {
			t.Fatalf("parse vscode global print output: %v", err)
		}
		entry := cfg["servers"].(map[string]any)["rhizome-mcp"].(map[string]any)
		wantArgs := []any{"serve", "--data-root", dataRoot}
		if !reflect.DeepEqual(entry["args"], wantArgs) {
			t.Fatalf("vscode global args = %#v, want %#v", entry["args"], wantArgs)
		}
	})

	t.Run("codex_and_json_global", func(t *testing.T) {
		t.Parallel()
		home := filepath.Join(t.TempDir(), "home")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatalf("create home dir: %v", err)
		}
		codexOut, codexErr, err := runIntegrationCommandWithHome(t, outsideDir, home, "--data-root", dataRoot, "connect", "codex", "--global", "--print")
		if err != nil {
			t.Fatalf("connect codex --global --print failed: %v\nstderr:\n%s", err, codexErr)
		}
		wantCodexArgs := fmt.Sprintf("args = [%q, %q, %q]", "serve", "--data-root", dataRoot)
		if !strings.Contains(codexOut, wantCodexArgs) {
			t.Fatalf("codex global output = %s, want %s", codexOut, wantCodexArgs)
		}

		jsonOut, jsonErr, err := runIntegrationCommandWithHome(t, outsideDir, home, "--data-root", dataRoot, "connect", "json", "--global")
		if err != nil {
			t.Fatalf("connect json --global failed: %v\nstderr:\n%s", err, jsonErr)
		}
		var cfg map[string]any
		if err := json.Unmarshal([]byte(jsonOut), &cfg); err != nil {
			t.Fatalf("parse json global output: %v", err)
		}
		entry := cfg["mcpServers"].(map[string]any)["rhizome-mcp"].(map[string]any)
		wantArgs := []any{"serve", "--data-root", dataRoot}
		if !reflect.DeepEqual(entry["args"], wantArgs) {
			t.Fatalf("json global args = %#v, want %#v", entry["args"], wantArgs)
		}
	})
}

func TestIntegrationConnectProjectRootProfileAndToolsets(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	outsideDir := t.TempDir()

	t.Run("explicit_project_root_from_outside_dir", func(t *testing.T) {
		runIntegrationCommandExpectingFailure(t, outsideDir, "--data-root", env.dataRoot, "connect", "cursor", "--project-root", outsideDir)

		ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, integrationBinary, "--data-root", env.dataRoot, "connect", "cursor", "--project-root", env.repository)
		cmd.Dir = outsideDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("connect --project-root failed: %v\n%s", err, string(out))
		}
		data, err := os.ReadFile(filepath.Join(env.repository, ".cursor", "mcp.json"))
		if err != nil {
			t.Fatalf("read .cursor/mcp.json: %v", err)
		}
		var cfg map[string]any
		if err := json.Unmarshal(data, &cfg); err != nil {
			t.Fatalf("parse .cursor/mcp.json: %v", err)
		}
		entry := cfg["mcpServers"].(map[string]any)["rhizome-mcp"].(map[string]any)
		wantArgs := []any{"serve", "--project-root", env.repository, "--data-root", env.dataRoot}
		if !reflect.DeepEqual(entry["args"], wantArgs) {
			t.Fatalf("args = %#v, want %#v", entry["args"], wantArgs)
		}
	})

	t.Run("profile_and_toolsets_launch_filtered_servers", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			flag        string
			value       string
			wantTool    string
			forbidTool  string
			wantProfile string
		}{
			{
				name:        "profile",
				flag:        "--profile",
				value:       "read-only",
				wantTool:    "get_issue",
				forbidTool:  "create_issue",
				wantProfile: "read-only",
			},
			{
				name:        "toolsets",
				flag:        "--toolsets",
				value:       "issues,planning",
				wantTool:    "create_issue",
				forbidTool:  "claim_issue",
				wantProfile: "custom",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				out := runIntegrationCommand(t, env, "--data-root", env.dataRoot, "connect", "json", tc.flag, tc.value)
				var cfg struct {
					MCPServers map[string]struct {
						Command string   `json:"command"`
						Args    []string `json:"args"`
					} `json:"mcpServers"`
				}
				if err := json.Unmarshal(out, &cfg); err != nil {
					t.Fatalf("parse json output: %v", err)
				}
				emitted := cfg.MCPServers["rhizome-mcp"]
				wantArgs := []string{"serve", "--project-root", env.repository, "--data-root", env.dataRoot, tc.flag, tc.value}
				if !slices.Equal(emitted.Args, wantArgs) {
					t.Fatalf("args = %v, want %v", emitted.Args, wantArgs)
				}

				home := t.TempDir()
				ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
				defer cancel()
				cmd := exec.Command(emitted.Command, emitted.Args...)
				cmd.Dir = t.TempDir()
				cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "RHIZOME_MCP_NPX=0")
				client := mcp.NewClient(&mcp.Implementation{Name: "connect-profile-test", Version: "test"}, nil)
				session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd, TerminateDuration: integrationTimeout}, nil)
				if err != nil {
					t.Fatalf("launch emitted %s registration: %v", tc.name, err)
				}
				t.Cleanup(func() {
					if err := session.Close(); err != nil {
						t.Errorf("close session: %v", err)
					}
				})
				tools, err := session.ListTools(ctx, nil)
				if err != nil {
					t.Fatalf("list tools: %v", err)
				}
				if !hasTool(tools.Tools, tc.wantTool) {
					t.Fatalf("missing expected tool %q in %v", tc.wantTool, toolNames(tools.Tools))
				}
				if hasTool(tools.Tools, tc.forbidTool) {
					t.Fatalf("unexpected tool %q in %v", tc.forbidTool, toolNames(tools.Tools))
				}
			})
		}
	})

	t.Run("mutual_exclusion_errors", func(t *testing.T) {
		_, stderr, err := runIntegrationCommandExpectingFailure(t, env.repository, "connect", "claude", "--global", "--project-root", env.repository)
		if err == nil || !strings.Contains(stderr, "mutually exclusive") {
			t.Fatalf("expected mutual exclusion error for --global + --project-root, got err=%v stderr=%q", err, stderr)
		}

		_, stderr, err = runIntegrationCommandExpectingFailure(t, env.repository, "connect", "claude", "--profile", "agent", "--toolsets", "issues")
		if err == nil || !strings.Contains(stderr, "mutually exclusive") {
			t.Fatalf("expected mutual exclusion error for --profile + --toolsets, got err=%v stderr=%q", err, stderr)
		}
	})
}

func TestIntegrationConnectMalformedJSONDoesNotClobber(t *testing.T) {
	t.Parallel()
	env := newIntegrationEnvironment(t)
	zedDir := filepath.Join(env.repository, ".zed")
	if err := os.MkdirAll(zedDir, 0o755); err != nil {
		t.Fatalf("create .zed dir: %v", err)
	}
	malformed := `{"theme": "One Dark", "context_servers": `
	settingsPath := filepath.Join(zedDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(malformed), 0o644); err != nil {
		t.Fatalf("write malformed settings.json: %v", err)
	}

	_, stderr, err := runIntegrationCommandExpectingFailure(t, env.repository, "--data-root", env.dataRoot, "connect", "zed")
	if err == nil || !strings.Contains(stderr, "parse config file") {
		t.Fatalf("expected parse config file error, got err=%v stderr=%q", err, stderr)
	}
	after, readErr := os.ReadFile(settingsPath)
	if readErr != nil {
		t.Fatalf("read settings.json: %v", readErr)
	}
	if string(after) != malformed {
		t.Fatalf("malformed file was modified:\ngot:  %q\nwant: %q", string(after), malformed)
	}
}

func TestIntegrationConnectZedJSONCAndXDGPath(t *testing.T) {
	t.Parallel()
	outsideDir := t.TempDir()
	dataRoot := filepath.Join(t.TempDir(), "data")
	home := filepath.Join(t.TempDir(), "home")
	xdgConfig := filepath.Join(t.TempDir(), "xdg-config")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatalf("create home dir: %v", err)
	}
	zedSettings := filepath.Join(xdgConfig, "zed", "settings.json")
	env := map[string]string{
		"HOME":            home,
		"USERPROFILE":     home,
		"XDG_CONFIG_HOME": xdgConfig,
		"APPDATA":         xdgConfig,
		"RHIZOME_MCP_NPX": "0",
	}
	args := []string{"--data-root", dataRoot, "connect", "zed", "--global"}
	if _, stderr, err := runIntegrationCommandWithEnv(t, outsideDir, env, args...); err != nil {
		t.Fatalf("create global Zed config: %v\nstderr:\n%s", err, stderr)
	}
	if _, err := os.Stat(zedSettings); err != nil {
		t.Fatalf("connect did not create %s: %v", zedSettings, err)
	}
	initialJSONC := []byte(`{
  // Real Zed configuration with comments and trailing commas
  "theme": "Ayu Dark",
  "context_servers": {
    "other-server": {
      "command": "other",
    },
  },
}
`)
	if err := os.WriteFile(zedSettings, initialJSONC, 0o644); err != nil {
		t.Fatalf("write initial JSONC settings: %v", err)
	}

	stdout, stderr, err := runIntegrationCommandWithEnv(t, outsideDir, env, args...)
	if err != nil {
		if expectedWindowsAuditRefusal(t, zedSettings, initialJSONC, stderr) {
			return
		}
		t.Fatalf("connect zed --global on JSONC failed: %v\nstderr:\n%s", err, stderr)
	}
	if !strings.Contains(stdout, "Wrote ") || !strings.Contains(stdout, "settings.json.") {
		t.Fatalf("stdout = %q, want confirmation printing written settings path", stdout)
	}

	data, err := os.ReadFile(zedSettings)
	if err != nil {
		t.Fatalf("read merged zed settings: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse merged zed settings: %v", err)
	}
	if cfg["theme"] != "Ayu Dark" {
		t.Fatalf("theme = %v, want Ayu Dark", cfg["theme"])
	}
	servers := cfg["context_servers"].(map[string]any)
	if _, ok := servers["other-server"]; !ok {
		t.Fatalf("lost other-server in context_servers")
	}
	if _, ok := servers["rhizome-mcp"]; !ok {
		t.Fatalf("missing rhizome-mcp in context_servers")
	}
}
