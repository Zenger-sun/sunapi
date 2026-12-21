package executor

import (
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestPayloadReplaceClaudeFinalRoles(t *testing.T) {
	for _, role := range []string{"system", "developer"} {
		for _, stream := range []bool{false, true} {
			t.Run(role+map[bool]string{false: "/execute", true: "/stream"}[stream], func(t *testing.T) {
				cfg := &config.Config{Payload: config.PayloadConfig{
					Override: []config.PayloadRule{{Models: []config.PayloadModelRule{{Name: "*"}}, Params: map[string]any{"system": "hero system"}}},
					Replace:  []config.PayloadReplaceRule{{Models: []config.PayloadModelRule{{Name: "*", Protocol: "claude"}}, Target: config.PayloadReplaceTarget{Role: role, All: true}, Replacements: []config.PayloadReplacement{{"hero": "hero!"}}}},
				}}
				body := executeClaudeContextManagementRequest(t, cfg, []byte(`{"model":"claude-opus-5","system":"original system","messages":[{"role":"user","content":"hero user"},{"role":"assistant","content":"hero assistant"},{"role":"user","content":"hero followup"}]}`), stream)
				wantSystem, wantAssistant := "hero system", "hero assistant"
				if role == "system" {
					wantSystem = "hero! system"
				}
				if ojson.GetBytes(body, "system").String() != wantSystem || ojson.GetBytes(body, `messages.#(role=="assistant").content`).String() != wantAssistant {
					t.Fatalf("final role replacement must follow overrides exactly once: %s", body)
				}
			})
		}
	}
}
