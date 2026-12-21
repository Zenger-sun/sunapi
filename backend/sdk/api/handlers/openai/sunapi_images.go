package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const imagesMainModelMaxAttempts = 3

func isConfiguredOpenAICompatImagesToolModel(model string) bool {
	if !isOpenAICompatImagesModel(model) && !imagesModelLooksLikeImageTool(model) {
		return false
	}
	return len(openAICompatImageProviderKeys(model)) > 0
}

func openAICompatImageProviderKeys(imageModel string) []string {
	providers := registry.GetGlobalRegistry().GetModelProviders(imageModel)
	if _, baseModel := imagesModelParts(imageModel); baseModel != "" && !strings.EqualFold(strings.TrimSpace(imageModel), baseModel) {
		providers = append(providers, registry.GetGlobalRegistry().GetModelProviders(baseModel)...)
	}
	result := make([]string, 0, len(providers))
	seen := make(map[string]struct{}, len(providers))
	for _, provider := range providers {
		provider = util.OpenAICompatibleProviderName(provider)
		if strings.HasPrefix(provider, "sunapi-") {
			if _, ok := seen[provider]; ok {
				continue
			}
			seen[provider] = struct{}{}
			result = append(result, provider)
		}
	}
	return result
}

func imagesModelLooksLikeImageTool(model string) bool {
	baseModel := imagesModelBase(model)
	return strings.Contains(baseModel, "image")
}

func (h *OpenAIAPIHandler) openAICompatImagesResponsesMainModel(c *gin.Context, imageModel string) string {
	models := h.openAICompatImagesResponsesMainModels(c, imageModel)
	if len(models) == 0 {
		return ""
	}
	return models[0]
}

func (h *OpenAIAPIHandler) openAICompatImagesResponsesMainModels(c *gin.Context, imageModel string) []string {
	if h == nil || h.BaseAPIHandler == nil || h.AuthManager == nil {
		return nil
	}
	group := imagesRequestGroup(c)
	result := make([]string, 0)
	seen := make(map[string]struct{})
	for _, provider := range openAICompatImageProviderKeys(imageModel) {
		for _, model := range h.openAICompatResponsesMainModelsForProvider(provider, group, imageModel) {
			key := strings.ToLower(strings.TrimSpace(model))
			if key == "" {
				continue
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			result = append(result, model)
			if len(result) >= imagesMainModelMaxAttempts {
				return result
			}
		}
	}
	return result
}

type imagesMainModelCandidate struct {
	id         string
	version    int
	preference int
	created    int64
}

func (h *OpenAIAPIHandler) firstOpenAICompatResponsesMainModel(provider string, group string, imageModel string) string {
	models := h.openAICompatResponsesMainModelsForProvider(provider, group, imageModel)
	if len(models) == 0 {
		return ""
	}
	return models[0]
}

func (h *OpenAIAPIHandler) openAICompatResponsesMainModelsForProvider(provider string, group string, imageModel string) []string {
	var candidates []imagesMainModelCandidate
	modelRegistry := registry.GetGlobalRegistry()
	for _, auth := range h.AuthManager.List() {
		if !imagesMainModelAuthUsable(auth) {
			continue
		}
		if util.OpenAICompatibleProviderName(auth.Provider) != util.OpenAICompatibleProviderName(provider) {
			continue
		}
		if group != "" && !strings.EqualFold(strings.TrimSpace(auth.Attributes["sunapi_group"]), group) {
			continue
		}
		models := modelRegistry.GetModelsForClient(auth.ID)
		if !modelsContainImageModel(models, imageModel) {
			continue
		}
		for _, model := range models {
			if !isOpenAICompatGPTMainModelCandidate(model) {
				continue
			}
			candidates = append(candidates, imagesMainModelCandidate{
				id:         strings.TrimSpace(model.ID),
				version:    imagesGPTVersionScore(model.ID),
				preference: imagesGPTPreferenceScore(model.ID),
				created:    model.Created,
			})
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].version != candidates[j].version {
			return candidates[i].version > candidates[j].version
		}
		if candidates[i].preference != candidates[j].preference {
			return candidates[i].preference > candidates[j].preference
		}
		if candidates[i].created != candidates[j].created {
			return candidates[i].created > candidates[j].created
		}
		return candidates[i].id < candidates[j].id
	})
	result := make([]string, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		key := strings.ToLower(strings.TrimSpace(candidate.id))
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, candidate.id)
	}
	return result
}

