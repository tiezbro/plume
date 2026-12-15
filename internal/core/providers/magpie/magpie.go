// Package magpie 把 Magpie 的模型网关与资源库接给 Plume，做法照旧插件 plume.magpie（plume-plugins 的 `plugins/magpie`）：
//
// 在数据目录里写一个 Magpie 用的 Agent 插件文件夹，登记全局指令、技能目录与 MCP 资源库路径；
// 人在 Magpie 的「设置 → 插件」里添加它，或在 Plume 模型设置页直接双向编辑网关配置、密钥与模型列表，
// 均以 0600 原子写回 `credentials.json` 并无损保留未知字段。
package magpie

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"plume/internal/infra/locales"
	"plume/internal/infra/storage/atomicfile"
)

// 都在数据目录的 `magpie/` 下。
const (
	dirName              = "magpie"
	agentDirName         = "plume-mygo"
	credentialsName      = "credentials.json"
	instructionsFileName = "instructions.md"
	skillsDirName        = "skills"
	mcpConfigFileName    = "mcp.json"
)

// 模型引用 `magpie/<网关里的模型 id>` 的前缀，Magpie 写 defaultModel 时带着它。
const modelPrefix = "magpie/"

// Model 是网关里的一个模型。
type Model struct {
	// ID 是网关认的模型名，如 `company/gpt-5.6-sol`。
	ID   string
	Name string
	// Context 是上下文窗口的 token 数，Magpie 不知道时是 0。
	Context int
	// MaxOutputTokens 是模型最大输出 token 数，未声明时为 0（由上层目录默认值补齐）。
	MaxOutputTokens int
}

// Gateway 是 Magpie 写进来的网关。Magpie 断开时只留下空的 `magpie` 块，这时 Connected 为假。
type Gateway struct {
	Connected bool
	Name      string
	Enabled   *bool
	API       string
	BaseURL   string
	APIKey    string
	Models    []Model
	// DefaultModel 是 Magpie 在 Agent 页给 Plume 选的模型 id（去掉了 `magpie/` 前缀），没选时为空。
	DefaultModel string
}

// IsEnabled 返回网关是否启用；未显式配置 Enabled 时默认为 true。
func (g Gateway) IsEnabled() bool {
	if g.Enabled == nil {
		return true
	}
	return *g.Enabled
}

// Dir 是 dataDir 下放 Agent 插件文件夹和 credentials.json 的目录。
func Dir(dataDir string) string {
	return filepath.Join(dataDir, dirName)
}

// AgentDir 是人要在 Magpie 里添加的 Agent 插件文件夹。
func AgentDir(dataDir string) string {
	return filepath.Join(Dir(dataDir), agentDirName)
}

// CredentialsPath 是 Magpie 写网关的文件。
func CredentialsPath(dataDir string) string {
	return filepath.Join(Dir(dataDir), credentialsName)
}

// Setup 写出 Agent 插件文件夹，并建好只给本人读写的空 credentials.json：Magpie 原地改这个文件、不改权限，
// 先建好它里面的 key 就不会是别人可读的。内容没变的文件不重写：Magpie 可能盯着它们。
func Setup(dataDir string) error {
	agentDir := AgentDir(dataDir)
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		return err
	}
	credentials := CredentialsPath(dataDir)
	file, err := os.OpenFile(credentials, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	switch {
	case err == nil:
		_, err = file.WriteString("{}\n")
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
	case errors.Is(err, os.ErrExist):
		// 若已有 credentials.json 权限过宽（如 0644），统一收紧为 0600 防止同机其他用户读取 API Key。
		if info, lerr := os.Lstat(credentials); lerr == nil && info.Mode().IsRegular() && info.Mode().Perm() != 0o600 {
			if cerr := os.Chmod(credentials, 0o600); cerr != nil {
				return cerr
			}
		}
	default:
		return err
	}

	home, _ := os.UserHomeDir()
	files, err := agentFiles(Dir(dataDir), credentials, home)
	if err != nil {
		return err
	}
	for name, content := range files {
		path := filepath.Join(agentDir, name)
		if existing, err := os.ReadFile(path); err == nil && string(existing) == content {
			continue
		}
		tmp, err := os.CreateTemp(agentDir, ".agent-*.tmp")
		if err != nil {
			return err
		}
		tmpPath := tmp.Name()
		if _, err := tmp.WriteString(content); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if err := tmp.Sync(); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if err := tmp.Chmod(0o644); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		if err := atomicfile.RenameWithRetry(tmpPath, path); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
	}
	return nil
}

