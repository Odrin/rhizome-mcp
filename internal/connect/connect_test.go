package connect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"

	cliadapter "rhizome-mcp/internal/adapters/cli"
	"rhizome-mcp/internal/projectconfig"
)

func TestConnectCodexPrintEscapesWindowsCommand(t *testing.T) {
	invocation := connectServeInvocation{
		Command: `C:\Users\runner\Program Files\rhizome-mcp.exe`,
		Args:    []string{"serve", "--project-root", `D:\a\project`, "--data-root", `C:\Users\runner\custom data`},
	}
	var stdout, stderr bytes.Buffer
	if err := connectCodex(context.Background(), invocation, true, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	var command string
	var args []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		key, value, found := strings.Cut(line, " = ")
		if !found {
			continue
		}
		switch key {
		case "command":
			if err := json.Unmarshal([]byte(value), &command); err != nil {
				t.Fatalf("invalid quoted command %s: %v", value, err)
			}
		case "args":
			if err := json.Unmarshal([]byte(value), &args); err != nil {
				t.Fatalf("invalid quoted args %s: %v", value, err)
			}
		}
	}
	if command != invocation.Command || !slices.Equal(args, invocation.Args) {
		t.Fatalf("printed invocation = %q %q, want %q %q", command, args, invocation.Command, invocation.Args)
	}
}

func skipUnavailableWindowsAudit(t *testing.T, err error) {
	t.Helper()
	if goruntime.GOOS == "windows" &&
		(strings.Contains(err.Error(), "cannot inspect config audit ACL; security privilege or access is required") ||
			strings.Contains(err.Error(), "cannot safely preserve config audit ACL")) {
		t.Skipf("Windows audit security is unavailable: %v", err)
	}
}

func TestConnectConfigRejectsSymlinksAndPreservesMode(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	original := []byte(`{"other":{"retained":true},"mcpServers":{}}`)
	if err := os.WriteFile(target, original, 0o600); err != nil {
		t.Fatal(err)
	}
	setTestConfigPrivate(t, target)
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	for _, name := range []string{"existing", "dangling"} {
		link := filepath.Join(dir, name+".json")
		linkTarget := target
		if name == "dangling" {
			linkTarget = filepath.Join(dir, "missing")
		}
		if err := os.Symlink(linkTarget, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if err := mergeAndWriteJSONConfig(link, config, "mcpServers", "rhizome-mcp"); err == nil {
			t.Errorf("%s symlink accepted", name)
		}
		if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, original) {
			t.Fatalf("symlink changed target: %s (%v)", got, err)
		}
	}
	if err := mergeAndWriteJSONConfig(target, config, "mcpServers", "rhizome-mcp"); err != nil {
		skipUnavailableWindowsAudit(t, err)
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if goruntime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode().Perm())
	}
	data, err := os.ReadFile(target)
	if err != nil || !bytes.Contains(data, []byte(`"retained": true`)) {
		t.Fatalf("unrelated config lost: %s (%v)", data, err)
	}
	newPath := filepath.Join(dir, "new.json")
	if err := mergeAndWriteJSONConfig(newPath, config, "mcpServers", "rhizome-mcp"); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(newPath)
	if err != nil || (goruntime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		t.Fatalf("new config is not private: %v, %v", info, err)
	}
	malformed := filepath.Join(dir, "malformed.json")
	bad := []byte("{")
	if err := os.WriteFile(malformed, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mergeAndWriteJSONConfig(malformed, config, "mcpServers", "rhizome-mcp"); err == nil {
		t.Fatal("malformed config was accepted")
	}
	if got, err := os.ReadFile(malformed); err != nil || !bytes.Equal(got, bad) {
		t.Fatalf("failed merge changed original: %s (%v)", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".rhizome-config-") {
			t.Fatalf("temporary config left behind: %s", entry.Name())
		}
	}
}

func TestConnectConfigFailedStagingPreservesOriginal(t *testing.T) {
	if goruntime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not reliably prohibit writes")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	original := []byte(`{"mcpServers":{}}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Errorf("restore directory permissions: %v", err)
		}
	})
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	if err := mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp"); err == nil {
		t.Fatal("staging succeeded in a read-only directory")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("failed staging changed original: %s (%v)", got, err)
	}
}

func TestRunConnectRejectsUnsupportedTargetAndConfigWritersWork(t *testing.T) {
	if err := runConnect(context.Background(), t.TempDir(), "unsupported", "/tmp/rhizome", false, false, false, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "unsupported target") {
		t.Fatalf("runConnect() error = %v, want unsupported target", err)
	}

	t.Setenv("PATH", t.TempDir())
	if canExecuteCodex() {
		t.Fatal("canExecuteCodex() = true, want false when codex is absent")
	}

	t.Run("merge", func(t *testing.T) {
		tempDir := t.TempDir()
		configPath := filepath.Join(tempDir, "config.json")
		if err := os.WriteFile(configPath, []byte(`{"servers":{"existing":{"command":"/old"}}}`), 0o644); err != nil {
			t.Fatalf("write existing config: %v", err)
		}
		setTestConfigPrivate(t, configPath)
		newConfig := map[string]interface{}{
			"mcpServers": map[string]interface{}{
				"rhizome-mcp": map[string]interface{}{"command": "/tmp/rhizome", "args": []string{"serve"}},
			},
		}
		if err := mergeAndWriteJSONConfig(configPath, newConfig, "mcpServers", "rhizome-mcp"); err != nil {
			skipUnavailableWindowsAudit(t, err)
			t.Fatalf("mergeAndWriteJSONConfig() error = %v", err)
		}
		data, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read merged config: %v", err)
		}
		var merged map[string]interface{}
		if err := json.Unmarshal(data, &merged); err != nil {
			t.Fatalf("unmarshal merged config: %v", err)
		}
		servers, ok := merged["mcpServers"].(map[string]interface{})
		if !ok {
			t.Fatalf("merged config mcpServers = %#v, want object", merged["mcpServers"])
		}
		entry, ok := servers["rhizome-mcp"].(map[string]interface{})
		if !ok {
			t.Fatalf("merged config entry = %#v, want object", servers["rhizome-mcp"])
		}
		if entry["command"] != "/tmp/rhizome" {
			t.Fatalf("merged config command = %v, want /tmp/rhizome", entry["command"])
		}
	})

	var buffer bytes.Buffer
	if err := writeJSONToWriter(&buffer, map[string]interface{}{"ok": true}); err != nil {
		t.Fatalf("writeJSONToWriter() error = %v", err)
	}
	if !strings.Contains(buffer.String(), `"ok": true`) {
		t.Fatalf("writeJSONToWriter() output = %q, want indented JSON", buffer.String())
	}
}

