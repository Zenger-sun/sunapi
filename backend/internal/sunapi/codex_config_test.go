package sunapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	sdkauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/auth"
)

func TestParseCodexCredentialEntriesSupportsObjectArrayAndLines(t *testing.T) {
	credential := `{"access_token":"access","refresh_token":"refresh","account_id":"acct","type":"codex"}`
	for name, raw := range map[string]string{
		"object": credential,
		"array":  `[` + credential + `,` + credential + `]`,
		"lines":  credential + "\n" + credential,
	} {
		t.Run(name, func(t *testing.T) {
			entries, err := parseCodexCredentialEntries(raw)
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if name != "object" {
				want = 2
			}
			if len(entries) != want {
				t.Fatalf("credential count = %d, want %d", len(entries), want)
			}
			if entries[0].Type != "codex" {
				t.Fatalf("credential type = %q, want codex", entries[0].Type)
			}
		})
	}
}

func TestConfigWriterSyncsCodexPoolWithPrivateFilesAndPreservesExternalAuth(t *testing.T) {
	root := t.TempDir()
	store, err := OpenStore(filepath.Join(root, "sunapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	channel, err := store.CreateChannel(t.Context(), ChannelPayload{
		Type: codexChannelType, Name: "Team seat", Group: "team", APIKey: `[{"access_token":"access-a","refresh_token":"refresh-a","account_id":"acct-a","email":"a@example.com"},{"access_token":"access-b","refresh_token":"refresh-b","account_id":"acct-b","email":"b@example.com"}]`, Models: "codex-mini-latest", Enabled: true, Weight: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = channel
	authDir := filepath.Join(root, "auths")
	externalAuth := filepath.Join(authDir, "user-managed.json")
	externalReservedPrefixAuth := filepath.Join(authDir, "sunapi-channel-external.json")
	if err := os.MkdirAll(authDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(externalAuth, []byte(`{"type":"codex","access_token":"external"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(externalReservedPrefixAuth, []byte(`{"type":"codex","access_token":"external-prefix"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	writer := NewConfigWriter(store, filepath.Join(root, "config.yaml"), authDir)
	if _, err := writer.Write(t.Context()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(authDir)
	if err != nil {
		t.Fatal(err)
	}
	managed := 0
	for _, entry := range entries {
		if entry.Name() == "user-managed.json" || entry.Name() == "sunapi-channel-external.json" {
			continue
		}
		managed++
		data, err := os.ReadFile(filepath.Join(authDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var credential map[string]any
		if err := json.Unmarshal(data, &credential); err != nil {
			t.Fatal(err)
		}
		if credential["sunapi_group"] != "team" {
			t.Fatalf("sunapi_group = %v, want team", credential["sunapi_group"])
		}
		info, err := os.Stat(filepath.Join(authDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "linux" && info.Mode().Perm() != 0o600 {
			t.Fatalf("managed credential mode = %o, want 600", info.Mode().Perm())
		}
	}
	if managed != 2 {
		t.Fatalf("managed credential count = %d, want 2", managed)
	}
	tokenStore := sdkauth.NewFileTokenStore()
	tokenStore.SetBaseDir(authDir)
	authEntries, err := tokenStore.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	grouped := 0
	for _, authEntry := range authEntries {
		if strings.HasPrefix(authEntry.ID, "sunapi-channel-") && authEntry.Attributes["sunapi_group"] == "team" && authEntry.Attributes["weight"] == "2" {
			grouped++
		}
	}
	if grouped != 2 {
		t.Fatalf("account pool entries with team routing attributes = %d, want 2", grouped)
	}
	for _, path := range []string{externalAuth, externalReservedPrefixAuth} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("external auth was removed: %v", err)
		}
	}
	if err := store.DeleteChannel(t.Context(), channel.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(t.Context()); err != nil {
		t.Fatal(err)
	}
	entries, err = os.ReadDir(authDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("auth directory after channel deletion = %v, want two external auth files", entries)
	}
	for _, entry := range entries {
		if entry.Name() != "user-managed.json" && entry.Name() != "sunapi-channel-external.json" {
			t.Fatalf("managed auth file remained after channel deletion: %s", entry.Name())
		}
	}
}

func TestParseCodexCallbackRequiresStateAndCode(t *testing.T) {
	code, state, err := parseCodexCallback("http://localhost:1455/auth/callback?code=code-value&state=state-value")
	if err != nil || code != "code-value" || state != "state-value" {
		t.Fatalf("callback parse = (%q, %q, %v)", code, state, err)
	}
	if _, _, err := parseCodexCallback("http://localhost:1455/auth/callback?code=code-value"); err == nil {
		t.Fatal("callback without state was accepted")
	}
}

func TestBatchCodexPayloadKeepsAllCredentials(t *testing.T) {
	first := `{"access_token":"access-a","refresh_token":"refresh-a","account_id":"acct-a","type":"codex"}`
	second := `{"access_token":"access-b","refresh_token":"refresh-b","account_id":"acct-b","type":"codex"}`
	payload, err := channelPayloadFromAddRequest(AddChannelRequest{
		Mode: "batch",
		Channel: ChannelPayload{
			Type:   codexChannelType,
			APIKey: first + "\n" + second,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := parseCodexCredentialEntries(payload.APIKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(credentials) != 2 || credentials[0].AccountID != "acct-a" || credentials[1].AccountID != "acct-b" {
		t.Fatalf("batch credentials = %#v", credentials)
	}
}
