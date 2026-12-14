// browser_types.go 定义内置浏览器的页面句柄抽象、元素检视格式化、视口/快照/动作/锁态模型、
// 动作标签脱敏描述与登录墙/验证墙检测 DetectWall。
package web

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// BrowserPageHandle 是内置浏览器底层真实 WebView 或无头测试 Fake 页面的最小抽象接口。
type BrowserPageHandle interface {
	Load(ctx context.Context, target ResolvedTarget) error
	URL() string
	Title() string
	IsLoading() bool
	CanGoBack() bool
	CanGoForward() bool
	SetAgentMode(agentActive bool)
	ReadSnapshot(ctx context.Context, req PageReadRequest) (PageSnapshot, error)
	Act(ctx context.Context, req ActRequest) (ActOutcome, error)
	SetViewport(ctx context.Context, vp ViewportSpec) error
	Screenshot(ctx context.Context) (ScreenshotResult, error)
	Close()
}

// AgentLockSyncPage 是可选页面锁态同步接口，由真实 WebView 句柄实现以驱动虚拟光标与防误触遮罩。
type AgentLockSyncPage interface {
	SyncAgentLock(state AgentLockState)
}

// InspectCapture 表示元素检视模式捕获到的页面元素结构化信息。
type InspectCapture struct {
	URL       string            `json:"url"`
	Title     string            `json:"title"`
	Selector  string            `json:"selector"`
	Tag       string            `json:"tag"`
	Text      string            `json:"text"`
	OuterHTML string            `json:"outerHTML"`
	Styles    map[string]string `json:"styles"`
}

// FormatInspectPrompt 将元素检视捕获结果格式化为紧凑 Markdown 上下文块。
func FormatInspectPrompt(cap *InspectCapture) string {
	if cap == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("请参考我在内置浏览器中选中的页面元素：\n")
	if cap.URL != "" {
		fmt.Fprintf(&b, "- 页面地址：%s\n", cap.URL)
	}
	if cap.Selector != "" {
		fmt.Fprintf(&b, "- CSS 选择器：`%s`\n", cap.Selector)
	}
	if len(cap.Styles) > 0 {
		var pairs []string
		for _, k := range slices.Sorted(maps.Keys(cap.Styles)) {
			if v := strings.TrimSpace(cap.Styles[k]); v != "" {
				pairs = append(pairs, fmt.Sprintf("%s: %s", k, v))
			}
		}
		if len(pairs) > 0 {
			fmt.Fprintf(&b, "- 计算样式：`%s`\n", strings.Join(pairs, "; "))
		}
	}
	if html := strings.TrimSpace(cap.OuterHTML); html != "" {
		fmt.Fprintf(&b, "\n```html\n%s\n```\n", html)
	}
	return b.String()
}

// ViewportPreset 定义内置浏览器支持的视口预设名称。
type ViewportPreset string

const (
	ViewportResponsive ViewportPreset = "responsive"
	ViewportDesktop    ViewportPreset = "desktop"
	ViewportTablet     ViewportPreset = "tablet"
	ViewportMobile     ViewportPreset = "mobile"
	ViewportCustom     ViewportPreset = "custom"

	MinCustomViewportWidth  = 320
	MaxCustomViewportWidth  = 3840
	MinCustomViewportHeight = 240
	MaxCustomViewportHeight = 2160

	// LockPhaseActing 表示 Agent 正在网页上执行实时交互动作。
	LockPhaseActing = "acting"
	// LockPhaseThinking 表示浏览器处于锁定态且 Agent 正在推理下一步。
	LockPhaseThinking = "thinking"
)

// ViewportSpec 描述单个标签页的缩放与视口配置。
type ViewportSpec struct {
	Preset ViewportPreset `json:"preset,omitempty"`
	Width  int            `json:"width,omitempty"`
	Height int            `json:"height,omitempty"`
	Zoom   float64        `json:"zoom,omitempty"`
}