func imagesMainModelAuthUsable(auth *coreauth.Auth) bool {
	if auth == nil || auth.Disabled || auth.Unavailable {
		return false
	}
	return auth.Status == "" || auth.Status == coreauth.StatusActive
}

func imagesRequestGroup(c *gin.Context) string {
	if c == nil {
		return ""
	}
	raw, ok := c.Get("accessMetadata")
	if !ok || raw == nil {
		return ""
	}
	return imagesAccessMetadataString(raw, "api_key_group")
}

func injectImagesRequestGroup(c *gin.Context, payload []byte) []byte {
	group := imagesRequestGroup(c)
	if group == "" || strings.EqualFold(group, "default") || len(bytes.TrimSpace(payload)) == 0 || !json.Valid(payload) {
		return payload
	}
	updated, err := ojson.SetBytes(payload, "group", group)
	if err != nil {
		return payload
	}
	return updated
}

func imagesAccessMetadataString(raw any, key string) string {
	switch v := raw.(type) {
	case map[string]string:
		return strings.TrimSpace(v[key])
	case map[string]any:
		switch value := v[key].(type) {
		case string:
			return strings.TrimSpace(value)
		case fmt.Stringer:
			return strings.TrimSpace(value.String())
		default:
			return ""
		}
	default:
		return ""
	}
}

func modelsContainImageModel(models []*registry.ModelInfo, imageModel string) bool {
	for _, model := range models {
		if model == nil {
			continue
		}
		if sameImagesModelID(model.ID, imageModel) && (model.Type == registry.OpenAIImageModelType || imagesModelLooksLikeImageTool(model.ID)) {
			return true
		}
	}
	return false
}

func sameImagesModelID(a string, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	return strings.EqualFold(a, b) || imagesModelBase(a) == imagesModelBase(b)
}

func isOpenAICompatGPTMainModelCandidate(model *registry.ModelInfo) bool {
	if model == nil || model.Type == registry.OpenAIImageModelType {
		return false
	}
	id := strings.TrimSpace(model.ID)
	if id == "" {
		return false
	}
	base := imagesModelBase(id)
	if !strings.HasPrefix(base, "gpt-") && !strings.HasPrefix(base, "chatgpt-") {
		return false
	}
	for _, blocked := range []string{"image", "audio", "embedding", "moderation", "rerank", "codex", "auto-review", "review"} {
		if strings.Contains(base, blocked) {
			return false
		}
	}
	return imagesGPTVersionScore(id) > 0
}

func imagesGPTVersionScore(id string) int {
	base := imagesModelBase(id)
	idx := strings.Index(base, "gpt-")
	if idx < 0 {
		return 0
	}
	rest := base[idx+len("gpt-"):]
	parts := [3]int{}
	partIdx := 0
	num := -1
	for i := 0; i < len(rest) && partIdx < len(parts); i++ {
		ch := rest[i]
		if ch >= '0' && ch <= '9' {
			if num < 0 {
				num = 0
			}
			num = num*10 + int(ch-'0')
			continue
		}
		if ch == '.' {
			if num < 0 {
				break
			}
			parts[partIdx] = num
			partIdx++
			num = -1
			continue
		}
		if num >= 0 {
			parts[partIdx] = num
		}
		num = -1
		break
	}
	if num >= 0 && partIdx < len(parts) {
		parts[partIdx] = num
	}
	return parts[0]*1000000 + parts[1]*1000 + parts[2]
}

func imagesGPTPreferenceScore(id string) int {
	base := imagesModelBase(id)
	score := 100
	for _, term := range []string{"mini", "lite", "small"} {
		if strings.Contains(base, term) {
			score -= 20
		}
	}
	if strings.Contains(base, "nano") {
		score -= 30
	}
	if strings.Contains(base, "preview") || strings.Contains(base, "beta") {
		score -= 5
	}
	if strings.Contains(base, "latest") {
		score += 2
	}
	return score
}