func TestRunConnectJSONPrintOnlyEmitsStructuredJSON(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	startingPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(startingPath, projectconfig.IdentityFileName), []byte(`{"version":1,"project_id":"01ARZ3NDEKTSV4RRFFQ69G5FAV"}`), 0o644); err != nil {
		t.Fatalf("write identity file: %v", err)
	}
	// Discover resolves symlinks in the root it returns (matching os.Executable
	// + EvalSymlinks elsewhere); on macOS t.TempDir() lives under a /var
	// symlink to /private/var, so the expected value must be resolved too.
	resolvedStartingPath, err := filepath.EvalSymlinks(startingPath)
	if err != nil {
		t.Fatalf("resolve starting path symlinks: %v", err)
	}

	if err := runConnect(context.Background(), startingPath, "json", "/tmp/rhizome", true, false, false, &stdout, &stderr); err != nil {
		t.Fatalf("runConnect(json, printOnly) error = %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("runConnect(json, printOnly) stderr = %q, want empty", stderr.String())
	}

	var got map[string]interface{}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal JSON output: %v", err)
	}
	servers, ok := got["mcpServers"].(map[string]interface{})
	if !ok {
		t.Fatalf("mcpServers = %#v, want object", got["mcpServers"])
	}
	entry, ok := servers["rhizome-mcp"].(map[string]interface{})
	if !ok {
		t.Fatalf("rhizome-mcp entry = %#v, want object", servers["rhizome-mcp"])
	}
	if entry["command"] != "/tmp/rhizome" {
		t.Fatalf("command = %v, want /tmp/rhizome", entry["command"])
	}
	args, ok := entry["args"].([]interface{})
	if !ok || len(args) != 3 || args[0] != "serve" || args[1] != "--project-root" || args[2] != resolvedStartingPath {
		t.Fatalf("args = %#v, want [serve --project-root %s]", entry["args"], resolvedStartingPath)
	}
	if _, err := os.Stat(filepath.Join(startingPath, ".mcp.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("print-only JSON target unexpectedly wrote config at %v", err)
	}
}

func TestRunConnectFailsClearlyOutsideProject(t *testing.T) {
	var stdout, stderr bytes.Buffer
	startingPath := t.TempDir()
	err := runConnect(context.Background(), startingPath, "json", "/tmp/rhizome", true, false, false, &stdout, &stderr)
	if err == nil {
		t.Fatal("expected an error outside any project")
	}
	if !strings.Contains(err.Error(), "no rhizome-mcp project found") {
		t.Fatalf("error = %v, want a clear no-project message", err)
	}
}

func TestRunConnectEmitsNpxFormWhenLaunchedViaNpmWrapper(t *testing.T) {
	var stdout, stderr bytes.Buffer
	startingPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(startingPath, projectconfig.IdentityFileName), []byte(`{"version":1,"project_id":"01ARZ3NDEKTSV4RRFFQ69G5FAV"}`), 0o644); err != nil {
		t.Fatalf("write identity file: %v", err)
	}
	resolvedStartingPath, err := filepath.EvalSymlinks(startingPath)
	if err != nil {
		t.Fatalf("resolve starting path symlinks: %v", err)
	}
	if err := runConnect(context.Background(), startingPath, "json", "/tmp/rhizome", true, false, true, &stdout, &stderr); err != nil {
		t.Fatalf("runConnect() error = %v", err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal JSON output: %v", err)
	}
	servers := got["mcpServers"].(map[string]interface{})
	entry := servers["rhizome-mcp"].(map[string]interface{})
	if entry["command"] != "npx" {
		t.Fatalf("command = %v, want npx", entry["command"])
	}
	args, ok := entry["args"].([]interface{})
	want := []interface{}{"-y", "rhizome-mcp", "serve", "--project-root", resolvedStartingPath}
	if !ok || len(args) != len(want) {
		t.Fatalf("args = %#v, want %v", entry["args"], want)
	}
	for index := range want {
		if args[index] != want[index] {
			t.Fatalf("args = %#v, want %v", entry["args"], want)
		}
	}
}

func TestRunConnectBareCommandOptInEmitsPortableCommandName(t *testing.T) {
	var stdout, stderr bytes.Buffer
	startingPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(startingPath, projectconfig.IdentityFileName), []byte(`{"version":1,"project_id":"01ARZ3NDEKTSV4RRFFQ69G5FAV"}`), 0o644); err != nil {
		t.Fatalf("write identity file: %v", err)
	}
	if err := runConnect(context.Background(), startingPath, "json", "/tmp/rhizome", true, true, false, &stdout, &stderr); err != nil {
		t.Fatalf("runConnect() error = %v", err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal JSON output: %v", err)
	}
	servers := got["mcpServers"].(map[string]interface{})
	entry := servers["rhizome-mcp"].(map[string]interface{})
	if entry["command"] != "rhizome-mcp" {
		t.Fatalf("command = %v, want the bare portable command name rhizome-mcp", entry["command"])
	}
}