// NormalizeViewport 归一化视口预设与缩放倍率（缩放 0.25..3.0，自定义宽高 320..3840 × 240..2160）。
func NormalizeViewport(v ViewportSpec) ViewportSpec {
	out := v
	preset := strings.ToLower(strings.TrimSpace(string(out.Preset)))
	if preset == "" && (out.Width > 0 || out.Height > 0) {
		preset = string(ViewportCustom)
	}
	switch preset {
	case string(ViewportDesktop):
		out.Preset = ViewportDesktop
		if out.Width <= 0 {
			out.Width = 1280
		}
		if out.Height <= 0 {
			out.Height = 800
		}
	case string(ViewportTablet):
		out.Preset = ViewportTablet
		if out.Width <= 0 {
			out.Width = 768
		}
		if out.Height <= 0 {
			out.Height = 1024
		}
	case string(ViewportMobile):
		out.Preset = ViewportMobile
		if out.Width <= 0 {
			out.Width = 390
		}
		if out.Height <= 0 {
			out.Height = 844
		}
	case string(ViewportCustom):
		out.Preset = ViewportCustom
		if out.Width <= 0 {
			out.Width = 1280
		}
		if out.Height <= 0 {
			out.Height = 800
		}
		out.Width = min(max(out.Width, MinCustomViewportWidth), MaxCustomViewportWidth)
		out.Height = min(max(out.Height, MinCustomViewportHeight), MaxCustomViewportHeight)
	default:
		out.Preset = ViewportResponsive
		out.Width = 0
		out.Height = 0
	}
	if out.Zoom <= 0 {
		out.Zoom = 1.0
	} else if out.Zoom < 0.25 {
		out.Zoom = 0.25
	} else if out.Zoom > 3.0 {
		out.Zoom = 3.0
	}
	return out
}