func normalizeImagesJSONOptions(rawJSON []byte) []byte {
	payload := rawJSON
	if !json.Valid(payload) {
		return payload
	}

	resolution := normalizeImagesResolution(ojson.GetBytes(payload, "resolution").String())
	aspectRatio := normalizeImagesAspectRatio(ojson.GetBytes(payload, "aspect_ratio").String())
	size := normalizeImagesSize(ojson.GetBytes(payload, "size").String())
	if resolution == "auto" {
		payload, _ = ojson.DeleteBytes(payload, "resolution")
		resolution = ""
	}
	if aspectRatio == "auto" {
		payload, _ = ojson.DeleteBytes(payload, "aspect_ratio")
		aspectRatio = ""
	}
	if size == "auto" {
		payload, _ = ojson.DeleteBytes(payload, "size")
		size = ""
	}
	if size == "" {
		size = imageSizeForOptions(resolution, aspectRatio)
		if size != "" {
			payload, _ = ojson.SetBytes(payload, "size", size)
		}
	}
	if aspectRatio != "" {
		payload = enforceImageAspectRatioInPrompt(payload, aspectRatio)
	}
	return payload
}

func normalizeImagesResolution(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto":
		return "auto"
	case "1k", "2k", "4k":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func normalizeImagesAspectRatio(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "auto") {
		return "auto"
	}
	return xaiImagesAspectRatio(raw, "")
}

func normalizeImagesSize(raw string) string {
	size := strings.ToLower(strings.TrimSpace(raw))
	if size == "" {
		return ""
	}
	if size == "auto" {
		return "auto"
	}
	if xaiImagesAspectRatioFromSize(size, "") != "" {
		return size
	}
	return strings.TrimSpace(raw)
}

func imageSizeForOptions(resolution string, aspectRatio string) string {
	resolution = normalizeImagesResolution(resolution)
	aspectRatio = normalizeImagesAspectRatio(aspectRatio)
	if aspectRatio == "" || aspectRatio == "auto" {
		return ""
	}
	if resolution == "" || resolution == "auto" {
		resolution = "1k"
	}
	switch resolution {
	case "1k":
		switch aspectRatio {
		case "1:1":
			return "1024x1024"
		case "16:9":
			return "1792x1024"
		case "9:16":
			return "1024x1792"
		case "4:3":
			return "1344x1024"
		case "3:4":
			return "1024x1344"
		case "3:2":
			return "1536x1024"
		case "2:3":
			return "1024x1536"
		}
	case "2k":
		switch aspectRatio {
		case "1:1":
			return "2048x2048"
		case "16:9":
			return "2048x1152"
		case "9:16":
			return "1152x2048"
		case "4:3":
			return "2048x1536"
		case "3:4":
			return "1536x2048"
		case "3:2":
			return "2048x1365"
		case "2:3":
			return "1365x2048"
		}
	case "4k":
		switch aspectRatio {
		case "1:1":
			return "4096x4096"
		case "16:9":
			return "4096x2304"
		case "9:16":
			return "2304x4096"
		case "4:3":
			return "4096x3072"
		case "3:4":
			return "3072x4096"
		case "3:2":
			return "4096x2731"
		case "2:3":
			return "2731x4096"
		}
	}
	return ""
}

func enforceImageAspectRatioInPrompt(payload []byte, aspectRatio string) []byte {
	prompt := strings.TrimSpace(ojson.GetBytes(payload, "prompt").String())
	if prompt == "" || promptMentionsImageAspectRatio(prompt) {
		return payload
	}
	prompt = prompt + "\n\nCanvas requirement: generate the final image with a " + aspectRatio + " aspect ratio. Do not change the canvas ratio."
	updated, err := ojson.SetBytes(payload, "prompt", prompt)
	if err != nil {
		return payload
	}
	return updated
}

func promptMentionsImageAspectRatio(prompt string) bool {
	prompt = strings.ToLower(strings.TrimSpace(prompt))
	if prompt == "" {
		return false
	}
	ratioTerms := []string{
		"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3",
		"aspect ratio", "landscape orientation", "portrait orientation", "square image",
		"比例", "宽高比", "横版", "横屏", "竖版", "竖屏", "方图", "正方形",
	}
	for _, term := range ratioTerms {
		if strings.Contains(prompt, term) {
			return true
		}
	}
	return false
}

