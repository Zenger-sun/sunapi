package handlers

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
)

// SunAPIRequestGroup returns the group assigned by the access provider.
func SunAPIRequestGroup(c *gin.Context) string {
	if c == nil {
		return ""
	}
	raw, _ := c.Get("accessMetadata")
	switch fields := raw.(type) {
	case map[string]string:
		return strings.TrimSpace(fields["api_key_group"])
	case map[string]any:
		group, _ := fields["api_key_group"].(string)
		return strings.TrimSpace(group)
	}
	return ""
}

// ModelsForGroup applies the same group as credential selection to every
// catalog format. Never mutate the shared registry's response.
func (h *BaseAPIHandler) ModelsForGroup(c *gin.Context, models []map[string]any) []map[string]any {
	group := SunAPIRequestGroup(c)
	if group == "" {
		return models
	}
	result := make([]map[string]any, 0, len(models))
	if h == nil || h.AuthManager == nil {
		return result
	}
	ids := make(map[string]bool)
	r := registry.GetGlobalRegistry()
	for _, authID := range h.AuthManager.IDsBySunAPIGroup(group) {
		for _, model := range r.GetModelsForClient(authID) {
			if model != nil {
				ids[model.ID] = true
			}
		}
	}
	for _, model := range models {
		id, _ := model["id"].(string)
		if id == "" {
			name, _ := model["name"].(string)
			id = strings.TrimPrefix(name, "models/")
		}
		if ids[id] {
			result = append(result, model)
		}
	}
	return result
}
