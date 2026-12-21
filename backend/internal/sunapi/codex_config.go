package sunapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	codexauth "github.com/router-for-me/CLIProxyAPI/v7/internal/auth/codex"
)

func (w *ConfigWriter) syncCodexCredentials(channels []Channel) error {
	if strings.TrimSpace(w.authDir) == "" {
		return nil
	}
	if err := os.MkdirAll(w.authDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(w.authDir, 0o700); err != nil {
		return err
	}
	wanted := make(map[string]struct{})
	for _, channel := range channels {
		if channel.Type != codexChannelType {
			continue
		}
		credentials, err := parseCodexCredentialEntries(channel.APIKey)
		if err != nil {
			return fmt.Errorf("channel %d has invalid Codex credentials: %w", channel.ID, err)
		}
		for index, credential := range credentials {
			if strings.TrimSpace(credential.AccessToken) == "" || strings.TrimSpace(credential.AccountID) == "" {
				return fmt.Errorf("channel %d credential %d must include an access token and account ID", channel.ID, index+1)
			}
			seed := strings.Join([]string{fmt.Sprint(channel.ID), credential.AccountID, credential.Email, fmt.Sprint(index)}, "\x00")
			digest := sha256.Sum256([]byte(seed))
			name := "sunapi-channel-" + fmt.Sprint(channel.ID) + "-" + hex.EncodeToString(digest[:8]) + ".json"
			wanted[name] = struct{}{}
			metadata := map[string]any{
				"sunapi_channel_id": channel.ID,
				"sunapi_group":      normalizeGroupName(channel.Group),
				"sunapi_models":     strings.Join(modelList(channel.Models), ","),
				"priority":          channel.Priority,
				"weight":            max(1, channel.Weight),
				"disabled":          !channel.Enabled,
			}
			if strings.TrimSpace(channel.Name) != "" {
				metadata["label"] = strings.TrimSpace(channel.Name)
			}
			raw, err := marshalCodexCredential(credential, metadata)
			if err != nil {
				return fmt.Errorf("marshal channel %d Codex credential: %w", channel.ID, err)
			}
			if err := writePrivateFile(filepath.Join(w.authDir, name), raw); err != nil {
				return err
			}
		}
	}
	entries, err := os.ReadDir(w.authDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "sunapi-channel-") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if _, exists := wanted[entry.Name()]; exists {
			continue
		}
		path := filepath.Join(w.authDir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var marker struct {
			ChannelID int64 `json:"sunapi_channel_id"`
		}
		if err := json.Unmarshal(data, &marker); err != nil || marker.ChannelID <= 0 {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func marshalCodexCredential(credential *codexauth.CodexTokenStorage, metadata map[string]any) ([]byte, error) {
	raw, err := json.Marshal(credential)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for key, value := range metadata {
		fields[key] = value
	}
	return json.Marshal(fields)
}

func parseCodexCredentialEntries(raw string) ([]*codexauth.CodexTokenStorage, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("credential is empty")
	}
	var list []json.RawMessage
	if json.Valid([]byte(raw)) {
		if strings.HasPrefix(raw, "[") {
			if err := json.Unmarshal([]byte(raw), &list); err != nil {
				return nil, err
			}
		} else {
			list = []json.RawMessage{json.RawMessage(raw)}
		}
	} else if strings.Contains(raw, "\n") {
		for _, line := range strings.Split(raw, "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				list = append(list, json.RawMessage(line))
			}
		}
	} else {
		list = []json.RawMessage{json.RawMessage(raw)}
	}
	if len(list) == 0 || len(list) > 500 {
		return nil, fmt.Errorf("credential list size is invalid")
	}
	credentials := make([]*codexauth.CodexTokenStorage, 0, len(list))
	for _, item := range list {
		var credential codexauth.CodexTokenStorage
		if err := json.Unmarshal(item, &credential); err != nil {
			return nil, err
		}
		if strings.TrimSpace(credential.Type) != "" && !strings.EqualFold(strings.TrimSpace(credential.Type), "codex") {
			return nil, fmt.Errorf("credential type must be codex")
		}
		credential.Type = "codex"
		credentials = append(credentials, &credential)
	}
	return credentials, nil
}

func writePrivateFile(path string, data []byte) error {
	if runtime.GOOS == "windows" {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
		return os.Chmod(path, 0o600)
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".sunapi-credential-*.tmp")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer func() { _ = os.Remove(temporaryName) }()
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryName, path); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}