func buildImagesToolFromJSON(rawJSON []byte, imageModel string, action string, stringFields []string, numberFields []string) []byte {
	tool := []byte(`{"type":"image_generation","action":""}`)
	tool, _ = ojson.SetBytes(tool, "action", action)
	tool, _ = ojson.SetBytes(tool, "model", imageModel)
	for _, field := range stringFields {
		if v := strings.TrimSpace(ojson.GetBytes(rawJSON, field).String()); v != "" {
			tool, _ = ojson.SetBytes(tool, field, v)
		}
	}
	for _, field := range numberFields {
		if v := ojson.GetBytes(rawJSON, field); v.Exists() && v.Type == ojson.Number {
			tool, _ = ojson.SetBytes(tool, field, v.Int())
		}
	}
	return tool
}

func buildImagesEditToolFromForm(form *multipart.Form, imageModel string) []byte {
	tool := []byte(`{"type":"image_generation","action":"edit"}`)
	tool, _ = ojson.SetBytes(tool, "model", imageModel)
	for _, field := range []string{"size", "quality", "background", "output_format", "input_fidelity", "moderation"} {
		if v := strings.TrimSpace(formValue(form, field)); v != "" {
			tool, _ = ojson.SetBytes(tool, field, v)
		}
	}
	for _, field := range []string{"output_compression", "partial_images"} {
		if v := strings.TrimSpace(formValue(form, field)); v != "" {
			tool, _ = ojson.SetBytes(tool, field, parseIntField(v, 0))
		}
	}
	return tool
}

func formValue(form *multipart.Form, key string) string {
	if form == nil || len(form.Value[key]) == 0 {
		return ""
	}
	return strings.TrimSpace(form.Value[key][0])
}

func collectImageURLsFromJSON(rawJSON []byte) []string {
	images := make([]string, 0)
	imagesResult := ojson.GetBytes(rawJSON, "images")
	if !imagesResult.IsArray() {
		return images
	}
	for _, img := range imagesResult.Array() {
		url := strings.TrimSpace(img.Get("image_url").String())
		if url == "" {
			continue
		}
		images = append(images, url)
	}
	return images
}

func (h *OpenAIAPIHandler) collectImagesFromResponsesWithMainModels(c *gin.Context, prompt string, images []string, toolJSON []byte, responseFormat string, mainModels []string) {
	c.Header("Content-Type", "application/json")

	cliCtx, cliCancel := h.GetContextWithCancel(h, c, context.Background())
	cliCtx = handlers.WithDisallowFreeAuth(cliCtx)
	cliCtx = h.withImageGenerationEligibility(cliCtx)
	stopKeepAlive := h.StartNonStreamingKeepAlive(c, cliCtx)
	defer stopKeepAlive()
	defer cliCancel(nil)

	var lastErr *interfaces.ErrorMessage
	for index, mainModel := range mainModels {
		mainModel = strings.TrimSpace(mainModel)
		if mainModel == "" {
			continue
		}
		responsesReq := buildImagesResponsesRequestWithMainModel(prompt, images, toolJSON, mainModel)
		responsesReq = injectImagesRequestGroup(c, responsesReq)
		out, upstreamHeaders, errMsg := h.collectImagesFromResponsesOnce(cliCtx, responsesReq, responseFormat, mainModel)
		if errMsg == nil {
			handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)
			_, _ = c.Writer.Write(out)
			return
		}
		lastErr = errMsg
		if index+1 < len(mainModels) {
			log.Warnf("sunapi image generation main model failed, retrying with next candidate: model=%s", mainModel)
		}
	}
	if lastErr == nil {
		lastErr = &interfaces.ErrorMessage{StatusCode: http.StatusBadGateway, Error: fmt.Errorf("no compatible GPT main model available for image generation")}
	}
	h.WriteErrorResponse(c, lastErr)
	if lastErr.Error != nil {
		cliCancel(lastErr.Error)
	}
}

func (h *OpenAIAPIHandler) collectImagesFromResponsesOnce(ctx context.Context, responsesReq []byte, responseFormat string, mainModel string) ([]byte, http.Header, *interfaces.ErrorMessage) {
	dataChan, upstreamHeaders, errChan := h.ExecuteStreamWithAuthManager(ctx, "openai-response", mainModel, responsesReq, "")
	out, errMsg := collectImagesFromResponsesStream(ctx, dataChan, errChan, responseFormat)
	return out, upstreamHeaders, errMsg
}