func TestConnectClaudeAndVSCodeMergeExistingConfig(t *testing.T) {
	t.Run("claude", func(t *testing.T) {
		startingPath := t.TempDir()
		configPath := filepath.Join(startingPath, ".mcp.json")
		initialConfig := map[string]interface{}{
			"mcpServers": map[string]interface{}{
				"other-server": map[string]interface{}{"type": "stdio", "command": "other", "args": []string{"run"}},
			},
			"otherKey": "value",
		}
		initialData, err := json.MarshalIndent(initialConfig, "", "  ")
		if err != nil {
			t.Fatalf("marshal initial Claude config: %v", err)
		}
		if err := os.WriteFile(configPath, initialData, 0o644); err != nil {
			t.Fatalf("write initial Claude config: %v", err)
		}
		setTestConfigPrivate(t, configPath)

		invocation := resolveConnectServeInvocation("/tmp/rhizome", startingPath, false, false)
		if err := connectClaude(startingPath, invocation, false, io.Discard); err != nil {
			skipUnavailableWindowsAudit(t, err)
			t.Fatalf("connectClaude() error = %v", err)
		}

		data, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read Claude config: %v", err)
		}
		var merged map[string]interface{}
		if err := json.Unmarshal(data, &merged); err != nil {
			t.Fatalf("unmarshal Claude config: %v", err)
		}
		if merged["otherKey"] != "value" {
			t.Fatalf("otherKey = %v, want value", merged["otherKey"])
		}
		servers, ok := merged["mcpServers"].(map[string]interface{})
		if !ok {
			t.Fatalf("Claude mcpServers = %#v, want object", merged["mcpServers"])
		}
		if _, ok := servers["other-server"]; !ok {
			t.Fatal("other-server entry was not preserved")
		}
		entry, ok := servers["rhizome-mcp"].(map[string]interface{})
		if !ok {
			t.Fatalf("rhizome-mcp entry = %#v, want object", servers["rhizome-mcp"])
		}
		if entry["command"] != "/tmp/rhizome" {
			t.Fatalf("Claude command = %v, want /tmp/rhizome", entry["command"])
		}
		args, ok := entry["args"].([]interface{})
		if !ok || len(args) != 3 || args[0] != "serve" || args[1] != "--project-root" || args[2] != startingPath {
			t.Fatalf("Claude args = %#v, want [serve --project-root %s]", entry["args"], startingPath)
		}
	})

	t.Run("vscode", func(t *testing.T) {
		startingPath := t.TempDir()
		configPath := filepath.Join(startingPath, ".vscode", "mcp.json")
		if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
			t.Fatalf("create .vscode dir: %v", err)
		}
		initialConfig := map[string]interface{}{
			"servers": map[string]interface{}{
				"other-server": map[string]interface{}{"type": "stdio", "command": "other", "args": []string{"run"}},
			},
			"otherKey": "value",
		}
		initialData, err := json.MarshalIndent(initialConfig, "", "  ")
		if err != nil {
			t.Fatalf("marshal initial VS Code config: %v", err)
		}
		if err := os.WriteFile(configPath, initialData, 0o644); err != nil {
			t.Fatalf("write initial VS Code config: %v", err)
		}
		setTestConfigPrivate(t, configPath)

		var stdout bytes.Buffer
		invocation := resolveConnectServeInvocation("/tmp/rhizome", startingPath, false, false)
		if err := connectVSCode(startingPath, invocation, false, &stdout); err != nil {
			skipUnavailableWindowsAudit(t, err)
			t.Fatalf("connectVSCode() error = %v", err)
		}

		data, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read VS Code config: %v", err)
		}
		var merged map[string]interface{}
		if err := json.Unmarshal(data, &merged); err != nil {
			t.Fatalf("unmarshal VS Code config: %v", err)
		}
		if merged["otherKey"] != "value" {
			t.Fatalf("otherKey = %v, want value", merged["otherKey"])
		}
		servers, ok := merged["servers"].(map[string]interface{})
		if !ok {
			t.Fatalf("VS Code servers = %#v, want object", merged["servers"])
		}
		if _, ok := servers["other-server"]; !ok {
			t.Fatal("other-server entry was not preserved")
		}
		entry, ok := servers["rhizome-mcp"].(map[string]interface{})
		if !ok {
			t.Fatalf("rhizome-mcp entry = %#v, want object", servers["rhizome-mcp"])
		}
		if entry["command"] != "/tmp/rhizome" {
			t.Fatalf("VS Code command = %v, want /tmp/rhizome", entry["command"])
		}
		args, ok := entry["args"].([]interface{})
		if !ok || len(args) != 3 || args[0] != "serve" || args[1] != "--project-root" || args[2] != startingPath {
			t.Fatalf("VS Code args = %#v, want [serve --project-root %s]", entry["args"], startingPath)
		}
		if !strings.Contains(stdout.String(), "Wrote .vscode/mcp.json.") {
			t.Fatalf("VS Code output = %q, want success message", stdout.String())
		}
	})
}

