// provider_image_probe.go 实现生图模型试画探测：携带 quality=low、解析返回尺寸并在 404/405 时回退 chat-images。
package ops

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"plume/internal/core/llm"
	"strings"
	"time"
)

const imageProbePrompt = "A single small red dot on a plain white background."

func testImageProviderModel(ctx context.Context, p llm.ProviderConfig, modelID string, client *http.Client) llm.ProviderTestResult {
	started := time.Now()
	probeCtx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	client = llm.WrapProviderHTTPClient(client, 0)

	statusCode, raw, err := postImageProbe(probeCtx, p, "/v1/images/generations", map[string]any{
		"model":   modelID,
		"prompt":  imageProbePrompt,
		"n":       1,
		"quality": "low",
	}, client)
	if err != nil {
		return llm.ProviderTestResult{OK: false, LatencyMs: time.Since(started).Milliseconds(), Message: err.Error()}
	}
	// 部分 OpenAI 兼容中转/多模态网关不支持 /v1/images/generations（返回 404/405），自动回退 chat-completions 生图探测。
	if statusCode == http.StatusNotFound || statusCode == http.StatusMethodNotAllowed {
		return testChatImageProviderModel(probeCtx, p, modelID, client, started)
	}
	if statusCode < 200 || statusCode >= 300 {
		return llm.ProviderTestResult{
			OK:        false,
			LatencyMs: time.Since(started).Milliseconds(),
			Message:   fmt.Sprintf("HTTP %d: %s", statusCode, llm.TruncateRuneString(strings.TrimSpace(string(raw)), 300)),
		}
	}
	return parseImageGenerationsProbe(modelID, raw, started)
}

func testChatImageProviderModel(ctx context.Context, p llm.ProviderConfig, modelID string, client *http.Client, started time.Time) llm.ProviderTestResult {
	statusCode, raw, err := postImageProbe(ctx, p, "/v1/chat/completions", map[string]any{
		"model":      modelID,
		"modalities": []string{"image", "text"},
		"messages": []map[string]any{{
			"role":    "user",
			"content": imageProbePrompt,
		}},
	}, client)
	if err != nil {
		return llm.ProviderTestResult{OK: false, LatencyMs: time.Since(started).Milliseconds(), Message: err.Error()}
	}
	if statusCode < 200 || statusCode >= 300 {
		return llm.ProviderTestResult{
			OK:        false,
			LatencyMs: time.Since(started).Milliseconds(),
			Message:   fmt.Sprintf("HTTP %d: %s", statusCode, llm.TruncateRuneString(strings.TrimSpace(string(raw)), 300)),
		}
	}
	if errMsg := extractImageProbeError(raw); errMsg != "" {
		return llm.ProviderTestResult{
			OK:        false,
			LatencyMs: time.Since(started).Milliseconds(),
			Message:   errMsg,
		}
	}
	b64, hasRef := extractChatImagePayload(raw)
	if b64 == "" && !hasRef {
		return llm.ProviderTestResult{
			OK:        false,
			LatencyMs: time.Since(started).Milliseconds(),
			Message:   "no image returned from chat completions fallback",
		}
	}
	return llm.ProviderTestResult{
		OK:        true,
		LatencyMs: max(int64(1), time.Since(started).Milliseconds()),
		Message:   formatImageProbeMessage(modelID, b64),
	}
}