func imagesResponsesTerminalError(payload []byte) *interfaces.ErrorMessage {
	eventType := strings.TrimSpace(ojson.GetBytes(payload, "type").String())
	message := firstImagesResponsesErrorText(payload,
		"response.error.message",
		"response.incomplete_details.reason",
		"response.status_details.error.message",
		"error.message",
		"message",
	)
	if message == "" {
		message = eventType
	}
	statusCode := http.StatusBadGateway
	if eventType == "response.incomplete" {
		statusCode = http.StatusGatewayTimeout
	}
	return &interfaces.ErrorMessage{
		StatusCode: statusCode,
		Error:      fmt.Errorf("upstream %s: %s", strings.TrimPrefix(eventType, "response."), message),
	}
}

func firstImagesResponsesErrorText(payload []byte, paths ...string) string {
	for _, path := range paths {
		if text := strings.TrimSpace(ojson.GetBytes(payload, path).String()); text != "" {
			return text
		}
	}
	return ""
}

func collectImagesOutputItemDone(payload []byte, itemsByIndex map[int64][]byte, fallback *[][]byte) {
	item := ojson.GetBytes(payload, "item")
	if !item.Exists() || !item.IsObject() || item.Get("type").String() == "" {
		return
	}
	if outputIndex := ojson.GetBytes(payload, "output_index"); outputIndex.Exists() {
		itemsByIndex[outputIndex.Int()] = append([]byte(nil), item.Raw...)
		return
	}
	if fallback != nil {
		*fallback = append(*fallback, append([]byte(nil), item.Raw...))
	}
}

func imagesAPIResponseHasImage(payload []byte) bool {
	data := ojson.GetBytes(payload, "data")
	if !data.IsArray() {
		return false
	}
	for _, item := range data.Array() {
		if strings.TrimSpace(item.Get("url").String()) != "" || strings.TrimSpace(item.Get("b64_json").String()) != "" {
			return true
		}
	}
	return false
}

func buildImagesResponsesRequestWithMainModel(prompt string, images []string, toolJSON []byte, mainModel string) []byte {
	req := buildImagesResponsesRequest(prompt, images, toolJSON)
	req, _ = ojson.SetBytes(req, "model", mainModel)
	return req
}
func extractImagesFromResponsesWithItems(payload []byte, itemsByIndex map[int64][]byte, fallback [][]byte) (results []imageCallResult, createdAt int64, usageRaw []byte, firstMeta imageCallResult, err error) {
	if ojson.GetBytes(payload, "type").String() != "response.completed" {
		return nil, 0, nil, imageCallResult{}, fmt.Errorf("unexpected event type")
	}

	createdAt = ojson.GetBytes(payload, "response.created_at").Int()
	if createdAt <= 0 {
		createdAt = time.Now().Unix()
	}

	appendItem := func(item ojson.Result) {
		if item.Get("type").String() != "image_generation_call" {
			return
		}
		res := strings.TrimSpace(item.Get("result").String())
		if res == "" {
			return
		}
		entry := imageCallResult{
			Result:        res,
			RevisedPrompt: strings.TrimSpace(item.Get("revised_prompt").String()),
			OutputFormat:  strings.TrimSpace(item.Get("output_format").String()),
			Size:          strings.TrimSpace(item.Get("size").String()),
			Background:    strings.TrimSpace(item.Get("background").String()),
			Quality:       strings.TrimSpace(item.Get("quality").String()),
		}
		if len(results) == 0 {
			firstMeta = entry
		}
		results = append(results, entry)
	}

	if output := ojson.GetBytes(payload, "response.output"); output.Exists() && output.IsArray() && len(output.Array()) > 0 {
		for _, item := range output.Array() {
			appendItem(item)
		}
	} else if len(itemsByIndex) > 0 || len(fallback) > 0 {
		indexes := make([]int64, 0, len(itemsByIndex))
		for index := range itemsByIndex {
			indexes = append(indexes, index)
		}
		sort.Slice(indexes, func(i, j int) bool { return indexes[i] < indexes[j] })
		for _, index := range indexes {
			appendItem(ojson.ParseBytes(itemsByIndex[index]))
		}
		for _, raw := range fallback {
			appendItem(ojson.ParseBytes(raw))
		}
	}

	if usage := ojson.GetBytes(payload, "response.tool_usage.image_gen"); usage.Exists() && usage.IsObject() {
		usageRaw = []byte(usage.Raw)
	}

	return results, createdAt, usageRaw, firstMeta, nil
}