// InteractiveElement 描述页面上可被 Agent 交互的单个 DOM 元素摘要。
type InteractiveElement struct {
	Index    int    `json:"index"`
	Ref      string `json:"ref,omitempty"`
	Tag      string `json:"tag"`
	Role     string `json:"role,omitempty"`
	Type     string `json:"type,omitempty"`
	Text     string `json:"text,omitempty"`
	Selector string `json:"selector"`
	Href     string `json:"href,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// PopupLoginResult 记录登录真弹窗关闭后自动回写、刷新来源页并重新校验登录/验证墙的结果。
type PopupLoginResult struct {
	PopupURL    string    `json:"popupUrl,omitempty"`
	OpenerURL   string    `json:"openerUrl,omitempty"`
	OpenerTitle string    `json:"openerTitle,omitempty"`
	Wall        WallKind  `json:"wall,omitempty"`
	WallCleared bool      `json:"wallCleared"`
	CompletedAt time.Time `json:"completedAt,omitempty"`
}

// PageReadRequest 指定正文与元素读取范围。
type PageReadRequest struct {
	Selector string
	Offset   int
	MaxChars int
}

// DialogRecord 记录 Agent 操作期间被自动拦截的页面 alert/confirm/prompt 弹窗。
type DialogRecord struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// MergeDialogs 合并动作阶段与后续读页阶段收集到的弹窗日志。
func MergeDialogs(a, b []DialogRecord) []DialogRecord {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := make([]DialogRecord, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	return out
}

// PageSnapshot 是页面正文、可操作元素与登录/验证墙信号的快照。
type PageSnapshot struct {
	URL              string               `json:"url"`
	Title            string               `json:"title"`
	Text             string               `json:"text"`
	TotalChars       int                  `json:"totalChars"`
	Offset           int                  `json:"offset"`
	NextOffset       int                  `json:"nextOffset,omitempty"`
	FallbackFullPage bool                 `json:"fallbackFullPage,omitempty"`
	Elements         []InteractiveElement `json:"elements,omitempty"`
	Dialogs          []DialogRecord       `json:"dialogs,omitempty"`
	WallSignals      WallSignals          `json:"-"`
}

// ActRequest 描述 browser_act 的单次交互参数（与 preload.js 桥接契约一致）。
type ActRequest struct {
	Action     string `json:"action"`
	Ref        string `json:"ref,omitempty"`
	Selector   string `json:"selector,omitempty"`
	Text       string `json:"text,omitempty"`
	X          int    `json:"x,omitempty"`
	Y          int    `json:"y,omitempty"`
	ToX        int    `json:"toX,omitempty"`
	ToY        int    `json:"toY,omitempty"`
	ToRef      string `json:"toRef,omitempty"`
	ToSelector string `json:"toSelector,omitempty"`
	DX         int    `json:"dx,omitempty"`
	DY         int    `json:"dy,omitempty"`
	Key        string `json:"key,omitempty"`
	Script     string `json:"script,omitempty"`
	WaitMs     int    `json:"waitMs,omitempty"`
	TimeoutMs  int    `json:"timeoutMs,omitempty"`
	State      string `json:"state,omitempty"`
	Label      string `json:"label,omitempty"`
}

// ActOutcome 描述一次交互动作的执行回执。
type ActOutcome struct {
	OK               bool           `json:"ok"`
	Message          string         `json:"message,omitempty"`
	Value            any            `json:"value,omitempty"`
	TargetText       string         `json:"targetText,omitempty"`
	Occluded         bool           `json:"occluded,omitempty"`
	OccludedBy       string         `json:"occludedBy,omitempty"`
	OccludedSelector string         `json:"occludedSelector,omitempty"`
	MayNavigate      bool           `json:"mayNavigate,omitempty"`
	Dialogs          []DialogRecord `json:"dialogs,omitempty"`
}

// AgentLockState 描述单个会话内置浏览器的 Agent 独占操作锁定状态。
type AgentLockState struct {
	Locked      bool      `json:"locked"`
	Phase       string    `json:"phase,omitempty"`
	TabID       string    `json:"tabId,omitempty"`
	ActionLabel string    `json:"actionLabel,omitempty"`
	StepIndex   int       `json:"stepIndex,omitempty"`
	StepTotal   int       `json:"stepTotal,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt,omitempty"`
}

// ScreenshotResult 描述一次页面截图的 PNG 字节与尺寸。
type ScreenshotResult struct {
	PNG    []byte
	Width  int
	Height int
	URL    string
	Title  string
}

// TabInfo 是对外暴露的只读标签页元信息快照。
type TabInfo struct {
	ID             string            `json:"id"`
	SessionID      string            `json:"sessionId"`
	URL            string            `json:"url"`
	Title          string            `json:"title"`
	LocalPath      string            `json:"localPath,omitempty"`
	ActiveForUser  bool              `json:"activeForUser"`
	ActiveForBot   bool              `json:"activeForAgent"`
	Loaded         bool              `json:"loaded"`
	Loading        bool              `json:"loading"`
	Creating       bool              `json:"creating,omitempty"`
	Viewport       ViewportSpec      `json:"viewport"`
	LastPopupLogin *PopupLoginResult `json:"lastPopupLogin,omitempty"`
}

// PreparedOpenTab 保存 PrepareOpenTab 同步预留的标签页槽位状态，供后台协程完成建页。
type PreparedOpenTab struct {
	Info            TabInfo
	sessionID       string
	tabID           string
	target          ResolvedTarget
	fromAgent       bool
	hadHandle       bool
	createdNewTab   bool
	prevUserActive  string
	prevAgentActive string
	toEvict         []BrowserPageHandle
}

// IsSensitiveBrowserTarget 判断当前输入是否为密码/OTP 等敏感凭据字段。
func IsSensitiveBrowserTarget(selector, label string) bool {
	joined := strings.ToLower(strings.TrimSpace(selector) + " " + strings.TrimSpace(label))
	for _, kw := range []string{"password", "passwd", "pwd", "passcode", "secret", "token", "otp", "验证码", "密码"} {
		if strings.Contains(joined, kw) {
			return true
		}
	}
	return false
}

// DescribeActLabel 将单步浏览器动作转换为供虚拟光标与锁定提示展示的简洁中文短语。
func DescribeActLabel(req ActRequest) string {
	act := strings.ToLower(strings.TrimSpace(req.Action))
	target := strings.TrimSpace(req.Label)
	if target == "" {
		sel := firstNonEmptyString(req.Selector, req.Ref)
		if idx := strings.LastIndex(sel, ">"); idx >= 0 && idx+1 < len(sel) {
			sel = strings.TrimSpace(sel[idx+1:])
		}
		target = trimRunes(sel, 24)
	}
	switch act {
	case "click":
		return labelOrFallback("点击「%s」", target, "点击页面元素")
	case "type":
		if IsSensitiveBrowserTarget(req.Selector, req.Label) {
			return "输入敏感内容"
		}
		return labelOrFallback("填写「%s」", target, "输入文本")
	case "hover":
		return labelOrFallback("悬停「%s」", target, "悬停元素")
	case "move":
		return labelOrFallback("移动到「%s」", target, "移动虚拟光标")
	case "drag":
		return labelOrFallback("拖拽「%s」", target, "拖拽页面元素")
	case "scroll":
		if req.DY < 0 {
			return "向上滚动页面"
		}
		return "向下滚动页面"
	case "press":
		return labelOrFallback("按下 %s", strings.TrimSpace(req.Key), "按键操作")
	case "wait_for":
		if target != "" {
			return fmt.Sprintf("等待「%s」就绪", target)
		}
		return labelOrFallback("等待「%s」出现", trimRunes(req.Text, 16), "等待页面就绪")
	case "wait":
		return "短暂等待页面响应"
	case "back":
		return "返回上一页"
	case "forward":
		return "前进下一页"
	case "reload":
		return "刷新当前页面"
	case "eval":
		return "执行页面脚本"
	case "read":
		return "读取页面内容"
	default:
		return "操作浏览器"
	}
}

func labelOrFallback(format, target, fallback string) string {
	if target != "" {
		return fmt.Sprintf(format, target)
	}
	return fallback
}

func trimRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}

// WallKind 标识页面当前阻断自动化的墙类型。
type WallKind string

const (
	WallNone         WallKind = ""
	WallSignIn       WallKind = "sign-in"
	WallVerification WallKind = "verification"
)

// WallInputSignal 描述页面采集到的单个表单输入特征。
type WallInputSignal struct {
	Type         string `json:"type"`
	Name         string `json:"name,omitempty"`
	ID           string `json:"id,omitempty"`
	Autocomplete string `json:"autocomplete,omitempty"`
	InputMode    string `json:"inputMode,omitempty"`
	Placeholder  string `json:"placeholder,omitempty"`
	AriaLabel    string `json:"ariaLabel,omitempty"`
	Visible      bool   `json:"visible"`
	InSameOrigin bool   `json:"inSameOrigin,omitempty"`
}

// WallWidgetSignal 描述页面采集到的单个验证组件/iframe 特征。
type WallWidgetSignal struct {
	Tag       string `json:"tag,omitempty"`
	Src       string `json:"src,omitempty"`
	ID        string `json:"id,omitempty"`
	ClassName string `json:"className,omitempty"`
	Title     string `json:"title,omitempty"`
	Text      string `json:"text,omitempty"`
	Visible   bool   `json:"visible"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
}

