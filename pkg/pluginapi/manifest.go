// Plume 插件清单 v2 数据模型、JSON 序列化与严格解析入口 ParseManifest。
package pluginapi

import (
	"encoding/json"

	"github.com/wJiaaa/plume/pkg/internal/manifestcheck"
	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

// RuntimeKind 表示 v2 插件后端运行轨道。
type RuntimeKind string

// RuntimeNativeBin 与 RuntimeNode 定义插件清单声明的进程运行时形态。
const (
	RuntimeNativeBin RuntimeKind = "native-bin"
	RuntimeNode      RuntimeKind = "node"
)

// ValidRuntimeKind 报告 r 是否为合法的 v2 运行轨道。
func ValidRuntimeKind(r RuntimeKind) bool { return r == RuntimeNativeBin || r == RuntimeNode }

// ExecutionMode 表示外部插件声明的进程运行模式（系统硬沙箱隔离或受信任直跑）。
type ExecutionMode string

// ExecutionSandbox 与 ExecutionDirect 定义外部插件清单声明的进程执行模式枚举。
const (
	ExecutionSandbox ExecutionMode = "sandbox"
	ExecutionDirect  ExecutionMode = "direct"
)

// ValidExecutionMode 报告 m 是否为合法的 v2 插件运行模式。
func ValidExecutionMode(m ExecutionMode) bool {
	return m == ExecutionSandbox || m == ExecutionDirect
}

// Artifact 描述单个执行产物（Node 单文件 ESM 或平台原生二进制）及其小写 SHA-256 摘要。
type Artifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size,omitempty"`
}

// AssetDigest 描述 ui/ 下经 SHA-256 校验的前端静态资源白名单条目。
type AssetDigest struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size,omitempty"`
}

// ActivationMode 表示插件激活策略。
type ActivationMode string

// ActivationOnDemand 与 ActivationOnStartup 定义插件激活时机策略。
const (
	ActivationOnDemand  ActivationMode = "onDemand"
	ActivationOnStartup ActivationMode = "onStartup"
)

// ValidActivationMode 报告 m 是否为合法激活策略。
func ValidActivationMode(m ActivationMode) bool {
	return m == ActivationOnDemand || m == ActivationOnStartup
}

// ActivationSpec 描述插件激活方式及常驻理由。
type ActivationSpec struct {
	Mode   ActivationMode `json:"mode,omitempty"`
	Reason string         `json:"reason,omitempty"`
}

// EffectiveMode 返回缺省补齐为 onDemand 的生效激活策略。
func (a ActivationSpec) EffectiveMode() ActivationMode {
	if a.Mode == "" {
		return ActivationOnDemand
	}
	return a.Mode
}

// ServiceDecl 描述插件对外提供的命名跨插件服务。
type ServiceDecl struct {
	Name        string `json:"name"`
	Version     string `json:"version,omitempty"`
	Description string `json:"description,omitempty"`
}

// ToolDef 描述 v2 插件声明的单个工具契约（入参采用标准 JSON Schema）。
type ToolDef struct {
	Name         string          `json:"name"`
	Title        string          `json:"title,omitempty"`
	Description  string          `json:"description"`
	Kind         string          `json:"kind,omitempty"`
	Category     string          `json:"category,omitempty"`
	Aliases      []string        `json:"aliases,omitempty"`
	ReadOnly     bool            `json:"readOnly,omitempty"`
	TopLevelOnly bool            `json:"topLevelOnly,omitempty"`
	Dangerous    bool            `json:"dangerous,omitempty"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	TimeoutMs    int             `json:"timeoutMs,omitempty"`
}

// InterceptorDecl 描述清单声明的同步分阶段洋葱拦截器。
type InterceptorDecl struct {
	Hook  InterceptorHook  `json:"hook"`
	Phase InterceptorPhase `json:"phase"`
	Order int              `json:"order,omitempty"`
}

// CommandDecl 描述插件声明的 / 或 $ 斜杠命令。
type CommandDecl struct {
	Name        string `json:"name"`
	Prefix      string `json:"prefix,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description"`
	Usage       string `json:"usage,omitempty"`
}

// EffectivePrefix 返回缺省补齐为 "/" 的命令前缀。
func (c CommandDecl) EffectivePrefix() string {
	if c.Prefix == "" {
		return "/"
	}
	return c.Prefix
}

// CommandListResponse 是 command.list 请求的响应载荷。
type CommandListResponse struct {
	Commands []CommandDecl `json:"commands"`
}

// CommandExecRequest 是 command.exec 请求载荷。
type CommandExecRequest struct {
	Command   string `json:"command"`
	Prefix    string `json:"prefix,omitempty"`
	Args      string `json:"args,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	CWD       string `json:"cwd,omitempty"`
}