func postImageProbe(ctx context.Context, p llm.ProviderConfig, endpoint string, payload map[string]any, client *http.Client) (int, []byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, llm.JoinURL(p.BaseURL, endpoint), bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("user-agent", "Plume")
	if p.APIKey != "" {
		req.Header.Set("authorization", "Bearer "+p.APIKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

func parseImageGenerationsProbe(modelID string, raw []byte, started time.Time) llm.ProviderTestResult {
	if errMsg := extractImageProbeError(raw); errMsg != "" {
		return llm.ProviderTestResult{
			OK:        false,
			LatencyMs: time.Since(started).Milliseconds(),
			Message:   errMsg,
		}
	}
	var envelope struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
			URL     string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return llm.ProviderTestResult{
			OK:        false,
			LatencyMs: time.Since(started).Milliseconds(),
			Message:   "invalid image generation response JSON",
		}
	}
	for _, item := range envelope.Data {
		if strings.TrimSpace(item.B64JSON) != "" {
			return llm.ProviderTestResult{
				OK:        true,
				LatencyMs: max(int64(1), time.Since(started).Milliseconds()),
				Message:   formatImageProbeMessage(modelID, item.B64JSON),
			}
		}
		u := strings.TrimSpace(item.URL)
		if data := extractDataURIBase64(u); data != "" {
			return llm.ProviderTestResult{
				OK:        true,
				LatencyMs: max(int64(1), time.Since(started).Milliseconds()),
				Message:   formatImageProbeMessage(modelID, data),
			}
		}
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			return llm.ProviderTestResult{
				OK:        true,
				LatencyMs: max(int64(1), time.Since(started).Milliseconds()),
				Message:   modelID,
			}
		}
	}
	return llm.ProviderTestResult{
		OK:        false,
		LatencyMs: time.Since(started).Milliseconds(),
		Message:   "no image returned from images/generations",
	}
}

func extractImageProbeError(raw []byte) string {
	var doc struct {
		Error *struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Error == nil {
		return ""
	}
	if msg := strings.TrimSpace(doc.Error.Message); msg != "" {
		return llm.TruncateRuneString(msg, 300)
	}
	if code := strings.TrimSpace(doc.Error.Code); code != "" {
		return code
	}
	return ""
}

func extractChatImagePayload(raw []byte) (b64 string, hasRef bool) {
	var resp struct {
		Choices []struct {
			Message struct {
				Content any `json:"content"`
				Images  []struct {
					ImageURL struct {
						URL string `json:"url"`
					} `json:"image_url"`
					URL     string `json:"url"`
					B64JSON string `json:"b64_json"`
				} `json:"images"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", false
	}
	for _, choice := range resp.Choices {
		for _, img := range choice.Message.Images {
			if img.B64JSON != "" {
				return img.B64JSON, true
			}
			u := img.ImageURL.URL
			if u == "" {
				u = img.URL
			}
			if data := extractDataURIBase64(u); data != "" {
				return data, true
			}
			if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
				return "", true
			}
		}
		switch c := choice.Message.Content.(type) {
		case string:
			if idx := strings.Index(c, "data:image/"); idx >= 0 {
				if data := extractDataURIBase64(c[idx:]); data != "" {
					return data, true
				}
			}
		case []any:
			for _, item := range c {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if imgObj, ok := m["image_url"].(map[string]any); ok {
					if u, ok := imgObj["url"].(string); ok {
						if data := extractDataURIBase64(u); data != "" {
							return data, true
						}
						if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
							return "", true
						}
					}
				}
			}
		}
	}
	return "", false
}

func extractDataURIBase64(raw string) string {
	idx := strings.Index(raw, ";base64,")
	if idx < 0 {
		return ""
	}
	rest := raw[idx+len(";base64,"):]
	for i, r := range rest {
		if r == ')' || r == '"' || r == '\'' || r == ' ' || r == '\n' || r == '\r' {
			return rest[:i]
		}
	}
	return rest
}

func formatImageProbeMessage(modelID, b64 string) string {
	w, h, ok := decodeBase64ImageDimensions(b64)
	if !ok {
		return modelID
	}
	return fmt.Sprintf("%s (%d×%d)", modelID, w, h)
}

func decodeBase64ImageDimensions(b64 string) (int, int, bool) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(raw) < 12 {
		return 0, 0, false
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(raw)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
		return cfg.Width, cfg.Height, true
	}
	return decodeWebPDimensions(raw)
}

// decodeWebPDimensions 轻量解析 RIFF/WEBP 头部的 VP8/VP8L/VP8X 图像尺寸，避免引入额外依赖。
func decodeWebPDimensions(raw []byte) (int, int, bool) {
	if len(raw) < 30 || string(raw[:4]) != "RIFF" || string(raw[8:12]) != "WEBP" {
		return 0, 0, false
	}
	switch string(raw[12:16]) {
	case "VP8X":
		w := int(raw[24]) | int(raw[25])<<8 | int(raw[26])<<16
		h := int(raw[27]) | int(raw[28])<<8 | int(raw[29])<<16
		return w + 1, h + 1, w >= 0 && h >= 0
	case "VP8L":
		if len(raw) < 25 || raw[20] != 0x2f {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(raw[21:25])
		return int(bits&0x3fff) + 1, int((bits>>14)&0x3fff) + 1, true
	case "VP8 ":
		if len(raw) < 30 || raw[23] != 0x9d || raw[24] != 0x01 || raw[25] != 0x2a {
			return 0, 0, false
		}
		w := int(binary.LittleEndian.Uint16(raw[26:28]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(raw[28:30]) & 0x3fff)
		return w, h, w > 0 && h > 0
	default:
		return 0, 0, false
	}
}
