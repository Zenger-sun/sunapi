package sunapi

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"gopkg.in/yaml.v3"
)

type ConfigWriter struct {
	mu         sync.Mutex
	store      *Store
	configPath string
	authDir    string
}

func NewConfigWriter(store *Store, configPath, authDir string) *ConfigWriter {
	return &ConfigWriter{store: store, configPath: configPath, authDir: authDir}
}

func (w *ConfigWriter) Build(ctx context.Context) (*config.Config, error) {
	settings, err := w.store.Settings(ctx)
	if err != nil {
		return nil, err
	}
	channels, err := w.store.ListChannels(ctx, true)
	if err != nil {
		return nil, err
	}
	return w.build(settings, channels), nil
}

func (w *ConfigWriter) build(settings Settings, channels []Channel) *config.Config {
	cfg := &config.Config{
		Host:                            settings.ListenHost,
		Port:                            settings.ListenPort,
		AuthDir:                         w.authDir,
		LoggingToFile:                   false,
		CommercialMode:                  true,
		UsageStatisticsEnabled:          true,
		RedisUsageQueueRetentionSeconds: 3600,
		DisableCooling:                  false,
		RequestRetry:                    0,
		MaxRetryCredentials:             3,
		MaxRetryInterval:                1,
		SDKConfig: config.SDKConfig{
			RequestLog:         false,
			PassthroughHeaders: false,
			Streaming: config.StreamingConfig{
				KeepAliveSeconds: 2,
			},
		},
	}
	cfg.CodexHeaderDefaults.UserAgent = codexChannelUserAgent
	cfg.Routing.Strategy = "weighted-round-robin"
	cfg.Plugins.Enabled = false
	cfg.RemoteManagement.AllowRemote = false
	cfg.RemoteManagement.DisableControlPanel = true
	cfg.RemoteManagement.PanelGitHubRepository = config.DefaultPanelGitHubRepository
	for _, channel := range channels {
		if channel.Type == codexChannelType {
			continue
		}
		baseURL := channelBaseURL(channel.Type, channel.BaseURL)
		if strings.TrimSpace(channel.APIKey) == "" || baseURL == "" {
			continue
		}
		models := buildCompatModels(channel)
		if len(models) == 0 {
			continue
		}
		weight := channel.Weight
		if weight <= 0 {
			weight = 1
		}
		cfg.OpenAICompatibility = append(cfg.OpenAICompatibility, config.OpenAICompatibility{
			Name:     compatName(channel),
			Group:    normalizeGroupName(channel.Group),
			Priority: channel.Priority,
			Weight:   weight,
			BaseURL:  baseURL,
			Disabled: !channel.Enabled,
			APIKeyEntries: []config.OpenAICompatibilityAPIKey{
				{APIKey: channel.APIKey},
			},
			Models: models,
		})
	}
	return cfg
}

func channelBaseURL(t int, raw string) string {
	if url := strings.TrimRight(strings.TrimSpace(raw), "/"); url != "" {
		return url
	}
	return defaultBaseURLForType(normalizeChannelType(t))
}

func (w *ConfigWriter) Write(ctx context.Context) (*config.Config, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	settings, err := w.store.Settings(ctx)
	if err != nil {
		return nil, err
	}
	channels, err := w.store.ListChannels(ctx, true)
	if err != nil {
		return nil, err
	}
	cfg := w.build(settings, channels)
	if err := w.syncCodexCredentials(channels); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(w.configPath), 0755); err != nil {
		return nil, err
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	if err := writePrivateFile(w.configPath, data); err != nil {
		return nil, err
	}
	return cfg, nil
}

func buildCompatModels(channel Channel) []config.OpenAICompatibilityModel {
	models := modelList(channel.Models)
	out := make([]config.OpenAICompatibilityModel, 0, len(models))
	for _, model := range models {
		out = append(out, config.OpenAICompatibilityModel{
			Name:     model,
			Alias:    model,
			Image:    supportsImageGenerationModelForChannel(model, channel),
			Thinking: openAICompatThinkingSupport(model),
		})
	}
	return out
}

func openAICompatThinkingSupport(model string) *registry.ThinkingSupport {
	if upstream := registry.LookupStaticModelInfo(model); upstream != nil && upstream.Thinking != nil {
		return upstream.Thinking
	}
	return &registry.ThinkingSupport{Levels: []string{"low", "medium", "high", "xhigh"}}
}

func compatName(channel Channel) string {
	name := strings.ToLower(strings.TrimSpace(channel.Name))
	if name == "" {
		name = "channel"
	}
	name = regexp.MustCompile(`[^a-z0-9_-]+`).ReplaceAllString(name, "-")
	name = strings.Trim(name, "-")
	if name == "" {
		name = "channel"
	}
	return "sunapi-" + strconv.FormatInt(channel.ID, 10) + "-" + name
}
