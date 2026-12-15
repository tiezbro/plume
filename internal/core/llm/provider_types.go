// provider_types.go 定义多协议模型供应商与模型配置结构、校验规则与原子持久化存储（0600 权限）。
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"plume/internal/infra/storage/atomicfile"
)

// APIFormat 定义供应商使用的上游模型协议格式，与 Electron 版 Plume 保持完全一致。
type APIFormat string

// APIOpenAIResponses 等常量标识当前支持的三大上游大模型线协议格式。
const (
	APIOpenAIResponses   APIFormat = "openai-responses"
	APIOpenAIChat        APIFormat = "openai-chat-completions"
	APIAnthropicMessages APIFormat = "anthropic-messages"
)

// 模型上限默认值。
const (
	DefaultContextWindow   = 128000
	DefaultMaxOutputTokens = 16384
)

// ProviderRouteChatGPTPlan 标记通过 ChatGPT 订阅 OAuth 通道访问 OpenAI Responses API 的托管供应商。
const ProviderRouteChatGPTPlan = "chatgpt-plan"

// PricingSourceManual / PricingSourceCatalog 标记价格来自手填还是模型目录。
const (
	PricingSourceManual  = "manual"
	PricingSourceCatalog = "catalog"
)

// PricingTier 是长上下文阶梯价：输入超过 AboveTokens 后改按这一档计价（美元/百万 token）。
type PricingTier struct {
	AboveTokens float64  `json:"aboveTokens"`
	Input       float64  `json:"input"`
	Output      float64  `json:"output"`
	CacheRead   *float64 `json:"cacheRead,omitempty"`
	CacheWrite  *float64 `json:"cacheWrite,omitempty"`
}

// ModelPricing 是模型的参考价格（美元/百万 token），与 Electron 版字段一致。
type ModelPricing struct {
	Input      float64       `json:"input"`
	Output     float64       `json:"output"`
	CacheRead  *float64      `json:"cacheRead,omitempty"`
	CacheWrite *float64      `json:"cacheWrite,omitempty"`
	Tiers      []PricingTier `json:"tiers,omitempty"`
	Source     string        `json:"source,omitempty"`
}

// ProviderModel 描述单个供应商下配置的模型参数与能力标记。
//
// ThinkingOptions 与 ImageOutput 是 Electron 版的每模型思考档位和生图标记。
// ThinkingOptions 保持原始 JSON 以兼容旧配置，实际请求前由 ModelThinkingOptions 解码。
type ProviderModel struct {
	ModelID          string          `json:"modelId"`
	Name             string          `json:"name,omitempty"`
	ContextWindow    int             `json:"contextWindow"`
	MaxOutputTokens  int             `json:"maxOutputTokens"`
	SupportsThinking bool            `json:"supportsThinking"`
	SupportsImages   bool            `json:"supportsImages"`
	SupportsTools    bool            `json:"supportsTools"`
	Pricing          *ModelPricing   `json:"pricing,omitempty"`
	ThinkingOptions  json.RawMessage `json:"thinkingOptions,omitempty"`
	ImageOutput      *bool           `json:"imageOutput,omitempty"`
}

// ProviderConfig 描述一个可持久化保存的模型供应商配置。
type ProviderConfig struct {
	ID                 string                                `json:"id"`
	Name               string                                `json:"name"`
	API                APIFormat                             `json:"api"`
	BaseURL            string                                `json:"baseUrl"`
	APIKey             string                                `json:"apiKey,omitempty"`
	Enabled            bool                                  `json:"enabled"`
	Models             []ProviderModel                       `json:"models"`
	Route              string                                `json:"route,omitempty"` // 特殊通道标识（如 "chatgpt-plan"）
	ManagedBy          string                                `json:"-"`               // 插件/外部网关托管标记，不落盘
	ReadOnlyConnection bool                                  `json:"-"`               // 锁定 URL/API 且隐藏 Key 输入框（如 OAuth 托管通道）
	HasKey             bool                                  `json:"-"`               // 标记凭据库中是否存在密钥（不向前端暴露明文）
	TokenSource        func(context.Context) (string, error) `json:"-"`               // 运行期动态取令牌回调（如 OAuth 单飞刷新），不落盘
}

// ProviderStoreData 是 providers.json 落盘顶层结构。
type ProviderStoreData struct {
	Version   int              `json:"version"`
	Providers []ProviderConfig `json:"providers"`
}

// ProviderTestResult 记录供应商或单模型连接测试结果。
type ProviderTestResult struct {
	OK        bool
	LatencyMs int64
	Message   string
	Models    []string
}

// FetchModelsResult 记录从供应商 `/v1/models` 拉取模型列表的结果。
type FetchModelsResult struct {
	OK     bool
	Models []string
	Error  string
}

var (
	providerIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	httpURLPattern    = regexp.MustCompile(`^https?://\S+$`)
)

// IsValidAPIFormat 判断协议格式是否为受支持的三种之一。
func IsValidAPIFormat(api APIFormat) bool {
	switch api {
	case APIOpenAIResponses, APIOpenAIChat, APIAnthropicMessages:
		return true
	default:
		return false
	}
}

// APIFormatLabel 返回协议格式的简洁短名（用于分段切换与摘要）。
func APIFormatLabel(api APIFormat) string {
	switch api {
	case APIOpenAIResponses:
		return "Responses"
	case APIOpenAIChat:
		return "Chat Completions"
	case APIAnthropicMessages:
		return "Messages"
	default:
		return string(api)
	}
}

// IsValidHTTPURL 校验 BaseURL 是否以 http:// 或 https:// 开头且不含空白字符。
func IsValidHTTPURL(raw string) bool {
	return httpURLPattern.MatchString(strings.TrimSpace(raw))
}