func TestMergeAndWriteJSONConfigReportsParseAndWriteErrors(t *testing.T) {
	malformedPath := filepath.Join(t.TempDir(), "malformed.json")
	if err := os.WriteFile(malformedPath, []byte(`{"mcpServers":`), 0o644); err != nil {
		t.Fatalf("write malformed config: %v", err)
	}
	if err := mergeAndWriteJSONConfig(malformedPath, map[string]interface{}{"mcpServers": map[string]interface{}{}}, "mcpServers", "rhizome-mcp"); err == nil || !strings.Contains(err.Error(), "parse config file") {
		t.Fatalf("mergeAndWriteJSONConfig(malformed) error = %v, want parse config file", err)
	}

	nullPath := filepath.Join(t.TempDir(), "null.json")
	if err := os.WriteFile(nullPath, []byte(`null`), 0o644); err != nil {
		t.Fatalf("write null config: %v", err)
	}
	if err := mergeAndWriteJSONConfig(nullPath, map[string]interface{}{"mcpServers": map[string]interface{}{}}, "mcpServers", "rhizome-mcp"); err == nil || !strings.Contains(err.Error(), "parse config file") {
		t.Fatalf("mergeAndWriteJSONConfig(null) error = %v, want parse config file", err)
	}

	nonObjectSectionPath := filepath.Join(t.TempDir(), "bad-section.json")
	if err := os.WriteFile(nonObjectSectionPath, []byte(`{"context_servers":"not-an-object"}`), 0o644); err != nil {
		t.Fatalf("write non-object section config: %v", err)
	}
	if err := mergeAndWriteJSONConfig(nonObjectSectionPath, map[string]interface{}{"context_servers": map[string]interface{}{}}, "context_servers", "rhizome-mcp"); err == nil || !strings.Contains(err.Error(), "must be a JSON object") {
		t.Fatalf("mergeAndWriteJSONConfig(non-object section) error = %v, want JSON object error", err)
	}

	nestedPath := filepath.Join(t.TempDir(), "missing", "nested", "config.json")
	if err := mergeAndWriteJSONConfig(nestedPath, map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "/tmp/rhizome"}}}, "mcpServers", "rhizome-mcp"); err != nil {
		t.Fatalf("mergeAndWriteJSONConfig(auto-mkdir) error = %v", err)
	}
	if _, err := os.Stat(nestedPath); err != nil {
		t.Fatalf("expected nested config file to be created: %v", err)
	}

	invalidPath := filepath.Join(t.TempDir(), "invalid\x00.json")
	if err := mergeAndWriteJSONConfig(invalidPath, map[string]interface{}{"mcpServers": map[string]interface{}{}}, "mcpServers", "rhizome-mcp"); err == nil || !strings.Contains(err.Error(), "stat config file") {
		t.Fatalf("mergeAndWriteJSONConfig(invalid path) error = %v, want stat config file", err)
	}

	parentFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(parentFile, []byte("file"), 0o644); err != nil {
		t.Fatalf("write parent file: %v", err)
	}
	wantParentError := "stat config file"
	if goruntime.GOOS == "windows" {
		// Windows reports this stat failure as a missing path, so mkdir rejects it.
		wantParentError = "create config directory"
	}
	if err := mergeAndWriteJSONConfig(filepath.Join(parentFile, "config.json"), map[string]interface{}{"mcpServers": map[string]interface{}{}}, "mcpServers", "rhizome-mcp"); err == nil || !strings.Contains(err.Error(), wantParentError) {
		t.Fatalf("mergeAndWriteJSONConfig(parent file) error = %v, want %s", err, wantParentError)
	}

	if goruntime.GOOS == "windows" || os.Geteuid() != 0 {
		readOnlyPath := filepath.Join(t.TempDir(), "readonly.json")
		if err := os.WriteFile(readOnlyPath, []byte(`{}`), 0o444); err != nil {
			t.Fatalf("write readonly config: %v", err)
		}
		if err := mergeAndWriteJSONConfig(readOnlyPath, map[string]interface{}{"mcpServers": map[string]interface{}{}}, "mcpServers", "rhizome-mcp"); err == nil || !strings.Contains(err.Error(), "write config file") {
			t.Fatalf("mergeAndWriteJSONConfig(write fail) error = %v, want write config file", err)
		}
	}
}

func TestConnectConfigMergePreservesLargeNumbersAndRejectsTrailingJSON(t *testing.T) {
	newServerConfig := func() map[string]interface{} {
		return map[string]interface{}{
			"mcpServers": map[string]interface{}{
				"rhizome-mcp": map[string]interface{}{
					"command": "/tmp/rhizome",
				},
			},
		}
	}

	for _, tc := range []struct {
		name    string
		content string
	}{
		{
			name:    "plain json preserves large integer in top-level, nested object, and array",
			content: `{"external":9007199254740993,"nested":{"id":9007199254740993},"list":[9007199254740993,1]}`,
		},
		{
			name: "jsonc preserves large integer with comments and trailing comma",
			content: "\xEF\xBB\xBF" + `{
  // unrelated large integer
  "external": 9007199254740993,
  "nested": {
    "id": 9007199254740993, /* block comment */
  },
  "list": [9007199254740993,],
}
// trailing comment
`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatalf("write config: %v", err)
			}
			setTestConfigPrivate(t, path)
			if err := mergeAndWriteJSONConfig(path, newServerConfig(), "mcpServers", "rhizome-mcp"); err != nil {
				skipUnavailableWindowsAudit(t, err)
				t.Fatalf("mergeAndWriteJSONConfig() error = %v", err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read merged config: %v", err)
			}
			text := string(got)
			if count := strings.Count(text, "9007199254740993"); count != 3 {
				t.Fatalf("merged config has %d occurrences of 9007199254740993, want 3:\n%s", count, text)
			}
			if strings.Contains(text, "9007199254740992") {
				t.Fatalf("merged config rounded large integer to 9007199254740992:\n%s", text)
			}
			if !strings.Contains(text, `"rhizome-mcp"`) {
				t.Fatalf("merged config missing added server entry:\n%s", text)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		content string
	}{
		{name: "second json object", content: `{"external":1}{"extra":2}`},
		{name: "trailing number", content: `{"external":1} 123`},
		{name: "trailing null", content: `{"external":1} null`},
		{name: "trailing token", content: `{"external":1} trailing`},
	} {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "trailing.json")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatalf("write trailing config: %v", err)
			}
			err := mergeAndWriteJSONConfig(path, newServerConfig(), "mcpServers", "rhizome-mcp")
			if err == nil || !strings.Contains(err.Error(), "parse config file") {
				t.Fatalf("mergeAndWriteJSONConfig(%q) error = %v, want parse config file error", tc.content, err)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read config after rejected merge: %v", err)
			}
			if string(after) != tc.content {
				t.Fatalf("original bytes changed: got %q, want %q", after, tc.content)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		content string
	}{
		{name: "empty file", content: ``},
		{name: "whitespace only", content: "  \n\t\n"},
		{name: "comment only jsonc", content: "// just a comment\n/* nothing else */\n"},
	} {
		t.Run("allows "+tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "blank.json")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatalf("write blank config: %v", err)
			}
			setTestConfigPrivate(t, path)
			if err := mergeAndWriteJSONConfig(path, newServerConfig(), "mcpServers", "rhizome-mcp"); err != nil {
				skipUnavailableWindowsAudit(t, err)
				t.Fatalf("mergeAndWriteJSONConfig(%q) error = %v", tc.name, err)
			}
			cfg := readJSONMap(t, path)
			if _, ok := cfg["mcpServers"].(map[string]interface{})["rhizome-mcp"]; !ok {
				t.Fatalf("missing rhizome-mcp in merged blank config: %#v", cfg)
			}
		})
	}
}

