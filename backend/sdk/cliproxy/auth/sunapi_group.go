package auth

import (
	"context"
	"strings"
)

type sunAPICrossGroupKey struct{}

func sunAPIRequestGroup(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if fallback, _ := ctx.Value(sunAPICrossGroupKey{}).(bool); fallback {
		return ""
	}
	raw, ok := sunAPIAccessMetadata(ctx)
	if !ok {
		return ""
	}
	return strings.TrimSpace(accessMetadataString(raw, "api_key_group"))
}

func sunAPICrossGroupRetry(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	raw, ok := sunAPIAccessMetadata(ctx)
	if !ok {
		return false
	}
	value := strings.TrimSpace(accessMetadataString(raw, "api_key_cross_group_retry"))
	switch strings.ToLower(value) {
	case "1", "true", "yes", "y", "on":
		return true
	default:
		return false
	}
}

func sunAPIAccessMetadata(ctx context.Context) (any, bool) {
	ginCtx, ok := ctx.Value("gin").(interface{ Get(string) (any, bool) })
	if !ok || ginCtx == nil {
		return nil, false
	}
	raw, ok := ginCtx.Get("accessMetadata")
	if !ok || raw == nil {
		return nil, false
	}
	return raw, true
}

func accessMetadataString(raw any, key string) string {
	switch v := raw.(type) {
	case map[string]string:
		return strings.TrimSpace(v[key])
	case map[string]any:
		return contextStringValue(v[key])
	default:
		return ""
	}
}
