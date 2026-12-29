package connect

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type configSecurity struct {
	restore func(*os.File) error
	verify  func() error
}

func mergeAndWriteJSONConfig(filePath string, newConfig map[string]interface{}, configKey string, serverKey string) (resultErr error) {
	name := filepath.Base(filePath)
	if name == "." || name == string(filepath.Separator) || !filepath.IsLocal(name) || strings.ContainsRune(name, 0) {
		return errors.New("stat config file: invalid destination name")
	}
	dir, err := openConfigDirectory(filepath.Dir(filePath))
	if err != nil {
		return fmt.Errorf("stat config file or create config directory: %w", err)
	}
	published := false
	defer func() {
		if err := dir.Close(); err != nil {
			if published {
				err = fmt.Errorf("config published but directory close failed: %w", err)
			}
			resultErr = errors.Join(resultErr, err)
		}
	}()

	source, err := dir.openSource(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat config file or write config file: %w", err)
	}
	var existingConfig map[string]interface{}
	var originalData []byte
	var security configSecurity
	if source != nil {
		defer func() {
			if err := source.Close(); err != nil {
				if published {
					err = fmt.Errorf("config published but source close failed: %w", err)
				}
				resultErr = errors.Join(resultErr, err)
			}
		}()
		originalData, err = io.ReadAll(source)
		if err != nil {
			return fmt.Errorf("read config file: %w", err)
		}
		normalized, err := normalizeJSONC(originalData)
		if err != nil {
			return fmt.Errorf("parse config file: %w", err)
		}
		if len(bytes.TrimSpace(normalized)) > 0 {
			decoder := json.NewDecoder(bytes.NewReader(normalized))
			decoder.UseNumber()
			if err := decoder.Decode(&existingConfig); err != nil {
				return fmt.Errorf("parse config file: %w", err)
			}
			var trailing any
			if err := decoder.Decode(&trailing); err != io.EOF {
				if err == nil {
					return errors.New("parse config file: unexpected trailing JSON data")
				}
				return fmt.Errorf("parse config file: %w", err)
			}
			if existingConfig == nil {
				return fmt.Errorf("parse config file: expected a JSON object")
			}
		}
	}

	if existingConfig == nil {
		existingConfig = make(map[string]interface{})
	}

	rawServers, exists := existingConfig[configKey]
	var servers map[string]interface{}
	if !exists || rawServers == nil {
		servers = make(map[string]interface{})
		existingConfig[configKey] = servers
	} else {
		var ok bool
		servers, ok = rawServers.(map[string]interface{})
		if !ok {
			return fmt.Errorf("parse config file: %q must be a JSON object", configKey)
		}
	}

	newServer := newConfig[configKey].(map[string]interface{})[serverKey]
	servers[serverKey] = newServer

	data, err := json.MarshalIndent(existingConfig, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	if source != nil {
		security, err = captureConfigSecurity(source)
		if err != nil {
			return fmt.Errorf("read config security: %w", err)
		}
	}

	stage, err := dir.createStage(source != nil)
	if err != nil {
		return fmt.Errorf("write config file: %w", err)
	}
	stageClosed := false
	defer func() {
		if !stageClosed {
			if err := stage.Close(); err != nil {
				if published {
					err = fmt.Errorf("config published but staging cleanup failed: %w", err)
				}
				resultErr = errors.Join(resultErr, err)
			}
		}
	}()
	if _, err := stage.file.Write(data); err != nil {
		return fmt.Errorf("write config file: %w", err)
	}
	if source != nil {
		if err := security.restore(stage.file); err != nil {
			return fmt.Errorf("preserve config security: %w", err)
		}
	} else if err := setNewConfigSecurity(stage.file); err != nil {
		return fmt.Errorf("set config security: %w", err)
	}
	if err := stage.file.Sync(); err != nil {
		return fmt.Errorf("write config file: %w", err)
	}
	if err := stage.sync(); err != nil {
		return fmt.Errorf("sync config staging directory: %w", err)
	}
	if _, err := stage.file.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("verify staging file: %w", err)
	}
	staged, err := io.ReadAll(stage.file)
	if err != nil || !bytes.Equal(staged, data) {
		if err == nil {
			err = errors.New("staged config changed during update")
		}
		return fmt.Errorf("verify staging file: %w", err)
	}
	if err := verifyConfigSource(dir, name, source, security, originalData); err != nil {
		return err
	}
	if err := stage.publish(name, source != nil); err != nil {
		return fmt.Errorf("write config file: %w", err)
	}
	published = true
	err = stage.Close()
	stageClosed = true
	if err != nil {
		return fmt.Errorf("config published but staging cleanup failed: %w", err)
	}
	if err := dir.sync(); err != nil {
		return fmt.Errorf("config published but directory sync failed: %w", err)
	}
	return nil
}