// WallSignals 汇总来自主文档与同源 iframe 的墙检测快照。
type WallSignals struct {
	URL     string             `json:"url,omitempty"`
	Title   string             `json:"title,omitempty"`
	Inputs  []WallInputSignal  `json:"inputs,omitempty"`
	Widgets []WallWidgetSignal `json:"widgets,omitempty"`
}

// WallResult 是登录墙/验证墙检测的结构化结果。
type WallResult struct {
	Wall     WallKind `json:"wall,omitempty"`
	Provider string   `json:"wallProvider,omitempty"`
	Reason   string   `json:"wallReason,omitempty"`
	Hint     string   `json:"wallHint,omitempty"`
}

// DetectWall 根据页面信号判定是否命中验证墙或登录墙（验证墙优先于登录墙）。
func DetectWall(sig WallSignals) WallResult {
	if provider, reason, ok := detectVerificationWall(sig.Widgets); ok {
		return WallResult{
			Wall: WallVerification, Provider: provider, Reason: reason,
			Hint: fmt.Sprintf("Detected %s verification challenge. Ask the user to complete verification in the built-in browser tab.", provider),
		}
	}
	if reason, ok := detectSignInWall(sig.Inputs); ok {
		return WallResult{
			Wall: WallSignIn, Reason: reason,
			Hint: "Detected sign-in / OTP wall. Ask the user to sign in inside the built-in browser tab.",
		}
	}
	return WallResult{}
}