// CommandExecResponse 是 command.exec 响应载荷。
type CommandExecResponse struct {
	Handled bool            `json:"handled"`
	Output  string          `json:"output,omitempty"`
	Prompt  string          `json:"prompt,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// ResourceSchemeDecl 描述插件声明的只读自定义 scheme:// 资源域。
type ResourceSchemeDecl struct {
	Scheme      string `json:"scheme"`
	Description string `json:"description,omitempty"`
	ReadOnly    bool   `json:"readOnly,omitempty"`
}

// SearchHintRoot 表示 process.stdio 候选搜索目录允许的 7 大受控根锚点白名单。
type SearchHintRoot string

// SearchHintRootHome 等常量定义跨平台二进制探测路径的锚点根目录枚举。
const (
	SearchHintRootHome         SearchHintRoot = "HOME"
	SearchHintRootPath         SearchHintRoot = "PATH"
	SearchHintRootApplications SearchHintRoot = "APPLICATIONS"
	SearchHintRootLocalAppData SearchHintRoot = "LOCALAPPDATA"
	SearchHintRootProgramFiles SearchHintRoot = "PROGRAMFILES"
	SearchHintRootOpt          SearchHintRoot = "OPT"
	SearchHintRootUsrLocal     SearchHintRoot = "USR_LOCAL"
)

// ValidSearchHintRoot 报告 r 是否属于 process.stdio 搜索提示允许的 7 大根锚点之一。
func ValidSearchHintRoot(r SearchHintRoot) bool {
	return manifestcheck.IsValidSearchHintRoot(string(r))
}

// BinarySearchHint 描述 process.stdio 可执行文件的声明式搜索目录提示（仅限白名单根锚点下相对路径与受控通配）。
type BinarySearchHint struct {
	Root    SearchHintRoot `json:"root"`
	Subpath string         `json:"subpath,omitempty"`
	Glob    string         `json:"glob,omitempty"`
	OS      string         `json:"os,omitempty"`
}

// CapabilityGrant 描述插件申请的单个受控宿主能力及作用域约束。
type CapabilityGrant struct {
	Name        Capability         `json:"name"`
	Scope       string             `json:"scope,omitempty"`
	Domains     []string           `json:"domains,omitempty"`
	Binaries    []string           `json:"binaries,omitempty"`
	SearchHints []BinarySearchHint `json:"searchHints,omitempty"`
	Reason      string             `json:"reason,omitempty"`
}

// UISlotKind 表示 v2 插件可声明的隔离 HTML 槽位与原生轻槽位类型。
type UISlotKind string

// UISlotPage 等常量定义插件可声明的全部宿主 UI 扩展槽位类型。
const (
	// 第一层：隔离 HTML 视图槽位
	UISlotPage             UISlotKind = "page"
	UISlotPanel            UISlotKind = "panel"
	UISlotSettings         UISlotKind = "settings"
	UISlotToolCard         UISlotKind = "tool_card"
	UISlotRequestCard      UISlotKind = "request_card"
	UISlotCodeBlock        UISlotKind = "code_block"
	UISlotDocumentViewer   UISlotKind = "document_viewer"
	UISlotAgentDelivery    UISlotKind = "agent_delivery"
	UISlotConversationCard UISlotKind = "conversation_card"

	// 第二层：原生轻槽位、菜单与接管者
	UISlotComposerItem       UISlotKind = "composer_item"
	UISlotComposerChip       UISlotKind = "composer_chip"
	UISlotComposerAbove      UISlotKind = "composer_above"
	UISlotSessionToolbar     UISlotKind = "session_toolbar"
	UISlotTurnFooter         UISlotKind = "turn_footer"
	UISlotReplyAction        UISlotKind = "reply_action"
	UISlotEnvironmentSection UISlotKind = "environment_section"
	UISlotSessionMark        UISlotKind = "session_mark"
	UISlotWelcomeLine        UISlotKind = "welcome_line"
	UISlotComposerHint       UISlotKind = "composer_hint"
	UISlotDeleteNote         UISlotKind = "delete_note"
	UISlotSessionMenuItem    UISlotKind = "session_menu_item"
	UISlotQueueAction        UISlotKind = "queue_action"
	UISlotQuoteAction        UISlotKind = "quote_action"
	UISlotMentions           UISlotKind = "mentions"
	UISlotToolLine           UISlotKind = "tool_line"
	UISlotSkin               UISlotKind = "skin"
	UISlotReplyTransform     UISlotKind = "reply_transform"
	UISlotLinkOpener         UISlotKind = "link_opener"
	UISlotTerminalOpener     UISlotKind = "terminal_opener"
	UISlotTerminalRunner     UISlotKind = "terminal_runner"
	UISlotNativeSettings     UISlotKind = "native_settings"
	UISlotRailMeter          UISlotKind = "rail_meter"
	UISlotPageSidebar        UISlotKind = "page_sidebar"
	UISlotStartPaneItem      UISlotKind = "start_pane_item"
)

// ValidUISlotKind 报告 k 是否为合法的 v2 界面槽位类型。
func ValidUISlotKind(k UISlotKind) bool {
	switch k {
	case UISlotPage, UISlotPanel, UISlotSettings, UISlotToolCard, UISlotRequestCard,
		UISlotCodeBlock, UISlotDocumentViewer, UISlotAgentDelivery, UISlotConversationCard,
		UISlotComposerItem, UISlotComposerChip, UISlotComposerAbove, UISlotSessionToolbar,
		UISlotTurnFooter, UISlotReplyAction, UISlotEnvironmentSection, UISlotSessionMark,
		UISlotWelcomeLine, UISlotComposerHint, UISlotDeleteNote, UISlotSessionMenuItem,
		UISlotQueueAction, UISlotQuoteAction, UISlotMentions, UISlotToolLine, UISlotSkin,
		UISlotReplyTransform, UISlotLinkOpener, UISlotTerminalOpener, UISlotTerminalRunner,
		UISlotNativeSettings, UISlotRailMeter, UISlotPageSidebar, UISlotStartPaneItem:
		return true
	default:
		return false
	}
}

// UISlotDecl 描述清单中声明的单个 UI 槽位扩展点。
type UISlotDecl struct {
	Kind             UISlotKind         `json:"kind"`
	ID               string             `json:"id"`
	Title            string             `json:"title,omitempty"`
	Entry            string             `json:"entry,omitempty"`
	Presentation     UISlotPresentation `json:"presentation,omitempty"`
	Icon             string             `json:"icon,omitempty"`
	PageID           string             `json:"pageId,omitempty"`
	Extensions       []string           `json:"extensions,omitempty"`
	Languages        []string           `json:"languages,omitempty"`
	Tools            []string           `json:"tools,omitempty"`
	Order            int                `json:"order,omitempty"`
	MultiInstance    bool               `json:"multiInstance,omitempty"`
	Toolbar          bool               `json:"toolbar,omitempty"`
	NavPlacement     NavPlacement       `json:"navPlacement,omitempty"`
	DefaultNavSlot   NavSlot            `json:"defaultNavSlot,omitempty"`
	SettingsNavGroup SettingsNavGroup   `json:"settingsNavGroup,omitempty"`
	ToolLine         json.RawMessage    `json:"toolLine,omitempty"`
	Skin             json.RawMessage    `json:"skin,omitempty"`
	ReplyTransform   json.RawMessage    `json:"replyTransform,omitempty"`
}

// ResourceLimits 描述插件申请的并发度（1–8）与内存上限（≤ 512 MiB）。
type ResourceLimits struct {
	MaxToolConcurrency int `json:"maxToolConcurrency,omitempty"`
	MaxMemoryMB        int `json:"maxMemoryMB,omitempty"`
}

// Manifest 描述符合 manifest-v2.schema.json 的 Plume v2 插件清单。
type Manifest struct {
	ManifestVersion int                  `json:"manifestVersion"`
	ID              string               `json:"id"`
	Version         string               `json:"version"`
	DisplayName     string               `json:"displayName"`
	Description     string               `json:"description,omitempty"`
	API             VersionRange         `json:"api"`
	Runtime         RuntimeKind          `json:"runtime"`
	Execution       ExecutionMode        `json:"execution,omitempty"`
	Artifacts       map[string]Artifact  `json:"artifacts"`
	UIAssets        []AssetDigest        `json:"uiAssets,omitempty"`
	Activation      ActivationSpec       `json:"activation,omitempty"`
	Observe         StewardObserveScope  `json:"observe,omitempty"`
	Manage          StewardManageScope   `json:"manage,omitempty"`
	Inject          []string             `json:"inject,omitempty"`
	Provides        []ServiceDecl        `json:"provides,omitempty"`
	Tools           []ToolDef            `json:"tools,omitempty"`
	Events          []EventHook          `json:"events,omitempty"`
	Interceptors    []InterceptorDecl    `json:"interceptors,omitempty"`
	Commands        []CommandDecl        `json:"commands,omitempty"`
	Resources       []ResourceSchemeDecl `json:"resources,omitempty"`
	Engines         []EngineDecl         `json:"engines,omitempty"`
	Providers       bool                 `json:"providers,omitempty"`
	Capabilities    []CapabilityGrant    `json:"capabilities,omitempty"`
	UISlots         []UISlotDecl         `json:"uiSlots,omitempty"`
	Limits          *ResourceLimits      `json:"limits,omitempty"`
}

// EffectiveExecution 返回缺省补齐为 ExecutionSandbox 的生效进程运行模式。
func (m Manifest) EffectiveExecution() ExecutionMode {
	if m.Execution == "" {
		return ExecutionSandbox
	}
	return m.Execution
}

// MarshalJSON 确保空映射输出为 {} 且零值 Activation 省略，支持与 ParseManifest 无损往返。
func (m Manifest) MarshalJSON() ([]byte, error) {
	type manifestAlias Manifest
	out := struct {
		manifestAlias
		Activation *ActivationSpec `json:"activation,omitempty"`
	}{manifestAlias: manifestAlias(m)}
	if out.Artifacts == nil {
		out.Artifacts = map[string]Artifact{}
	}
	if m.Activation.Mode != "" || m.Activation.Reason != "" {
		cp := m.Activation
		out.Activation = &cp
	}
	return json.Marshal(out)
}

var (
	manifestRequiredFields = []string{
		"manifestVersion", "id", "version", "displayName", "api", "runtime", "artifacts",
	}
	manifestOptionalFields = []string{
		"description", "execution", "uiAssets", "activation", "observe", "manage",
		"inject", "provides", "tools", "events", "interceptors",
		"commands", "resources", "engines", "providers", "capabilities", "uiSlots", "limits",
	}
)

// ParseManifest 严格解析外部插件的 v2 manifest.json 原始字节，并执行全部结构与语义校验。
func ParseManifest(raw []byte) (Manifest, error) {
	if len(raw) == 0 {
		return Manifest{}, NewError(CodeInvalidManifest, "manifest is empty")
	}
	if len(raw) > MaxManifestBytes {
		return Manifest{}, NewError(CodeInvalidManifest, "manifest exceeds 128 KiB limit")
	}
	root, err := strictjson.Parse(raw, MaxJSONDepth)
	if err != nil {
		return Manifest{}, NewError(CodeInvalidManifest, err.Error())
	}
	if err := root.CheckObjectFields(manifestRequiredFields, manifestOptionalFields); err != nil {
		return Manifest{}, NewError(CodeInvalidManifest, err.Error())
	}
	mv, err := root.Get("manifestVersion").AsInt64()
	if err != nil || mv != ManifestVersion {
		return Manifest{}, NewError(CodeInvalidManifest, "manifestVersion must be integer 2")
	}
	r := strictjson.FieldReader{Node: root}
	m := Manifest{
		ManifestVersion: int(mv),
		ID:              r.ReqStr("id"),
		Version:         r.ReqStr("version"),
		DisplayName:     r.ReqStr("displayName"),
		Description:     r.OptStr("description"),
		Runtime:         RuntimeKind(r.ReqStr("runtime")),
	}
	if r.Err != nil {
		return Manifest{}, NewError(CodeInvalidManifest, r.Err.Error())
	}
	if m.API, err = decodeVersionRangeNode(root.Get("api")); err != nil {
		return Manifest{}, NewError(CodeInvalidManifest, "manifest api: "+err.Error())
	}
	if err := decodeManifestBody(root, &m); err != nil {
		return Manifest{}, NewError(CodeInvalidManifest, err.Error())
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	// 外置清单的第一层可挂载视图槽位必须声明隔离 HTML Entry（内置可信清单复用 Manifest.Validate 可省略 Entry）。
	if err := validateExternalUISlots(m.UISlots); err != nil {
		return Manifest{}, NewError(CodeInvalidManifest, err.Error())
	}
	return m, nil
}