func verifyConfigSource(dir *configDirectory, name string, source *os.File, security configSecurity, originalData []byte) error {
	if source != nil {
		if _, err := source.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("verify original config: %w", err)
		}
		current, err := io.ReadAll(source)
		if err != nil || !bytes.Equal(current, originalData) {
			if err == nil {
				err = errors.New("config content changed during update")
			}
			return fmt.Errorf("verify original config: %w", err)
		}
		if err := security.verify(); err != nil {
			return fmt.Errorf("verify config security: %w", err)
		}
	}
	if err := dir.sourceMatches(name, source); err != nil {
		return fmt.Errorf("verify config destination: %w", err)
	}
	return nil
}

func newConfigTempPath(dir string) (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return filepath.Join(dir, fmt.Sprintf(".rhizome-config-%x", random)), nil
}

// normalizeJSONC strips UTF-8 BOM, // and /* */ comments, and trailing commas
// outside string literals so strict encoding/json can parse Zed and Gemini JSONC configs.
func normalizeJSONC(src []byte) ([]byte, error) {
	src = bytes.TrimPrefix(src, []byte{0xEF, 0xBB, 0xBF})
	stripped, err := stripJSONComments(src)
	if err != nil {
		return nil, err
	}
	return stripTrailingCommasJSON(stripped), nil
}

func stripJSONComments(src []byte) ([]byte, error) {
	out := make([]byte, 0, len(src))
	inString := false
	for i := 0; i < len(src); i++ {
		b := src[i]
		if inString {
			out = append(out, b)
			if b == '\\' && i+1 < len(src) {
				i++
				out = append(out, src[i])
			} else if b == '"' {
				inString = false
			}
			continue
		}
		if b == '"' {
			inString = true
			out = append(out, b)
			continue
		}
		if b == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				if i < len(src) && src[i] == '\n' {
					out = append(out, '\n')
				}
				continue
			}
			if src[i+1] == '*' {
				out = append(out, ' ')
				i += 2
				closed := false
				for i < len(src) {
					if src[i] == '*' && i+1 < len(src) && src[i+1] == '/' {
						i++
						closed = true
						break
					}
					if src[i] == '\n' {
						out = append(out, '\n')
					}
					i++
				}
				if !closed {
					return nil, errors.New("unterminated block comment")
				}
				continue
			}
		}
		out = append(out, b)
	}
	return out, nil
}

func stripTrailingCommasJSON(src []byte) []byte {
	out := make([]byte, 0, len(src))
	inString := false
	var prevSig byte
	for i := 0; i < len(src); i++ {
		b := src[i]
		if inString {
			out = append(out, b)
			if b == '\\' && i+1 < len(src) {
				i++
				out = append(out, src[i])
			} else if b == '"' {
				inString = false
			}
			continue
		}
		if b == '"' {
			inString = true
			prevSig = '"'
			out = append(out, b)
			continue
		}
		if b == ',' {
			j := i + 1
			for j < len(src) && isJSONWhitespace(src[j]) {
				j++
			}
			if j < len(src) && (src[j] == '}' || src[j] == ']') &&
				prevSig != 0 && prevSig != '{' && prevSig != '[' && prevSig != ',' {
				continue
			}
		}
		if !isJSONWhitespace(b) {
			prevSig = b
		}
		out = append(out, b)
	}
	return out
}

func isJSONWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}