func initTestProjectDir(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create project dir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, projectconfig.IdentityFileName), []byte(`{"version":1,"project_id":"01ARZ3NDEKTSV4RRFFQ69G5FAV"}`), 0o644); err != nil {
		t.Fatalf("write identity file: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve project dir symlinks: %v", err)
	}
	return resolved
}

func setTestHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPDATA", "")
}

func readJSONMap(t *testing.T, path string) map[string]interface{} {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read JSON file %s: %v", path, err)
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal JSON file %s: %v", path, err)
	}
	return parsed
}

func toStringSlice(t *testing.T, raw interface{}) []string {
	t.Helper()
	items, ok := raw.([]interface{})
	if !ok {
		t.Fatalf("expected []interface{}, got %T (%#v)", raw, raw)
	}
	out := make([]string, len(items))
	for i, item := range items {
		str, ok := item.(string)
		if !ok {
			t.Fatalf("expected string at index %d, got %T", i, item)
		}
		out[i] = str
	}
	return out
}

func TestRunConnectNewTargetsProjectScopedAndNonDestructiveMerge(t *testing.T) {
	tests := []struct {
		target     string
		configKey  string
		relPath    func(projectRoot, home string) string
		extraTop   map[string]interface{}
		otherEntry map[string]interface{}
	}{
		{
			target:     "cursor",
			configKey:  "mcpServers",
			relPath:    func(projectRoot, _ string) string { return filepath.Join(projectRoot, ".cursor", "mcp.json") },
			extraTop:   map[string]interface{}{"cursorSetting": true},
			otherEntry: map[string]interface{}{"command": "other-cursor", "args": []string{"--stdio"}},
		},
		{
			target:     "windsurf",
			configKey:  "mcpServers",
			relPath:    func(_, home string) string { return filepath.Join(home, ".codeium", "windsurf", "mcp_config.json") },
			extraTop:   map[string]interface{}{"windsurfSetting": "keep"},
			otherEntry: map[string]interface{}{"command": "other-windsurf", "args": []string{"serve"}},
		},
		{
			target:     "zed",
			configKey:  "context_servers",
			relPath:    func(projectRoot, _ string) string { return filepath.Join(projectRoot, ".zed", "settings.json") },
			extraTop:   map[string]interface{}{"theme": "One Dark", "tab_size": float64(4)},
			otherEntry: map[string]interface{}{"command": "other-zed", "args": []string{"mcp"}},
		},
		{
			target:     "gemini",
			configKey:  "mcpServers",
			relPath:    func(projectRoot, _ string) string { return filepath.Join(projectRoot, ".gemini", "settings.json") },
			extraTop:   map[string]interface{}{"selectedAuthType": "oauth-personal"},
			otherEntry: map[string]interface{}{"command": "other-gemini", "args": []string{"run"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.target+"/create_and_print", func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "home")
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatalf("create home dir: %v", err)
			}
			setTestHome(t, home)
			projectRoot := initTestProjectDir(t, filepath.Join(t.TempDir(), "repo"))
			configPath := tc.relPath(projectRoot, home)

			var printOut bytes.Buffer
			if err := Run(context.Background(), projectRoot, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
				Target:    tc.target,
				PrintOnly: true,
			}, os.UserHomeDir, &printOut, io.Discard); err != nil {
				t.Fatalf("runConnect(%s, printOnly) error = %v", tc.target, err)
			}
			if _, err := os.Stat(configPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s --print unexpectedly created %s", tc.target, configPath)
			}
			var printed map[string]interface{}
			if err := json.Unmarshal(printOut.Bytes(), &printed); err != nil {
				t.Fatalf("unmarshal %s print output: %v", tc.target, err)
			}
			printedServers := printed[tc.configKey].(map[string]interface{})
			printedEntry := printedServers["rhizome-mcp"].(map[string]interface{})
			if _, hasType := printedEntry["type"]; hasType {
				t.Fatalf("%s entry unexpectedly included type field: %#v", tc.target, printedEntry)
			}

			if err := Run(context.Background(), projectRoot, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
				Target: tc.target,
			}, os.UserHomeDir, io.Discard, io.Discard); err != nil {
				t.Fatalf("runConnect(%s) error = %v", tc.target, err)
			}
			written := readJSONMap(t, configPath)
			servers := written[tc.configKey].(map[string]interface{})
			entry := servers["rhizome-mcp"].(map[string]interface{})
			if entry["command"] != "/tmp/rhizome" {
				t.Fatalf("%s command = %v, want /tmp/rhizome", tc.target, entry["command"])
			}
			wantArgs := []string{"serve", "--project-root", projectRoot}
			if gotArgs := toStringSlice(t, entry["args"]); !slices.Equal(gotArgs, wantArgs) {
				t.Fatalf("%s args = %v, want %v", tc.target, gotArgs, wantArgs)
			}
		})

		t.Run(tc.target+"/non_destructive_merge", func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "home")
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatalf("create home dir: %v", err)
			}
			setTestHome(t, home)
			projectRoot := initTestProjectDir(t, filepath.Join(t.TempDir(), "repo"))
			configPath := tc.relPath(projectRoot, home)
			if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
				t.Fatalf("create config parent dir: %v", err)
			}

			seed := map[string]interface{}{
				tc.configKey: map[string]interface{}{
					"existing-server": tc.otherEntry,
				},
			}
			for key, value := range tc.extraTop {
				seed[key] = value
			}
			seedBytes, err := json.MarshalIndent(seed, "", "  ")
			if err != nil {
				t.Fatalf("marshal seed config: %v", err)
			}
			if err := os.WriteFile(configPath, seedBytes, 0o644); err != nil {
				t.Fatalf("write seed config: %v", err)
			}
			setTestConfigPrivate(t, configPath)

			if err := Run(context.Background(), projectRoot, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
				Target: tc.target,
			}, os.UserHomeDir, io.Discard, io.Discard); err != nil {
				skipUnavailableWindowsAudit(t, err)
				t.Fatalf("runConnect(%s) merge error = %v", tc.target, err)
			}

			merged := readJSONMap(t, configPath)
			for key, wantValue := range tc.extraTop {
				if merged[key] != wantValue {
					t.Fatalf("%s top-level key %q = %#v, want %#v", tc.target, key, merged[key], wantValue)
				}
			}
			servers := merged[tc.configKey].(map[string]interface{})
			if _, ok := servers["existing-server"]; !ok {
				t.Fatalf("%s did not preserve existing-server entry", tc.target)
			}
			if _, ok := servers["rhizome-mcp"]; !ok {
				t.Fatalf("%s did not add rhizome-mcp entry", tc.target)
			}
		})
	}
}

