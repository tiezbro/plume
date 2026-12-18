// write.go 提供 Magpie credentials.json 的 0600 原子写回、增量更新、模型增删改、远程拉取刷新与断开清空能力，
// 全程无损保留顶层、magpie 块与单个模型条目中 Magpie 写入的未知字段。
package magpie

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"plume/internal/core/llm"
	"plume/internal/infra/storage/atomicfile"
)

// Write 将用户在 Plume 设置页对 Magpie 网关的修改（改名、启停、API 格式、URL/Key、模型列表）原子写回 magpie/credentials.json。
// 无损保留文件内顶层未知键、magpie 块内未知键、单个模型条目上的未知键以及非空 defaultModel，且文件权限恒为 0600。
func Write(dataDir string, gw Gateway) error {
	baseURL := strings.TrimSpace(gw.BaseURL)
	apiKey := strings.TrimSpace(gw.APIKey)
	if baseURL == "" || apiKey == "" {
		return errors.New("magpie gateway requires baseUrl and apiKey")
	}

	root, err := loadCredentialsDoc(dataDir)
	if err != nil {
		return err
	}

	block := map[string]any{}
	existingModelExtras := map[string]map[string]any{}
	if prev, ok := root["magpie"].(map[string]any); ok {
		maps.Copy(block, prev)
		if rawModels, ok := prev["models"].([]any); ok {
			for _, item := range rawModels {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if id, _ := m["id"].(string); strings.TrimSpace(id) != "" {
					existingModelExtras[strings.TrimSpace(id)] = m
				}
			}
		}
	}

	block["baseUrl"] = baseURL
	block["apiKey"] = apiKey
	if name := strings.TrimSpace(gw.Name); name != "" {
		block["name"] = name
	} else {
		delete(block, "name")
	}
	if gw.Enabled != nil {
		block["enabled"] = *gw.Enabled
	}
	if api := strings.TrimSpace(gw.API); api != "" {
		block["api"] = api
	} else {
		delete(block, "api")
	}

	models := make([]map[string]any, 0, len(gw.Models))
	for _, m := range gw.Models {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = id
		}
		entry := map[string]any{}
		if prev, ok := existingModelExtras[id]; ok {
			maps.Copy(entry, prev)
		}
		entry["id"] = id
		entry["name"] = name
		if m.Context > 0 {
			entry["context"] = m.Context
		} else {
			delete(entry, "context")
		}
		if m.MaxOutputTokens > 0 {
			entry["maxOutputTokens"] = m.MaxOutputTokens
		} else {
			delete(entry, "maxOutputTokens")
		}
		models = append(models, entry)
	}
	block["models"] = models
	root["magpie"] = block

	if def := strings.TrimSpace(gw.DefaultModel); def != "" {
		if !strings.HasPrefix(def, modelPrefix) {
			def = modelPrefix + def
		}
		root["defaultModel"] = def
	}
	return writeCredentialsDoc(dataDir, root)
}

// Update 读取当前 credentials.json、应用变更函数并 0600 原子写回，返回最新 Gateway 快照。
func Update(dataDir string, mutate func(*Gateway) error) (Gateway, error) {
	gw, err := Read(dataDir)
	if err != nil {
		return Gateway{}, err
	}
	if !gw.Connected {
		return Gateway{}, errors.New("magpie gateway is not connected")
	}
	if mutate != nil {
		if err := mutate(&gw); err != nil {
			return Gateway{}, err
		}
	}
	if err := Write(dataDir, gw); err != nil {
		return Gateway{}, err
	}
	return Read(dataDir)
}

