// wall.go 提供纯 Go 登录墙/验证墙检测 DetectWall（验证墙优先于登录墙）及云元数据/WHATWG IPv4 SSRF 判定。
package browserdata

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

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

// IsCloudMetadataHost 判断主机名或 IP（含 WHATWG IPv4 编码）是否命中云元数据/高危 SSRF 黑名单。
func IsCloudMetadataHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]"))), ".")
	if h == "" {
		return false
	}
	switch h {
	case "metadata", "metadata.google.internal", "metadata.goog",
		"instance-data", "instance-data.ec2.internal",
		"metadata.azure.internal", "metadata.tencentyun.com", "metadata.aliyun.internal":
		return true
	}
	if strings.HasSuffix(h, ".metadata.internal") || strings.HasSuffix(h, ".metadata.google.internal") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return isCloudMetadataAddr(addr)
	}
	if addr, ok := parseWHATWGIPv4(h); ok {
		return isCloudMetadataAddr(addr)
	}
	return false
}

func parseWHATWGIPv4(host string) (netip.Addr, bool) {
	parts := strings.Split(host, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	nums := make([]uint64, len(parts))
	for i, part := range parts {
		n, ok := parseWHATWGIPv4Number(part)
		if !ok {
			return netip.Addr{}, false
		}
		nums[i] = n
	}
	lastIdx := len(nums) - 1
	for i := 0; i < lastIdx; i++ {
		if nums[i] > 255 {
			return netip.Addr{}, false
		}
	}
	if nums[lastIdx] >= uint64(1)<<(8*uint(5-len(nums))) {
		return netip.Addr{}, false
	}
	var ip uint32
	for i := 0; i < lastIdx; i++ {
		ip += uint32(nums[i]) << (8 * uint(3-i))
	}
	ip += uint32(nums[lastIdx])
	return netip.AddrFrom4([4]byte{byte(ip >> 24), byte(ip >> 16), byte(ip >> 8), byte(ip)}), true
}

func parseWHATWGIPv4Number(part string) (uint64, bool) {
	if part == "" {
		return 0, false
	}
	base, digits := 10, part
	if strings.HasPrefix(part, "0x") {
		base, digits = 16, part[2:]
		if digits == "" {
			return 0, true
		}
	} else if len(part) > 1 && part[0] == '0' {
		base, digits = 8, part[1:]
	}
	v, err := strconv.ParseUint(digits, base, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func isCloudMetadataAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
		return true
	}
	if addr.Is4() {
		b := addr.As4()
		if (b[0] == 100 && b[1] == 100 && b[2] == 100 && b[3] == 200) ||
			(b[0] == 192 && b[1] == 0 && b[2] == 0 && b[3] == 192) {
			return true
		}
	}
	return addr.String() == "fd00:ec2::254"
}