func TestRunConnectGlobalTargetsUseUserHomeDirAndSkipDiscovery(t *testing.T) {
	outsideDir := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatalf("create home dir: %v", err)
	}
	setTestHome(t, home)

	fileTargets := []struct {
		target    string
		configKey string
		wantType  bool
		path      string
	}{
		{target: "claude", configKey: "mcpServers", wantType: true, path: filepath.Join(home, ".claude.json")},
		{target: "cursor", configKey: "mcpServers", wantType: false, path: filepath.Join(home, ".cursor", "mcp.json")},
		{target: "windsurf", configKey: "mcpServers", wantType: false, path: filepath.Join(home, ".codeium", "windsurf", "mcp_config.json")},
		{target: "zed", configKey: "context_servers", wantType: false, path: resolveZedGlobalConfigPath(home)},
		{target: "gemini", configKey: "mcpServers", wantType: false, path: filepath.Join(home, ".gemini", "settings.json")},
	}

	for _, tc := range fileTargets {
		t.Run(tc.target, func(t *testing.T) {
			var stdout bytes.Buffer
			if err := Run(context.Background(), outsideDir, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
				Target: tc.target,
				Global: true,
			}, os.UserHomeDir, &stdout, io.Discard); err != nil {
				t.Fatalf("runConnect(%s --global) error = %v", tc.target, err)
			}
			if !strings.Contains(stdout.String(), "Wrote "+tc.path+".") {
				t.Fatalf("%s output = %q, want confirmation containing %q", tc.target, stdout.String(), tc.path)
			}
			cfg := readJSONMap(t, tc.path)
			servers := cfg[tc.configKey].(map[string]interface{})
			entry := servers["rhizome-mcp"].(map[string]interface{})
			if tc.wantType && entry["type"] != "stdio" {
				t.Fatalf("%s global type = %v, want stdio", tc.target, entry["type"])
			}
			if gotArgs := toStringSlice(t, entry["args"]); !slices.Equal(gotArgs, []string{"serve"}) {
				t.Fatalf("%s global args = %v, want [serve]", tc.target, gotArgs)
			}
		})
	}

	t.Run("vscode_global_without_print_errors", func(t *testing.T) {
		err := Run(context.Background(), outsideDir, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
			Target: "vscode",
			Global: true,
		}, os.UserHomeDir, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "workspace-scoped") || !strings.Contains(err.Error(), "--print") {
			t.Fatalf("vscode --global error = %v, want workspace-scoped message naming --print", err)
		}
	})

	t.Run("vscode_global_with_print_succeeds", func(t *testing.T) {
		var stdout bytes.Buffer
		if err := Run(context.Background(), outsideDir, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
			Target:    "vscode",
			Global:    true,
			PrintOnly: true,
		}, os.UserHomeDir, &stdout, io.Discard); err != nil {
			t.Fatalf("vscode --global --print error = %v", err)
		}
		var cfg map[string]interface{}
		if err := json.Unmarshal(stdout.Bytes(), &cfg); err != nil {
			t.Fatalf("unmarshal vscode global snippet: %v", err)
		}
		entry := cfg["servers"].(map[string]interface{})["rhizome-mcp"].(map[string]interface{})
		if gotArgs := toStringSlice(t, entry["args"]); !slices.Equal(gotArgs, []string{"serve"}) {
			t.Fatalf("vscode global args = %v, want [serve]", gotArgs)
		}
	})

	t.Run("codex_global_print", func(t *testing.T) {
		var stdout bytes.Buffer
		if err := Run(context.Background(), outsideDir, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
			Target:    "codex",
			Global:    true,
			PrintOnly: true,
		}, os.UserHomeDir, &stdout, io.Discard); err != nil {
			t.Fatalf("codex --global --print error = %v", err)
		}
		if !strings.Contains(stdout.String(), `args = ["serve"]`) {
			t.Fatalf("codex global output = %q, want args = [\"serve\"]", stdout.String())
		}
	})

	t.Run("json_global", func(t *testing.T) {
		var stdout bytes.Buffer
		if err := Run(context.Background(), outsideDir, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
			Target: "json",
			Global: true,
		}, os.UserHomeDir, &stdout, io.Discard); err != nil {
			t.Fatalf("json --global error = %v", err)
		}
		var cfg map[string]interface{}
		if err := json.Unmarshal(stdout.Bytes(), &cfg); err != nil {
			t.Fatalf("unmarshal json global output: %v", err)
		}
		entry := cfg["mcpServers"].(map[string]interface{})["rhizome-mcp"].(map[string]interface{})
		if gotArgs := toStringSlice(t, entry["args"]); !slices.Equal(gotArgs, []string{"serve"}) {
			t.Fatalf("json global args = %v, want [serve]", gotArgs)
		}
	})

}