// UpsertModel 新增、修改或重命名 Magpie 网关中的一个模型并原子写回 credentials.json。
func UpsertModel(dataDir, origID string, model Model) (Gateway, error) {
	id := strings.TrimSpace(model.ID)
	if id == "" {
		return Gateway{}, errors.New("magpie model id cannot be empty")
	}
	name := strings.TrimSpace(model.Name)
	if name == "" {
		name = id
	}
	nextModel := Model{ID: id, Name: name, Context: model.Context}
	return Update(dataDir, func(gw *Gateway) error {
		orig := strings.TrimSpace(origID)
		for _, m := range gw.Models {
			if m.ID == id && m.ID != orig {
				return fmt.Errorf("magpie model %q already exists", id)
			}
		}
		replaced := false
		out := make([]Model, 0, len(gw.Models)+1)
		for _, m := range gw.Models {
			if orig != "" && m.ID == orig {
				out = append(out, nextModel)
				replaced = true
				continue
			}
			out = append(out, m)
		}
		if !replaced {
			out = append(out, nextModel)
		}
		gw.Models = out
		if orig != "" && orig != id && gw.DefaultModel == orig {
			gw.DefaultModel = id
		}
		return nil
	})
}

// DeleteModels 从 Magpie credentials.json 原子删除指定模型 ID 列表。
func DeleteModels(dataDir string, ids []string) (Gateway, error) {
	if len(ids) == 0 {
		return Read(dataDir)
	}
	drop := make(map[string]bool, len(ids))
	for _, id := range ids {
		if t := strings.TrimSpace(id); t != "" {
			drop[t] = true
		}
	}
	return Update(dataDir, func(gw *Gateway) error {
		kept := make([]Model, 0, len(gw.Models))
		for _, m := range gw.Models {
			if !drop[m.ID] {
				kept = append(kept, m)
			}
		}
		gw.Models = kept
		if drop[gw.DefaultModel] {
			gw.DefaultModel = ""
		}
		return nil
	})
}

// FetchModels 向 Magpie 网关 /v1/models 端点拉取可用模型列表，用于设置页一键刷新模型目录。
func FetchModels(ctx context.Context, gw Gateway, client *http.Client) ([]Model, error) {
	base := strings.TrimRight(strings.TrimSpace(gw.BaseURL), "/")
	if base == "" {
		return nil, errors.New("magpie gateway baseUrl is empty")
	}
	endpoint := base + "/v1/models"
	if strings.HasSuffix(base, "/v1") {
		endpoint = base + "/models"
	}
	client = llm.WrapProviderHTTPClient(client, 15*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if key := strings.TrimSpace(gw.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("x-api-key", key)
	}
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("magpie fetch models HTTP %d", resp.StatusCode)
	}
	return parseFetchedModels(body)
}

func parseFetchedModels(body []byte) ([]Model, error) {
	var payload struct {
		Data   []fetchedModelWire `json:"data"`
		Models []fetchedModelWire `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	src := payload.Data
	if len(src) == 0 {
		src = payload.Models
	}
	seen := make(map[string]bool, len(src))
	out := make([]Model, 0, len(src))
	for _, item := range src {
		id := strings.TrimSpace(item.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(item.DisplayName)
		if name == "" {
			name = strings.TrimSpace(item.Name)
		}
		if name == "" {
			name = id
		}
		ctxWin := item.Context
		if ctxWin <= 0 {
			ctxWin = item.ContextWindow
		}
		if ctxWin <= 0 {
			ctxWin = item.ContextLength
		}
		out = append(out, Model{ID: id, Name: name, Context: ctxWin})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

type fetchedModelWire struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	DisplayName   string `json:"display_name"`
	Context       int    `json:"context"`
	ContextWindow int    `json:"context_window"`
	ContextLength int    `json:"context_length"`
}

// Disconnect 断开 Magpie 网关：清空 magpie 块并移除指向 magpie/ 的 defaultModel，保留其他未知键。
func Disconnect(dataDir string) error {
	root, err := loadCredentialsDoc(dataDir)
	if err != nil {
		return err
	}
	root["magpie"] = map[string]any{}
	if def, ok := root["defaultModel"].(string); ok && strings.HasPrefix(def, modelPrefix) {
		delete(root, "defaultModel")
	}
	return writeCredentialsDoc(dataDir, root)
}

func loadCredentialsDoc(dataDir string) (map[string]any, error) {
	path := CredentialsPath(dataDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return map[string]any{}, nil
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	if root == nil {
		root = map[string]any{}
	}
	return root, nil
}

func writeCredentialsDoc(dataDir string, root map[string]any) error {
	dir := Dir(dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return atomicfile.WritePrivate(CredentialsPath(dataDir), body)
}
