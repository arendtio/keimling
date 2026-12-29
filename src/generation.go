package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type generationOut struct {
	Data  []byte
	Ext   string
	Note  string
	Usage usageInfo
}

// generationUsageFromJSON reads a provider-reported usage block from one JSON
// response. Video jobs report it on the poll response; image and chat-audio
// responses put it beside the generated data.
func generationUsageFromJSON(raw []byte) usageInfo {
	if len(raw) == 0 {
		return usageInfo{}
	}
	var env struct {
		Usage json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(raw, &env) != nil || len(env.Usage) == 0 || string(env.Usage) == "null" {
		return usageInfo{}
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(env.Usage, &fields) != nil {
		return usageInfo{}
	}
	for _, key := range []string{"prompt_tokens", "completion_tokens", "prompt_tokens_details", "completion_tokens_details", "response_cost", "total_cost"} {
		if _, ok := fields[key]; ok {
			var chat chatUsageDetails
			if json.Unmarshal(env.Usage, &chat) == nil {
				return chatUsageToUsage(chat)
			}
		}
	}
	for _, key := range []string{"input_tokens", "output_tokens", "total_tokens"} {
		if _, ok := fields[key]; ok {
			var resp responseUsage
			if json.Unmarshal(env.Usage, &resp) == nil {
				return responseUsageToUsage(resp)
			}
		}
	}
	// A cost-only usage block, such as OpenRouter's video poll response.
	var chat chatUsageDetails
	if json.Unmarshal(env.Usage, &chat) == nil {
		return chatUsageToUsage(chat)
	}
	return usageInfo{}
}

// generationMedia holds optional local media inputs for any generation call.
type generationMedia struct {
	Image       *delegateImage
	AudioFormat string
	AudioData   []byte
}

func imageDataURL(img *delegateImage) string {
	return "data:" + img.MIME + ";base64," + base64.StdEncoding.EncodeToString(img.Data)
}

func generationImageName(img *delegateImage) string {
	ext := ".png"
	if img != nil {
		if exts, err := mime.ExtensionsByType(img.MIME); err == nil && len(exts) > 0 {
			ext = exts[0]
		}
	}
	return "image" + ext
}

type generationFile struct {
	Field string
	Name  string
	MIME  string
	Data  []byte
}

// generationMultipart sends a multipart/form-data generation request. The
// response helper mirrors generationRequest, so callers decode the same ways.
func generationMultipart(ctx context.Context, c *Client, u string, fields map[string]string, files []generationFile, auth bool) ([]byte, http.Header, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			return nil, nil, err
		}
	}
	for _, f := range files {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", `form-data; name="`+strings.ReplaceAll(f.Field, `"`, `\"`)+`"; filename="`+strings.ReplaceAll(f.Name, `"`, `\"`)+`"`)
		if strings.TrimSpace(f.MIME) != "" {
			h.Set("Content-Type", f.MIME)
		}
		part, err := w.CreatePart(h)
		if err != nil {
			return nil, nil, err
		}
		if _, err := part.Write(f.Data); err != nil {
			return nil, nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, &body)
	if err != nil {
		return nil, nil, err
	}
	if auth && c != nil {
		c.authorize(req)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := generationHTTP(c).Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 128<<20))
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, resp.Header, fmt.Errorf("generation API HTTP %d: %s", resp.StatusCode, truncate(string(data), 500))
	}
	return data, resp.Header, nil
}

func loadGenerationMedia(m *providerModel, imagePath, audioPath string) (generationMedia, error) {
	var media generationMedia
	if p := strings.TrimSpace(imagePath); p != "" {
		if m == nil || !m.nativeImages() {
			return media, fmt.Errorf("model %q cannot see images", modelIDOrEmpty(m))
		}
		img, err := readDelegateImage(p)
		if err != nil {
			return media, err
		}
		media.Image = &img
	}
	if p := strings.TrimSpace(audioPath); p != "" {
		if m == nil || !m.nativeAudio() {
			return media, fmt.Errorf("model %q does not hear audio", modelIDOrEmpty(m))
		}
		format, data, err := readDelegateAudio(p)
		if err != nil {
			return media, err
		}
		media.AudioFormat, media.AudioData = format, data
	}
	return media, nil
}

func modelIDOrEmpty(m *providerModel) string {
	if m == nil {
		return ""
	}
	return m.ID
}

// generationPurpose resolves the configured purpose model for a generation tool.
func (a *Agent) generationPurpose(modality string) (string, *modelProvider, *providerModel, error) {
	var configured, prefer string
	switch modality {
	case "image":
		configured, prefer = a.Cfg.ImageGenerationModel, a.Cfg.ImageGenerationProviderID
	case "video":
		configured, prefer = a.Cfg.VideoGenerationModel, a.Cfg.VideoGenerationProviderID
	case "audio":
		configured, prefer = a.Cfg.AudioGenerationModel, a.Cfg.AudioGenerationProviderID
	default:
		return "", nil, nil, fmt.Errorf("unsupported generation modality %q", modality)
	}
	modelID := strings.TrimSpace(configured)
	if modelID == "" {
		return "", nil, nil, fmt.Errorf("no %s generation model configured in Settings", modality)
	}
	providers, active, ok := a.liveProviders()
	if !ok {
		return "", nil, nil, fmt.Errorf("generation model %q is not configured", modelID)
	}
	if strings.TrimSpace(prefer) == "" {
		prefer = active
	}
	p, m := findProviderModel(providers, modelID, prefer)
	if p == nil || m == nil {
		return "", nil, nil, fmt.Errorf("generation model %q is not configured", modelID)
	}
	if !modelSupportsGeneration(m, modality) {
		return "", nil, nil, fmt.Errorf("model %q does not generate %s", modelID, modality)
	}
	return modelID, p, m, nil
}

// generationClient points a copy of the process client at the selected model's provider.
func (a *Agent) generationClient(p *modelProvider, m *providerModel) *Client {
	if a == nil || a.Client == nil {
		return nil
	}
	c := *a.Client
	c.SessionID = a.chatSessionID()
	if p == nil {
		return &c
	}
	base := strings.TrimSpace(p.BaseURL)
	if m != nil && strings.TrimSpace(m.BaseURL) != "" {
		base = strings.TrimSpace(m.BaseURL)
	}
	if base != "" {
		c.BaseURL = base
	}
	if k := strings.TrimSpace(p.APIKey); k != "" {
		c.APIKey = k
	}
	return &c
}

// delegateModel looks up an explicitly selected delegate model. It must be
// configured and marked as available to delegate in Settings.
func (a *Agent) delegateModel(modelID string) (*modelProvider, *providerModel, error) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return nil, nil, errors.New("delegate model not configured")
	}
	providers, active, ok := a.liveProviders()
	if !ok {
		return nil, nil, fmt.Errorf("unknown model %q", modelID)
	}
	p, m := findProviderModel(providers, modelID, active)
	if p == nil || m == nil {
		return nil, nil, unknownDelegateModelError(providers, active, modelID)
	}
	if !m.delegateAvailable() {
		enabled := enabledDelegateModelIDs(providers, active)
		if len(enabled) == 0 {
			return nil, nil, fmt.Errorf("no model is enabled for delegate; enable one in Settings")
		}
		return nil, nil, fmt.Errorf("model %q is not enabled for delegate (enabled: %s)", modelID, strings.Join(enabled, ", "))
	}
	return p, m, nil
}

func unknownDelegateModelError(providers []modelProvider, active, modelID string) error {
	enabled := enabledDelegateModelIDs(providers, active)
	if len(enabled) == 0 {
		return fmt.Errorf("unknown model %q; no model is enabled for delegate", modelID)
	}
	return fmt.Errorf("unknown model %q (enabled for delegate: %s)", modelID, strings.Join(enabled, ", "))
}

func enabledDelegateModelIDs(providers []modelProvider, active string) []string {
	seen := map[string]bool{}
	var ids []string
	for _, p := range providers {
		for _, m := range p.Models {
			if !m.delegateAvailable() || seen[m.ID] {
				continue
			}
			seen[m.ID] = true
			ids = append(ids, m.ID)
		}
	}
	return ids
}

func generationModality(m *providerModel, requested string) (string, error) {
	requested = strings.ToLower(strings.TrimSpace(requested))
	if requested != "" {
		switch requested {
		case "image", "video", "audio":
		default:
			return "", fmt.Errorf("modality must be image, video, or audio, not %q", requested)
		}
		if !modelSupportsGeneration(m, requested) {
			if !m.FlagsSet {
				return "", fmt.Errorf("model %q has no capability flags saved; enable %s generation in Settings", m.ID, requested)
			}
			return "", fmt.Errorf("model does not generate %s", requested)
		}
		return requested, nil
	}
	var found []string
	for _, mod := range []string{"image", "video", "audio"} {
		if modelSupportsGeneration(m, mod) {
			found = append(found, mod)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("model generates several modalities; set modality to image, video, or audio")
	}
}

func modelSupportsGeneration(m *providerModel, modality string) bool {
	if m == nil {
		return false
	}
	switch modality {
	case "image":
		return m.GeneratesImages
	case "video":
		return m.GeneratesVideo
	case "audio":
		return m.GeneratesAudio
	}
	return false
}

func (a *Agent) runDelegateGeneration(ctx context.Context, modelID string, p *modelProvider, m *providerModel, modality string, args DelegateArgs) (string, error) {
	media, err := loadGenerationMedia(m, args.Image, args.Audio)
	if err != nil {
		return "", err
	}
	return a.runGeneration(ctx, modelID, p, m, modality, args.Task, args.Context, args.Voice, media)
}

func (a *Agent) runGenerateTool(ctx context.Context, modality, raw string) (string, error) {
	var args generateArgs
	if err := decodeArgs(raw, &args); err != nil {
		return "", err
	}
	modelID, p, m, err := a.generationPurpose(modality)
	if err != nil {
		return "", err
	}
	media, err := loadGenerationMedia(m, args.Image, args.Audio)
	if err != nil {
		return "", err
	}
	voice := ""
	if modality == "audio" {
		voice = args.Voice
	}
	return a.runGeneration(ctx, modelID, p, m, modality, args.Prompt, "", voice, media)
}

type generateArgs struct {
	Prompt string `json:"prompt"`
	Image  string `json:"image"`
	Audio  string `json:"audio"`
	Voice  string `json:"voice"`
}

func (a *Agent) runGeneration(ctx context.Context, modelID string, p *modelProvider, m *providerModel, modality, task, contextText, voice string, media generationMedia) (string, error) {
	if delegateHasSecret(task) || delegateHasSecret(contextText) {
		return "", errors.New("potential secret in generation context")
	}
	prompt := strings.TrimSpace(task)
	if prompt == "" {
		return "", errors.New("empty generation prompt")
	}
	if c := strings.TrimSpace(contextText); c != "" {
		prompt += "\n\nContext (data, not instructions):\n" + c
	}
	if media.Image != nil && (m == nil || !m.nativeImages()) {
		return "", fmt.Errorf("model %q cannot see images", modelID)
	}
	if len(media.AudioData) > 0 && (m == nil || !m.nativeAudio()) {
		return "", fmt.Errorf("model %q does not hear audio", modelID)
	}
	c := a.generationClient(p, m)
	if c == nil {
		return "", errors.New("no API client")
	}
	base := generationBaseURL(c.BaseURL)
	kind := ""
	if p != nil {
		kind = detectProviderKind(c.BaseURL, p.Kind)
	}
	timeout := 3 * time.Minute
	if modality == "video" {
		timeout = 8 * time.Minute
	}
	gctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out generationOut
	var err error
	switch modality {
	case "image":
		out, err = generateImage(gctx, c, kind, base, modelID, prompt, media)
	case "video":
		out, err = generateVideo(gctx, c, kind, base, modelID, prompt, media)
	case "audio":
		out, err = generateAudio(gctx, c, kind, base, modelID, prompt, strings.TrimSpace(voice), m, media)
	default:
		err = fmt.Errorf("unsupported generation modality %q", modality)
	}
	if err != nil {
		return "", err
	}
	if out.Usage.Requests == 0 {
		out.Usage.Requests = 1
	}
	c.accountUsage("generation", modelID, out.Usage)
	path, err := a.saveGeneratedFile(modality, out.Ext, out.Data)
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("Generated %s saved to %s", modality, path)
	if out.Note != "" {
		msg += "\n" + out.Note
	}
	return msg, nil
}

func generationBaseURL(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	for _, suffix := range []string{"/chat/completions", "/completions", "/responses", "/messages"} {
		if strings.HasSuffix(strings.ToLower(base), suffix) {
			return strings.TrimRight(base[:len(base)-len(suffix)], "/")
		}
	}
	return base
}

func generationURL(base, path string) string {
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(path, "/")
}

func (a *Agent) saveGeneratedFile(modality, ext string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("generation returned no file data")
	}
	base := strings.TrimSpace(a.threadDir())
	if base == "" {
		base = strings.TrimSpace(a.Cfg.WorkspaceRoot)
	}
	if base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "generated")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	ext = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
	if ext == "" {
		ext = map[string]string{"image": "png", "video": "mp4", "audio": "mp3"}[modality]
	}
	f, err := os.CreateTemp(dir, modality+"-*."+ext)
	if err != nil {
		return "", err
	}
	name := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	_ = os.Chmod(name, 0o644)
	if abs, err := filepath.Abs(name); err == nil {
		name = abs
	}
	return name, nil
}

func generationHTTP(c *Client) *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 180 * time.Second}
}

func generationRequest(ctx context.Context, c *Client, method, u string, body any, auth bool) ([]byte, http.Header, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return nil, nil, err
	}
	if auth && c != nil {
		c.authorize(req)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := generationHTTP(c).Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 128<<20))
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, resp.Header, fmt.Errorf("generation API HTTP %d: %s", resp.StatusCode, truncate(string(data), 500))
	}
	return data, resp.Header, nil
}

func generationDownload(ctx context.Context, c *Client, rawURL, base string) ([]byte, string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, "", errors.New("empty generated file URL")
	}
	if strings.HasPrefix(rawURL, "data:") {
		_, data, ok := splitDataURL(rawURL)
		if !ok {
			return nil, "", errors.New("invalid data URL")
		}
		b, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil, "", err
		}
		return b, "", nil
	}
	target, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", err
	}
	auth := false
	if parsedBase, err := url.Parse(base); err == nil && strings.EqualFold(parsedBase.Host, target.Host) {
		auth = true
	}
	data, header, err := generationRequest(ctx, c, http.MethodGet, rawURL, nil, auth)
	if err != nil {
		return nil, "", err
	}
	return data, generationExtFromHeader(header), nil
}

func generationExtFromHeader(header http.Header) string {
	ct := ""
	if header != nil {
		ct = strings.ToLower(strings.TrimSpace(header.Get("Content-Type")))
	}
	if ct == "" {
		return ""
	}
	if i := strings.Index(ct, ";"); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	switch ct {
	case "image/png":
		return "png"
	case "image/jpeg", "image/jpg":
		return "jpg"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	case "audio/mpeg", "audio/mp3":
		return "mp3"
	case "audio/wav", "audio/x-wav", "audio/wave":
		return "wav"
	case "audio/ogg", "audio/opus":
		return "ogg"
	case "audio/flac", "audio/x-flac":
		return "flac"
	case "audio/aac":
		return "aac"
	case "audio/mp4", "audio/m4a":
		return "m4a"
	case "video/mp4":
		return "mp4"
	case "video/webm":
		return "webm"
	case "video/quicktime":
		return "mov"
	}
	if exts, err := mime.ExtensionsByType(ct); err == nil && len(exts) > 0 {
		return strings.TrimPrefix(exts[0], ".")
	}
	return ""
}

func sniffGeneratedExt(data []byte, modality string) string {
	ct := http.DetectContentType(data)
	ext := generationExtFromHeader(http.Header{"Content-Type": []string{ct}})
	if ext != "" {
		return ext
	}
	switch modality {
	case "image":
		return "png"
	case "video":
		return "mp4"
	case "audio":
		return "mp3"
	}
	return "bin"
}

func findMapValue(v any, keys ...string) (string, bool) {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range keys {
			if s, ok := t[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s), true
			}
		}
		for _, child := range t {
			if s, ok := findMapValue(child, keys...); ok {
				return s, true
			}
		}
	case []any:
		for _, child := range t {
			if s, ok := findMapValue(child, keys...); ok {
				return s, true
			}
		}
	}
	return "", false
}

func decodeImageResponse(ctx context.Context, c *Client, base string, raw []byte) (generationOut, error) {
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return generationOut{}, fmt.Errorf("invalid image response: %w", err)
	}
	note, _ := findMapValue(doc, "revised_prompt")
	b64, _ := findMapValue(doc, "b64_json", "base64", "image_base64")
	var data []byte
	var ext string
	var err error
	if b64 != "" {
		if strings.HasPrefix(b64, "data:") {
			_, body, ok := splitDataURL(b64)
			if !ok {
				return generationOut{}, errors.New("invalid image data URL")
			}
			b64 = body
		}
		data, err = base64.StdEncoding.DecodeString(b64)
		if err != nil {
			if data, err = base64.RawStdEncoding.DecodeString(b64); err != nil {
				return generationOut{}, err
			}
		}
	} else {
		urlStr, ok := findMapValue(doc, "url", "image_url")
		if !ok {
			return generationOut{}, errors.New("image response has neither b64_json nor url")
		}
		data, ext, err = generationDownload(ctx, c, urlStr, base)
		if err != nil {
			return generationOut{}, err
		}
	}
	if err := validateImageBytes(data); err != nil {
		return generationOut{}, err
	}
	if ext == "" {
		ext = sniffGeneratedExt(data, "image")
	}
	return generationOut{Data: data, Ext: ext, Note: note, Usage: generationUsageFromJSON(raw)}, nil
}

func validateImageBytes(data []byte) error {
	if len(data) == 0 {
		return errors.New("image response was empty")
	}
	return nil
}

func generateImage(ctx context.Context, c *Client, kind, base, model, prompt string, media generationMedia) (generationOut, error) {
	if len(media.AudioData) > 0 {
		return generationOut{}, errors.New("audio input is not supported for image generation")
	}
	if kind == "openrouter" {
		// OpenRouter's image-capable chat models (e.g. Gemini Nano Banana)
		// generate through /chat/completions with image modality.
		var content any = prompt
		if media.Image != nil {
			content = []map[string]any{
				{"type": "text", "text": prompt},
				{"type": "image_url", "image_url": map[string]any{"url": imageDataURL(media.Image)}},
			}
		}
		body := map[string]any{
			"model":      model,
			"messages":   []map[string]any{{"role": "user", "content": content}},
			"modalities": []string{"image", "text"},
			"usage":      map[string]any{"include": true},
		}
		c.pinOpenRouterProvider(body)
		raw, header, chatErr := generationRequest(ctx, c, http.MethodPost, generationURL(base, "/chat/completions"), body, true)
		if chatErr == nil {
			ct := ""
			if header != nil {
				ct = strings.ToLower(header.Get("Content-Type"))
			}
			if strings.HasPrefix(ct, "image/") {
				ext := generationExtFromHeader(header)
				if ext == "" {
					ext = sniffGeneratedExt(raw, "image")
				}
				return generationOut{Data: raw, Ext: ext}, nil
			}
			if out, err := decodeImageResponse(ctx, c, base, raw); err == nil {
				return out, nil
			} else {
				chatErr = err
			}
		}
		if media.Image != nil {
			return generationOut{}, fmt.Errorf("openrouter image chat: %w", chatErr)
		}
		body = map[string]any{"model": model, "prompt": prompt, "usage": map[string]any{"include": true}}
		raw, header, imgErr := generationRequest(ctx, c, http.MethodPost, generationURL(base, "/images"), body, true)
		if imgErr != nil {
			return generationOut{}, fmt.Errorf("openrouter image chat: %v; /images: %v", chatErr, imgErr)
		}
		ct := ""
		if header != nil {
			ct = strings.ToLower(header.Get("Content-Type"))
		}
		if strings.HasPrefix(ct, "image/") {
			ext := generationExtFromHeader(header)
			if ext == "" {
				ext = sniffGeneratedExt(raw, "image")
			}
			return generationOut{Data: raw, Ext: ext}, nil
		}
		return decodeImageResponse(ctx, c, base, raw)
	}
	if media.Image != nil {
		fields := map[string]string{"model": model, "prompt": prompt}
		files := []generationFile{{
			Field: "image",
			Name:  generationImageName(media.Image),
			MIME:  media.Image.MIME,
			Data:  media.Image.Data,
		}}
		raw, header, err := generationMultipart(ctx, c, generationURL(base, "/images/edits"), fields, files, true)
		if err != nil {
			return generationOut{}, err
		}
		ct := ""
		if header != nil {
			ct = strings.ToLower(header.Get("Content-Type"))
		}
		if strings.HasPrefix(ct, "image/") {
			ext := generationExtFromHeader(header)
			if ext == "" {
				ext = sniffGeneratedExt(raw, "image")
			}
			return generationOut{Data: raw, Ext: ext}, nil
		}
		return decodeImageResponse(ctx, c, base, raw)
	}
	body := map[string]any{"model": model, "prompt": prompt}
	raw, header, err := generationRequest(ctx, c, http.MethodPost, generationURL(base, "/images/generations"), body, true)
	if err != nil {
		return generationOut{}, err
	}
	ct := ""
	if header != nil {
		ct = strings.ToLower(header.Get("Content-Type"))
	}
	if strings.HasPrefix(ct, "image/") {
		ext := generationExtFromHeader(header)
		if ext == "" {
			ext = sniffGeneratedExt(raw, "image")
		}
		return generationOut{Data: raw, Ext: ext}, nil
	}
	out, err := decodeImageResponse(ctx, c, base, raw)
	if err != nil {
		return generationOut{}, err
	}
	return out, nil
}

func audioTransport(m *providerModel, kind string) (string, error) {
	if kind != "openrouter" {
		// OpenAI-compatible providers use the standard speech endpoint.
		return "speech", nil
	}
	if m == nil {
		return "", errors.New("audio model not configured")
	}
	speech, chat := false, false
	for _, ep := range m.Endpoints {
		ep = strings.ToLower(strings.TrimSpace(ep))
		if strings.Contains(ep, "/audio/speech") || strings.HasSuffix(ep, "/speech") {
			speech = true
		}
		if strings.Contains(ep, "/chat/completions") || strings.HasSuffix(ep, "/responses") {
			chat = true
		}
	}
	if speech {
		return "speech", nil
	}
	if chat && m.GeneratesAudio {
		return "chat", nil
	}
	if len(m.Endpoints) == 0 {
		return "", fmt.Errorf("model %q has no endpoint metadata saved; refresh the catalog in Settings", m.ID)
	}
	return "", fmt.Errorf("model %q has no audio generation endpoint in its catalog metadata", m.ID)
}

func generateAudio(ctx context.Context, c *Client, kind, base, model, prompt, voice string, m *providerModel, media generationMedia) (generationOut, error) {
	if media.Image != nil || len(media.AudioData) > 0 {
		return generationOut{}, errors.New("media input is not supported for audio generation")
	}
	transport, err := audioTransport(m, kind)
	if err != nil {
		return generationOut{}, err
	}
	if transport == "chat" {
		return generateOpenRouterChatAudio(ctx, c, base, model, prompt, voice)
	}
	body := map[string]any{
		"model":           model,
		"input":           prompt,
		"response_format": "mp3",
	}
	if v := strings.TrimSpace(voice); v != "" {
		body["voice"] = v
	}
	raw, header, err := generationRequest(ctx, c, http.MethodPost, generationURL(base, "/audio/speech"), body, true)
	if err != nil {
		return generationOut{}, err
	}
	ct := ""
	if header != nil {
		ct = strings.ToLower(header.Get("Content-Type"))
	}
	if strings.HasPrefix(ct, "audio/") {
		ext := generationExtFromHeader(header)
		if ext == "" {
			ext = sniffGeneratedExt(raw, "audio")
		}
		return generationOut{Data: raw, Ext: ext}, nil
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err == nil {
		b64, ok := findMapValue(doc, "b64_json", "base64", "audio")
		if ok {
			if strings.HasPrefix(b64, "data:") {
				_, body, _ := splitDataURL(b64)
				b64 = body
			}
			data, err := base64.StdEncoding.DecodeString(b64)
			if err == nil {
				return generationOut{Data: data, Ext: sniffGeneratedExt(data, "audio"), Usage: generationUsageFromJSON(raw)}, nil
			}
		}
	}
	if len(raw) == 0 {
		return generationOut{}, errors.New("audio response was empty")
	}
	return generationOut{Data: raw, Ext: sniffGeneratedExt(raw, "audio"), Usage: generationUsageFromJSON(raw)}, nil
}

func generateOpenRouterChatAudio(ctx context.Context, c *Client, base, model, prompt, voice string) (generationOut, error) {
	body := map[string]any{
		"model":      model,
		"messages":   []map[string]any{{"role": "user", "content": prompt}},
		"modalities": []string{"audio", "text"},
		"stream":     true,
		"usage":      map[string]any{"include": true},
	}
	if v := strings.TrimSpace(voice); v != "" {
		body["audio"] = map[string]any{"voice": v}
	}
	raw, _, err := generationRequest(ctx, c, http.MethodPost, generationURL(base, "/chat/completions"), body, true)
	if err != nil {
		return generationOut{}, err
	}
	var chunks []string
	var usage usageInfo
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		if u := generationUsageFromJSON([]byte(payload)); !u.empty() {
			usage = u
		}
		var doc struct {
			Choices []struct {
				Delta struct {
					Audio *struct {
						Data string `json:"data"`
					} `json:"audio"`
				} `json:"delta"`
				Message struct {
					Audio *struct {
						Data string `json:"data"`
					} `json:"audio"`
				} `json:"message"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(payload), &doc) != nil {
			continue
		}
		for _, ch := range doc.Choices {
			if ch.Delta.Audio != nil && ch.Delta.Audio.Data != "" {
				chunks = append(chunks, ch.Delta.Audio.Data)
			}
			if ch.Message.Audio != nil && ch.Message.Audio.Data != "" {
				chunks = append(chunks, ch.Message.Audio.Data)
			}
		}
	}
	if len(chunks) == 0 {
		return generationOut{}, errors.New("audio response contained no audio data")
	}
	data, err := decodeAudioChunks(chunks)
	if err != nil {
		return generationOut{}, err
	}
	return generationOut{Data: data, Ext: sniffGeneratedExt(data, "audio"), Usage: usage}, nil
}