func TestRunConnectProjectRootProfileAndToolsets(t *testing.T) {
	baseDir := t.TempDir()
	otherRepo := initTestProjectDir(t, filepath.Join(baseDir, "other-repo"))
	outsideDir := filepath.Join(baseDir, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatalf("create outside dir: %v", err)
	}
	uninitSubdir := filepath.Join(otherRepo, "uninit-subdir")
	if err := os.MkdirAll(uninitSubdir, 0o755); err != nil {
		t.Fatalf("create uninit subdir: %v", err)
	}

	t.Run("explicit_absolute_project_root_with_profile", func(t *testing.T) {
		var stdout bytes.Buffer
		if err := Run(context.Background(), outsideDir, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
			Target:      "cursor",
			ProjectRoot: otherRepo,
			ToolProfile: "read-only",
		}, os.UserHomeDir, &stdout, io.Discard); err != nil {
			t.Fatalf("runConnect(--project-root) error = %v", err)
		}
		cfg := readJSONMap(t, filepath.Join(otherRepo, ".cursor", "mcp.json"))
		entry := cfg["mcpServers"].(map[string]interface{})["rhizome-mcp"].(map[string]interface{})
		wantArgs := []string{"serve", "--project-root", otherRepo, "--profile", "read-only"}
		if gotArgs := toStringSlice(t, entry["args"]); !slices.Equal(gotArgs, wantArgs) {
			t.Fatalf("args = %v, want %v", gotArgs, wantArgs)
		}
	})

	t.Run("explicit_relative_project_root_with_toolsets", func(t *testing.T) {
		var stdout bytes.Buffer
		if err := Run(context.Background(), outsideDir, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
			Target:      "json",
			PrintOnly:   true,
			BareCommand: true,
			ProjectRoot: "../other-repo",
			Toolsets:    "issues,planning",
		}, os.UserHomeDir, &stdout, io.Discard); err != nil {
			t.Fatalf("runConnect(relative --project-root) error = %v", err)
		}
		var cfg map[string]interface{}
		if err := json.Unmarshal(stdout.Bytes(), &cfg); err != nil {
			t.Fatalf("unmarshal json output: %v", err)
		}
		entry := cfg["mcpServers"].(map[string]interface{})["rhizome-mcp"].(map[string]interface{})
		if entry["command"] != "rhizome-mcp" {
			t.Fatalf("command = %v, want rhizome-mcp", entry["command"])
		}
		wantArgs := []string{"serve", "--project-root", otherRepo, "--toolsets", "issues,planning"}
		if gotArgs := toStringSlice(t, entry["args"]); !slices.Equal(gotArgs, wantArgs) {
			t.Fatalf("args = %v, want %v", gotArgs, wantArgs)
		}
	})

	t.Run("rejects_uninitialized_explicit_project_root", func(t *testing.T) {
		err := Run(context.Background(), outsideDir, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
			Target:      "claude",
			ProjectRoot: uninitSubdir,
		}, os.UserHomeDir, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "no rhizome-mcp project found") {
			t.Fatalf("error = %v, want clear uninitialized project error", err)
		}
	})

	t.Run("direct_validation_guards", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			opts cliadapter.ConnectOptions
			want string
		}{
			{
				name: "global_and_project_root",
				opts: cliadapter.ConnectOptions{Target: "claude", Global: true, ProjectRoot: otherRepo},
				want: "mutually exclusive",
			},
			{
				name: "profile_and_toolsets",
				opts: cliadapter.ConnectOptions{Target: "claude", Global: true, ToolProfile: "agent", Toolsets: "issues"},
				want: "mutually exclusive",
			},
			{
				name: "invalid_profile",
				opts: cliadapter.ConnectOptions{Target: "claude", Global: true, ToolProfile: "bogus"},
				want: "valid profiles",
			},
			{
				name: "invalid_toolsets",
				opts: cliadapter.ConnectOptions{Target: "claude", Global: true, Toolsets: "bogus"},
				want: "valid toolsets",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				err := Run(context.Background(), outsideDir, "/tmp/rhizome", "", false, tc.opts, os.UserHomeDir, io.Discard, io.Discard)
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error = %v, want substring %q", err, tc.want)
				}
			})
		}
	})
}

