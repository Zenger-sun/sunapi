package sunapi

import (
	"context"
	"database/sql"
	"math"
	"path/filepath"
	"testing"
	"time"

	coreusage "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

func TestChannelIDFromCompatProvider(t *testing.T) {
	for _, provider := range []string{"sunapi-17-example", "openai-compatible-sunapi-17-example"} {
		if id, ok := channelIDFromCompatProvider(provider); !ok || id != 17 {
			t.Fatalf("channel ID for %q = %d, %v", provider, id, ok)
		}
	}
}

func TestUsagePluginBillsChannelWhenSourceIsNotAPIKey(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(filepath.Join(t.TempDir(), "sunapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	channel, err := store.CreateChannel(ctx, ChannelPayload{
		Name:             "codex",
		Group:            "default",
		BaseURL:          "https://example.com",
		APIKey:           "upstream-key",
		Models:           "gpt-5.5",
		InputPricePer1K:  0.001,
		OutputPricePer1K: 0.002,
		Enabled:          true,
	})
	if err != nil {
		t.Fatal(err)
	}

	NewUsagePlugin(store).HandleUsage(ctx, coreusage.Record{
		Provider:    "codex",
		Source:      "codex-user@example.com",
		Model:       "gpt-5.5",
		Alias:       "gpt-5.5",
		RequestedAt: time.Now(),
		Detail: coreusage.Detail{
			InputTokens:     1000,
			OutputTokens:    1000,
			ReasoningTokens: 400,
			TotalTokens:     2000,
		},
	})

	logs, err := store.ListUsageLogs(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("got %d usage logs, want 1", len(logs))
	}
	wantCost := UsageCostForModel(channel, Settings{}, 1, "gpt-5.5", 1000, 1000)
	if logs[0].CompletionTokens != 1000 || logs[0].TotalTokens != 2000 {
		t.Fatalf("unexpected output and total tokens: %d, %d", logs[0].CompletionTokens, logs[0].TotalTokens)
	}
	if logs[0].ChannelID != channel.ID {
		t.Fatalf("usage log channel ID = %d, want %d", logs[0].ChannelID, channel.ID)
	}
	if math.Abs(logs[0].Cost-wantCost) > 0.0000001 {
		t.Fatalf("usage log cost = %v, want %v", logs[0].Cost, wantCost)
	}

	updated, err := store.GetChannel(ctx, channel.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if updated.UsedQuota != quotaFromCost(wantCost) {
		t.Fatalf("channel used quota = %d, want %d", updated.UsedQuota, quotaFromCost(wantCost))
	}
}

func TestUsagePluginTracksAccountsWithinOneCodexChannel(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(filepath.Join(t.TempDir(), "sunapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	channel, err := store.CreateChannel(ctx, ChannelPayload{
		Type:             codexChannelType,
		Name:             "Shared Codex channel",
		Group:            "default",
		APIKey:           `[{"access_token":"token-a","account_id":"acct-a","email":"a@example.com"},{"access_token":"token-b","account_id":"acct-b","email":"b@example.com"}]`,
		Models:           "gpt-5.5",
		InputPricePer1K:  0.001,
		OutputPricePer1K: 0.002,
		Enabled:          true,
	})
	if err != nil {
		t.Fatal(err)
	}

	plugin := NewUsagePlugin(store)
	for _, account := range []struct {
		id    string
		email string
		token int64
	}{
		{id: "acct-a", email: "a@example.com", token: 1000},
		{id: "acct-b", email: "b@example.com", token: 3000},
	} {
		plugin.HandleUsage(ctx, coreusage.Record{
			Provider:     "codex",
			ChannelID:    channel.ID,
			AccountID:    account.id,
			AccountEmail: account.email,
			Source:       account.email,
			Model:        "gpt-5.5",
			Alias:        "gpt-5.5",
			RequestedAt:  time.Now(),
			Detail: coreusage.Detail{
				InputTokens: account.token,
				TotalTokens: account.token,
			},
		})
	}

	logs, err := store.ListUsageLogs(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 2 {
		t.Fatalf("got %d usage logs, want 2", len(logs))
	}
	for _, log := range logs {
		if log.ChannelID != channel.ID {
			t.Fatalf("usage log channel ID = %d, want %d", log.ChannelID, channel.ID)
		}
		if log.AccountID == "" || log.AccountEmail == "" {
			t.Fatalf("usage log account identity is missing: %+v", log)
		}
	}

	dashboard, err := store.Dashboard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(dashboard.TopAccounts) != 2 {
		t.Fatalf("dashboard top account count = %d, want 2", len(dashboard.TopAccounts))
	}
	if dashboard.TopAccounts[0].AccountID != "acct-b" || dashboard.TopAccounts[0].Tokens != 3000 {
		t.Fatalf("first dashboard account = %+v, want acct-b with 3000 tokens", dashboard.TopAccounts[0])
	}
	if dashboard.TopAccounts[1].AccountID != "acct-a" || dashboard.TopAccounts[1].Tokens != 1000 {
		t.Fatalf("second dashboard account = %+v, want acct-a with 1000 tokens", dashboard.TopAccounts[1])
	}
}

func TestUsageLogMigrationAddsAccountIdentityColumns(t *testing.T) {
	ctx := context.Background()
	databasePath := filepath.Join(t.TempDir(), "legacy.db")
	legacyDB, err := sql.Open("sqlite", databasePath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacyDB.Exec(`CREATE TABLE usage_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		created_at INTEGER NOT NULL,
		channel_id INTEGER NOT NULL DEFAULT 0,
		channel_name TEXT NOT NULL,
		username TEXT NOT NULL DEFAULT 'local',
		group_name TEXT NOT NULL,
		model TEXT NOT NULL,
		endpoint TEXT NOT NULL,
		prompt_tokens INTEGER NOT NULL DEFAULT 0,
		completion_tokens INTEGER NOT NULL DEFAULT 0,
		total_tokens INTEGER NOT NULL DEFAULT 0,
		cost REAL NOT NULL DEFAULT 0,
		duration_ms INTEGER NOT NULL DEFAULT 0,
		status_code INTEGER NOT NULL DEFAULT 200,
		error TEXT NOT NULL DEFAULT ''
	)`)
	if err != nil {
		_ = legacyDB.Close()
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO usage_logs (created_at, channel_name, group_name, model, endpoint) VALUES (1, 'legacy', 'default', 'model', 'codex')`); err != nil {
		_ = legacyDB.Close()
		t.Fatal(err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := OpenStore(databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	logs, err := store.ListUsageLogs(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 || logs[0].AccountID != "" || logs[0].AccountEmail != "" {
		t.Fatalf("legacy usage row after migration = %+v, want retained row with blank account identity", logs)
	}
}