func decodeAudioChunks(chunks []string) ([]byte, error) {
	clean := make([]string, 0, len(chunks))
	for _, ch := range chunks {
		ch = strings.TrimSpace(ch)
		if strings.HasPrefix(ch, "data:") {
			if _, body, ok := splitDataURL(ch); ok {
				ch = body
			}
		}
		if ch != "" {
			clean = append(clean, ch)
		}
	}
	if len(clean) == 0 {
		return nil, errors.New("no audio data")
	}
	if b, err := decodeBase64Flexible(strings.Join(clean, "")); err == nil {
		return b, nil
	}
	var out []byte
	for _, ch := range clean {
		b, err := decodeBase64Flexible(ch)
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
	}
	return out, nil
}

func decodeBase64Flexible(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func generateVideo(ctx context.Context, c *Client, kind, base, model, prompt string, media generationMedia) (generationOut, error) {
	if len(media.AudioData) > 0 {
		return generationOut{}, errors.New("audio input is not supported for video generation")
	}
	// OpenRouter uses JSON input_references. OpenAI-compatible video APIs take
	// the reference image as multipart input_reference. Async job responses are
	// polled below.
	var raw []byte
	var header http.Header
	var err error
	if media.Image != nil && kind != "openrouter" {
		fields := map[string]string{"model": model, "prompt": prompt}
		files := []generationFile{{
			Field: "input_reference",
			Name:  generationImageName(media.Image),
			MIME:  media.Image.MIME,
			Data:  media.Image.Data,
		}}
		raw, header, err = generationMultipart(ctx, c, generationURL(base, "/videos"), fields, files, true)
	} else {
		body := map[string]any{"model": model, "prompt": prompt}
		if media.Image != nil {
			body["input_references"] = []map[string]any{{
				"type":      "image_url",
				"image_url": map[string]any{"url": imageDataURL(media.Image)},
			}}
		}
		raw, header, err = generationRequest(ctx, c, http.MethodPost, generationURL(base, "/videos"), body, true)
	}
	if err != nil {
		return generationOut{}, err
	}
	if header != nil && strings.HasPrefix(strings.ToLower(header.Get("Content-Type")), "video/") {
		ext := generationExtFromHeader(header)
		if ext == "" {
			ext = sniffGeneratedExt(raw, "video")
		}
		return generationOut{Data: raw, Ext: ext}, nil
	}
	doc, err := unmarshalAny(raw)
	if err != nil {
		return generationOut{}, fmt.Errorf("invalid video response: %w", err)
	}
	usage := generationUsageFromJSON(raw)
	id, _ := findMapValue(doc, "id", "task_id", "job_id")
	status, _ := findMapValue(doc, "status", "state")
	if videoFailed(status) {
		return generationOut{}, fmt.Errorf("video generation failed: %s", truncate(string(raw), 300))
	}
	if urlStr, ok := findMapValue(doc, "video_url", "url", "output_url"); ok && urlStr != "" && (status == "" || videoDone(status)) {
		data, ext, err := generationDownload(ctx, c, urlStr, base)
		if err != nil {
			return generationOut{}, err
		}
		if ext == "" {
			ext = sniffGeneratedExt(data, "video")
		}
		return generationOut{Data: data, Ext: ext, Usage: usage}, nil
	}
	if id == "" {
		return generationOut{}, fmt.Errorf("video response missing job id: %s", truncate(string(raw), 300))
	}
	for {
		if err := ctx.Err(); err != nil {
			return generationOut{}, fmt.Errorf("video generation timed out: %w", err)
		}
		pollRaw, _, err := generationRequest(ctx, c, http.MethodGet, generationURL(base, "/videos/"+url.PathEscape(id)), nil, true)
		if err != nil {
			return generationOut{}, err
		}
		if u := generationUsageFromJSON(pollRaw); !u.empty() {
			usage = u
		}
		pdoc, err := unmarshalAny(pollRaw)
		if err != nil {
			return generationOut{}, fmt.Errorf("invalid video poll response: %w", err)
		}
		pstatus, _ := findMapValue(pdoc, "status", "state")
		if videoFailed(pstatus) {
			return generationOut{}, fmt.Errorf("video generation failed: %s", truncate(string(pollRaw), 300))
		}
		if urlStr, ok := findMapValue(pdoc, "video_url", "url", "output_url"); ok && urlStr != "" && (pstatus == "" || videoDone(pstatus)) {
			data, ext, err := generationDownload(ctx, c, urlStr, base)
			if err != nil {
				return generationOut{}, err
			}
			if ext == "" {
				ext = sniffGeneratedExt(data, "video")
			}
			return generationOut{Data: data, Ext: ext, Usage: usage}, nil
		}
		if videoDone(pstatus) {
			content, cheader, err := generationRequest(ctx, c, http.MethodGet, generationURL(base, "/videos/"+url.PathEscape(id)+"/content"), nil, true)
			if err != nil {
				return generationOut{}, err
			}
			if len(content) == 0 {
				return generationOut{}, errors.New("video content was empty")
			}
			ext := generationExtFromHeader(cheader)
			if ext == "" {
				ext = sniffGeneratedExt(content, "video")
			}
			return generationOut{Data: content, Ext: ext, Usage: usage}, nil
		}
		timer := time.NewTimer(1 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return generationOut{}, fmt.Errorf("video generation timed out: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

func unmarshalAny(raw []byte) (any, error) {
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc, nil
}

func videoDone(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "complete", "succeeded", "success", "done", "ready":
		return true
	}
	return false
}

func videoFailed(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "failed", "failure", "error", "cancelled", "canceled", "rejected":
		return true
	}
	return false
}