// DefaultModelLimits 是目录里找不到时新模型的初始值（对齐 Electron DEFAULT_MODEL_LIMITS）。
//
// 能力全开：这一档接的是中转起的私有名字、刚发布的型号和自建端点，如今几乎都会思考、看图、调工具。
// 开着而不支持，供应商回一个说得清楚的错；关着而支持，是能力凭空少一块还不报错。
var DefaultModelLimits = ProviderModel{
	ContextWindow:    200_000,
	MaxOutputTokens:  32_000,
	SupportsThinking: true,
	SupportsImages:   true,
	SupportsTools:    true,
}

// UniqueProviderName 返回列表里还没人用的供应商名字，重名时追加「 2」「 3」……
// 两个同名供应商在模型选择器里无法区分，新建与导入两条路都会造出同名，所以都经这里。
func UniqueProviderName(taken []string, wanted string) string {
	used := make(map[string]bool, len(taken))
	for _, name := range taken {
		used[strings.TrimSpace(name)] = true
	}
	base := strings.TrimSpace(wanted)
	if base == "" || !used[base] {
		return wanted
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s %d", base, n)
		if !used[candidate] {
			return candidate
		}
	}
}

// MakeProviderID 根据显示名称生成唯一、合法的供应商 slug ID（避开已有 ID 与保留 ID "magpie"/"chatgpt"）。
func MakeProviderID(name string, existing []ProviderConfig) string {
	taken := map[string]bool{"magpie": true, "chatgpt": true}
	for _, p := range existing {
		taken[p.ID] = true
	}
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		case unicode.IsSpace(r) || r == '-' || r == '_' || r == '.':
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" || !providerIDPattern.MatchString(base) {
		base = "provider"
	}
	if !taken[base] {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if !taken[cand] {
			return cand
		}
	}
}

// ValidateProvider 校验并规范化供应商配置，保证落盘和请求前所有字段合法。
func ValidateProvider(p ProviderConfig) (ProviderConfig, error) {
	p.ID = strings.TrimSpace(p.ID)
	if !providerIDPattern.MatchString(p.ID) {
		return ProviderConfig{}, fmt.Errorf("invalid provider id %q", p.ID)
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return ProviderConfig{}, errors.New("provider name is required")
	}
	p.Route = strings.TrimSpace(p.Route)
	p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if !IsValidAPIFormat(p.API) {
		return ProviderConfig{}, fmt.Errorf("unsupported api format %q", p.API)
	}
	if !IsValidHTTPURL(p.BaseURL) {
		return ProviderConfig{}, errors.New("baseUrl must start with http:// or https://")
	}
	p.APIKey = strings.TrimSpace(p.APIKey)

	seen := make(map[string]bool, len(p.Models))
	models := make([]ProviderModel, 0, len(p.Models))
	for _, m := range p.Models {
		m.ModelID = strings.TrimSpace(m.ModelID)
		if m.ModelID == "" {
			return ProviderConfig{}, errors.New("model id is required")
		}
		if seen[m.ModelID] {
			return ProviderConfig{}, fmt.Errorf("duplicate model id %q", m.ModelID)
		}
		seen[m.ModelID] = true
		m.Name = strings.TrimSpace(m.Name)
		if m.Name == "" {
			m.Name = m.ModelID
		}
		if m.ContextWindow <= 0 {
			m.ContextWindow = DefaultContextWindow
		}
		if m.MaxOutputTokens <= 0 {
			m.MaxOutputTokens = DefaultMaxOutputTokens
		}
		if m.ContextWindow > 0 && m.MaxOutputTokens > m.ContextWindow {
			m.MaxOutputTokens = m.ContextWindow
		}
		m.Pricing = SanitizePricing(m.Pricing)
		models = append(models, m)
	}
	p.Models = models
	return p, nil
}

// ProvidersPath 返回数据目录下的 providers.json 路径。
func ProvidersPath(dataDir string) string {
	return filepath.Join(dataDir, "providers.json")
}

// LoadProviders 读取 providers.json；文件不存在时返回空列表且无错误。
func LoadProviders(dataDir string) ([]ProviderConfig, error) {
	path := ProvidersPath(dataDir)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return nil, nil
	}
	var data ProviderStoreData
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	out := make([]ProviderConfig, 0, len(data.Providers))
	seen := map[string]bool{}
	for _, p := range data.Providers {
		clean, err := ValidateProvider(p)
		if err != nil || seen[clean.ID] {
			continue
		}
		seen[clean.ID] = true
		out = append(out, clean)
	}
	return out, nil
}

// SaveProviders 以 0600 权限原子落盘用户配置的供应商（忽略插件/外部托管项）。
func SaveProviders(dataDir string, providers []ProviderConfig) error {
	own := make([]ProviderConfig, 0, len(providers))
	for _, p := range providers {
		if p.ManagedBy != "" {
			continue
		}
		clean, err := ValidateProvider(p)
		if err != nil {
			return err
		}
		own = append(own, clean)
	}
	body, err := json.MarshalIndent(ProviderStoreData{Version: 1, Providers: own}, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')

	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	return WriteFileAtomic(ProvidersPath(dataDir), body, 0o600)
}

// WriteFileAtomic 先写同目录临时文件再改名，崩溃时不留半个文件；mode 在改名前设好，覆盖已有文件也生效。
func WriteFileAtomic(path string, body []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath) // 写盘失败时清理临时文件
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := atomicfile.RenameWithRetry(tmpPath, path); err != nil {
		return err
	}
	ok = true
	return nil
}