func detectSignInWall(inputs []WallInputSignal) (string, bool) {
	for _, in := range inputs {
		if !in.Visible {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(in.Type))
		if typ == "password" {
			if in.InSameOrigin {
				return "visible password input in same-origin iframe", true
			}
			return "visible password input", true
		}
		if isOTPInput(in) {
			if in.InSameOrigin {
				return "visible OTP/verification-code input in same-origin iframe", true
			}
			return "visible OTP/verification-code input", true
		}
	}
	return "", false
}

func isOTPInput(in WallInputSignal) bool {
	if strings.EqualFold(strings.TrimSpace(in.Autocomplete), "one-time-code") {
		return true
	}
	typ := strings.ToLower(strings.TrimSpace(in.Type))
	if typ != "" && typ != "text" && typ != "tel" && typ != "number" {
		return false
	}
	joined := strings.ToLower(strings.Join([]string{in.Name, in.ID, in.Placeholder, in.AriaLabel}, " "))
	for _, kw := range []string{
		"otp", "totp", "2fa", "mfa", "passcode", "one-time",
		"verification code", "verify code", "sms code", "验证码", "动态码", "校验码",
	} {
		if strings.Contains(joined, kw) {
			return true
		}
	}
	return false
}

func detectVerificationWall(widgets []WallWidgetSignal) (string, string, bool) {
	for _, w := range widgets {
		if !w.Visible || (w.Width > 0 && w.Height > 0 && (w.Width < 12 || w.Height < 12)) {
			continue
		}
		if isRecaptchaV3BadgeOrHidden(w) {
			continue
		}
		if prov, matched := matchVerificationProvider(w); matched {
			return prov, fmt.Sprintf("visible %s verification widget", prov), true
		}
	}
	return "", "", false
}

func isRecaptchaV3BadgeOrHidden(w WallWidgetSignal) bool {
	cls, src, id := strings.ToLower(w.ClassName), strings.ToLower(w.Src), strings.ToLower(w.ID)
	if strings.Contains(cls, "grecaptcha-badge") || strings.Contains(id, "grecaptcha-badge") {
		return true
	}
	if strings.Contains(src, "recaptcha") && !strings.Contains(src, "/bframe") && strings.Contains(src, "size=invisible") {
		return true
	}
	return strings.Contains(cls, "cf-turnstile-hidden") || strings.Contains(cls, "hcaptcha-hidden")
}

func matchVerificationProvider(w WallWidgetSignal) (string, bool) {
	src, cls, id := strings.ToLower(w.Src), strings.ToLower(w.ClassName), strings.ToLower(w.ID)
	title, text := strings.ToLower(w.Title), strings.ToLower(w.Text)
	all := src + " " + cls + " " + id + " " + title + " " + text
	switch {
	case strings.Contains(src, "google.com/recaptcha") || strings.Contains(src, "recaptcha.net/recaptcha") ||
		strings.Contains(cls, "g-recaptcha") || strings.Contains(title, "recaptcha"):
		return "reCAPTCHA", true
	case strings.Contains(src, "hcaptcha.com") || strings.Contains(cls, "h-captcha") || strings.Contains(title, "hcaptcha"):
		return "hCaptcha", true
	case strings.Contains(src, "challenges.cloudflare.com") || strings.Contains(cls, "cf-turnstile") ||
		strings.Contains(id, "cf-turnstile") || strings.Contains(title, "cloudflare security challenge"):
		return "Cloudflare Turnstile", true
	case strings.Contains(all, "geetest") || strings.Contains(cls, "gt_holder") || strings.Contains(cls, "geetest_"):
		return "Geetest", true
	case strings.Contains(src, "alicdn.com/sd/ncpc") || (strings.Contains(src, "aliyun") && strings.Contains(all, "captcha")) ||
		strings.Contains(cls, "nc-container") || strings.Contains(id, "aliyun-captcha") || strings.Contains(id, "nc_1_wrapper"):
		return "Aliyun Captcha", true
	case strings.Contains(src, "tcaptcha.qq.com") || strings.Contains(src, "captcha.gtimg.com") ||
		strings.Contains(id, "tcaptcha") || strings.Contains(cls, "tcaptcha"):
		return "Tencent TCaptcha", true
	default:
		return "", false
	}
}
