package util

import (
	"slices"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
)

func registerSunAPICodexProvider(t *testing.T) {
	t.Helper()
	r := registry.GetGlobalRegistry()
	r.RegisterClient(t.Name(), "codex", []*registry.ModelInfo{{ID: "sunapi-test-model"}})
	t.Cleanup(func() { r.UnregisterClient(t.Name()) })
}

func TestGetProviderNameFallbackForStaticCodexModel(t *testing.T) {
	registerSunAPICodexProvider(t)
	got := GetProviderName("gpt-5.4-mini")
	if !slices.Contains(got, "codex") {
		t.Fatalf("GetProviderName(gpt-5.4-mini) = %v, want codex fallback", got)
	}
}

func TestGetProviderNameFallbackTrimsPrefixAndThinkingSuffix(t *testing.T) {
	registerSunAPICodexProvider(t)
	got := GetProviderName("team-a/gpt-5.4-mini(high)")
	if !slices.Contains(got, "codex") {
		t.Fatalf("GetProviderName(prefixed suffixed gpt model) = %v, want codex fallback", got)
	}
}
