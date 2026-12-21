package sunapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestTestLocalChannelSendsCodexResponsesRequest(t *testing.T) {
	type capturedRequest struct {
		path       string
		authorize  string
		accountID  string
		originator string
		model      string
		stream     bool
		decodeErr  error
	}
	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		err := json.NewDecoder(r.Body).Decode(&body)
		requests <- capturedRequest{
			path:       r.URL.Path,
			authorize:  r.Header.Get("Authorization"),
			accountID:  r.Header.Get("Chatgpt-Account-Id"),
			originator: r.Header.Get("Originator"),
			model:      body.Model,
			stream:     body.Stream,
			decodeErr:  err,
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"response-test","output":[]}`))
	}))
	defer server.Close()

	store, err := OpenStore(filepath.Join(t.TempDir(), "sunapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	channel, err := store.CreateChannel(context.Background(), ChannelPayload{
		Type:      codexChannelType,
		Name:      "Codex account",
		BaseURL:   server.URL,
		APIKey:    `{"type":"codex","access_token":"test-access","refresh_token":"test-refresh","account_id":"test-account"}`,
		Models:    "gpt-6.3-astra",
		TestModel: "gpt-6.3-astra",
		Enabled:   true,
		Weight:    1,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := testLocalChannel(context.Background(), store, channel.ID, channelTestOptions{}); err != nil {
		t.Fatalf("Codex channel test failed: %v", err)
	}
	got := <-requests
	if got.decodeErr != nil {
		t.Fatalf("decode request body: %v", got.decodeErr)
	}
	if got.path != "/responses" || got.authorize != "Bearer test-access" || got.accountID != "test-account" || got.originator != "codex-tui" || got.model != "gpt-6.3-astra" || !got.stream {
		t.Fatalf("Codex test request did not match expected Responses API request: %+v", got)
	}
}