// agentFiles 是 Agent 插件的文件：文件名 → 内容。路径写成 `~/…`，和旧插件一样。
func agentFiles(dir, credentials, home string) (map[string]string, error) {
	tilde := func(path string) string {
		if home != "" && (path == home || strings.HasPrefix(path, home+string(filepath.Separator))) {
			return "~" + path[len(home):]
		}
		return path
	}
	agent := map[string]any{
		// 和旧 Plume 的 `plume` 分开：两个都装着时，Magpie 的 Agent 页里是两行，各选各的模型。
		"id":   "plume-mygo",
		"name": "Plume (mygo)",
		"icon": agentIcon,
		// Magpie 按这个目录判断装没装。
		"dir":          tilde(dir),
		"config":       tilde(credentials),
		"model":        "defaultModel",
		"prefix":       modelPrefix,
		"notice":       "Plume uses the new model from its next turn.",
		"globalPrompt": tilde(filepath.Join(dir, instructionsFileName)),
		"skills":       tilde(filepath.Join(dir, skillsDirName)),
		"mcp": map[string]any{
			"config": tilde(filepath.Join(dir, mcpConfigFileName)),
			"key":    "mcpServers",
		},
	}
	agentJSON, err := json.MarshalIndent(agent, "", "\t")
	if err != nil {
		return nil, err
	}
	script := strings.Join([]string{
		"// Written by Plume (mygo) each time it starts; edits here are overwritten.",
		"// Plume as a Magpie agent: pick one of Magpie's models for it on the Agents page.",
		"",
		"export const agent = " + string(agentJSON) + ";",
		"",
		"export function connect({ gateway, models }) {",
		"\treturn {",
		// 不带 /v1：拼请求地址时会处理。Magpie 看 apiKey 还是不是它给的那个，判断这一行是否仍然接着。
		`		"magpie.baseUrl": gateway.url,`,
		`		"magpie.apiKey": gateway.key,`,
		`		"magpie.models": models,`,
		"\t};",
		"}",
		"",
	}, "\n")
	manifest, err := json.MarshalIndent(map[string]any{
		"name":        "@magpie-community/agent-plume-mygo",
		"version":     "0.1.0",
		"private":     true,
		"description": "Plume (mygo) as a magpie agent: pick one of magpie's models for it on the Agents page",
		"type":        "module",
		"files":       []string{"plume-mygo.agent.js", "README.md"},
		"keywords":    []string{"magpie", "magpie-agent", "plume"},
		"magpie":      map[string]string{"agent": "./plume-mygo.agent.js"},
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	readme := strings.Join([]string{
		"# Plume (mygo)",
		"",
		"Plume (mygo) as a Magpie agent: pick one of Magpie's models for it on the Agents page, and its next turn goes through Magpie's gateway.",
		"",
		"Plume writes this folder each time it starts; edits here are overwritten.",
		"Add this folder in Magpie under Settings → Plugins.",
		"",
		"Magpie writes the gateway and the chosen model to `" + tilde(credentials) + "`.",
		"",
	}, "\n")
	return map[string]string{
		"package.json":        string(manifest) + "\n",
		"plume-mygo.agent.js": script,
		"README.md":           readme,
	}, nil
}

// Read 读 credentials.json。读不了、读不懂时返回错误，错误里不转述文件内容：里面有 key。
func Read(dataDir string) (Gateway, error) {
	path := CredentialsPath(dataDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		return Gateway{}, locales.Wrap(locales.MagpieReadFailed(path, err.Error()), err)
	}
	var file struct {
		Magpie *struct {
			Name    string `json:"name"`
			Enabled *bool  `json:"enabled"`
			API     string `json:"api"`
			BaseURL string `json:"baseUrl"`
			APIKey  string `json:"apiKey"`
			Models  []struct {
				ID              string `json:"id"`
				Name            string `json:"name"`
				Context         int    `json:"context"`
				MaxOutputTokens int    `json:"maxOutputTokens"`
				MaxTokens       int    `json:"maxTokens"`
			} `json:"models"`
		} `json:"magpie"`
		DefaultModel any `json:"defaultModel"`
	}
	if strings.TrimSpace(string(raw)) != "" {
		if err := json.Unmarshal(raw, &file); err != nil {
			return Gateway{}, errors.New(locales.MagpieInvalidJSON(path))
		}
	}
	// 缺字段是常态：Magpie 断开时逐键删掉，留下空的 `magpie` 块。
	if file.Magpie == nil || file.Magpie.BaseURL == "" || file.Magpie.APIKey == "" {
		return Gateway{}, nil
	}
	gateway := Gateway{
		Connected: true,
		Name:      strings.TrimSpace(file.Magpie.Name),
		Enabled:   file.Magpie.Enabled,
		API:       strings.TrimSpace(file.Magpie.API),
		BaseURL:   file.Magpie.BaseURL,
		APIKey:    file.Magpie.APIKey,
	}
	for _, model := range file.Magpie.Models {
		if model.ID == "" {
			continue
		}
		name := model.Name
		if name == "" {
			name = model.ID
		}
		maxOut := model.MaxOutputTokens
		if maxOut <= 0 {
			maxOut = model.MaxTokens
		}
		gateway.Models = append(gateway.Models, Model{
			ID:              model.ID,
			Name:            name,
			Context:         model.Context,
			MaxOutputTokens: maxOut,
		})
	}
	if value, ok := file.DefaultModel.(string); ok && strings.HasPrefix(value, modelPrefix) {
		gateway.DefaultModel = strings.TrimPrefix(value, modelPrefix)
	}
	return gateway, nil
}