func TestConnectSupportsJSONCAndPlatformZedPaths(t *testing.T) {
	t.Run("zed_and_gemini_jsonc_merge", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "home")
		setTestHome(t, home)
		projectRoot := initTestProjectDir(t, filepath.Join(t.TempDir(), "repo"))

		zedPath := filepath.Join(projectRoot, ".zed", "settings.json")
		if err := os.MkdirAll(filepath.Dir(zedPath), 0o755); err != nil {
			t.Fatalf("mkdir .zed: %v", err)
		}
		zedJSONC := "\xEF\xBB\xBF" + `{
  // Zed default settings header
  "theme": "One Dark",
  "telemetry": {
    "metrics": false, /* block comment with newline
    preserved */
  },
  "languages": ["Go", "JSON",],
  "docs_url": "https://zed.dev/docs//settings,json",
  "escaped": "quote\"inside\\//not-a-comment",
  "context_servers": {
    "existing-server": {
      "command": "other",
      "args": ["serve",],
    },
  },
}
`
		if err := os.WriteFile(zedPath, []byte(zedJSONC), 0o644); err != nil {
			t.Fatalf("write zed jsonc: %v", err)
		}
		setTestConfigPrivate(t, zedPath)

		var stdout bytes.Buffer
		if err := Run(context.Background(), projectRoot, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
			Target: "zed",
		}, os.UserHomeDir, &stdout, io.Discard); err != nil {
			skipUnavailableWindowsAudit(t, err)
			t.Fatalf("runConnect(zed on JSONC) error = %v", err)
		}
		if !strings.Contains(stdout.String(), "Wrote "+zedPath+".") {
			t.Fatalf("stdout = %q, want Wrote %s.", stdout.String(), zedPath)
		}
		zedCfg := readJSONMap(t, zedPath)
		if zedCfg["docs_url"] != "https://zed.dev/docs//settings,json" {
			t.Fatalf("docs_url corrupted: %v", zedCfg["docs_url"])
		}
		if zedCfg["escaped"] != `quote"inside\//not-a-comment` {
			t.Fatalf("escaped corrupted: %q", zedCfg["escaped"])
		}
		ctxServers := zedCfg["context_servers"].(map[string]interface{})
		if _, ok := ctxServers["existing-server"]; !ok {
			t.Fatalf("lost existing-server entry")
		}
		if _, ok := ctxServers["rhizome-mcp"]; !ok {
			t.Fatalf("missing rhizome-mcp entry")
		}

		geminiPath := filepath.Join(projectRoot, ".gemini", "settings.json")
		if err := os.MkdirAll(filepath.Dir(geminiPath), 0o755); err != nil {
			t.Fatalf("mkdir .gemini: %v", err)
		}
		if err := os.WriteFile(geminiPath, []byte("// Only comments in existing Gemini settings\n/* trailing empty */\n"), 0o644); err != nil {
			t.Fatalf("write comment-only gemini settings: %v", err)
		}
		setTestConfigPrivate(t, geminiPath)
		if err := Run(context.Background(), projectRoot, "/tmp/rhizome", "", false, cliadapter.ConnectOptions{
			Target: "gemini",
		}, os.UserHomeDir, &stdout, io.Discard); err != nil {
			skipUnavailableWindowsAudit(t, err)
			t.Fatalf("runConnect(gemini comment-only) error = %v", err)
		}
		geminiCfg := readJSONMap(t, geminiPath)
		if _, ok := geminiCfg["mcpServers"].(map[string]interface{})["rhizome-mcp"]; !ok {
			t.Fatalf("missing rhizome-mcp in gemini settings")
		}
	})

	t.Run("rejects_malformed_jsonc_without_clobbering", func(t *testing.T) {
		for _, bad := range []string{
			`{"a": 1 /* unterminated`,
			`{"a": 1,,}`,
			`[,]`,
			`{"a": [,]}`,
			`{"timeout":1/* note */000}`,
		} {
			badPath := filepath.Join(t.TempDir(), "bad.json")
			if err := os.WriteFile(badPath, []byte(bad), 0o644); err != nil {
				t.Fatalf("write bad jsonc: %v", err)
			}
			err := mergeAndWriteJSONConfig(badPath, map[string]interface{}{"context_servers": map[string]interface{}{}}, "context_servers", "rhizome-mcp")
			if err == nil || !strings.Contains(err.Error(), "parse config file") {
				t.Fatalf("mergeAndWriteJSONConfig(%q) error = %v, want parse config file error", bad, err)
			}
			after, err := os.ReadFile(badPath)
			if err != nil {
				t.Fatalf("read bad jsonc after merge: %v", err)
			}
			if string(after) != bad {
				t.Fatalf("malformed config modified: got %q, want %q", after, bad)
			}
		}
	})

	t.Run("resolveZedGlobalConfigPathForOS", func(t *testing.T) {
		home := filepath.Join(string(filepath.Separator), "home", "tester")
		makeEnv := func(vals map[string]string) func(string) string {
			return func(k string) string { return vals[k] }
		}
		makeDirs := func(dirs ...string) func(string) bool {
			set := make(map[string]bool, len(dirs))
			for _, d := range dirs {
				set[filepath.Clean(d)] = true
			}
			return func(p string) bool { return set[filepath.Clean(p)] }
		}

		winAppData := filepath.Join(home, "RoamingCfg")
		if got, want := resolveZedGlobalConfigPathForOS("windows", home, makeEnv(map[string]string{"APPDATA": winAppData}), makeDirs()), filepath.Join(winAppData, "Zed", "settings.json"); got != want {
			t.Fatalf("windows APPDATA path = %q, want %q", got, want)
		}
		if got, want := resolveZedGlobalConfigPathForOS("windows", home, makeEnv(nil), makeDirs()), filepath.Join(home, "AppData", "Roaming", "Zed", "settings.json"); got != want {
			t.Fatalf("windows fallback path = %q, want %q", got, want)
		}

		customXDG := filepath.Join(home, "custom-xdg")
		if got, want := resolveZedGlobalConfigPathForOS("linux", home, makeEnv(map[string]string{"XDG_CONFIG_HOME": customXDG}), makeDirs(filepath.Join(home, ".var", "app", "dev.zed.Zed", "config", "zed"))), filepath.Join(customXDG, "zed", "settings.json"); got != want {
			t.Fatalf("linux XDG_CONFIG_HOME path = %q, want %q", got, want)
		}

		flatpakDir := filepath.Join(home, ".var", "app", "dev.zed.Zed", "config", "zed")
		if got, want := resolveZedGlobalConfigPathForOS("linux", home, makeEnv(nil), makeDirs(flatpakDir)), filepath.Join(flatpakDir, "settings.json"); got != want {
			t.Fatalf("linux Flatpak path = %q, want %q", got, want)
		}
		if got, want := resolveZedGlobalConfigPathForOS("linux", home, makeEnv(map[string]string{"XDG_CONFIG_HOME": filepath.Join(home, ".config")}), makeDirs(flatpakDir)), filepath.Join(flatpakDir, "settings.json"); got != want {
			t.Fatalf("linux default-XDG Flatpak path = %q, want %q", got, want)
		}

		standardDir := filepath.Join(home, ".config", "zed")
		if got, want := resolveZedGlobalConfigPathForOS("linux", home, makeEnv(nil), makeDirs(standardDir, flatpakDir)), filepath.Join(standardDir, "settings.json"); got != want {
			t.Fatalf("linux standard-over-flatpak path = %q, want %q", got, want)
		}
		if got, want := resolveZedGlobalConfigPathForOS("darwin", home, makeEnv(nil), makeDirs()), filepath.Join(home, ".config", "zed", "settings.json"); got != want {
			t.Fatalf("darwin default path = %q, want %q", got, want)
		}
	})
}
