// sections.go 实现 Plume v2.2 插件清单产物、前端资源、服务、工具、命令、自定义资源与 UI 槽位的纯函数语义校验。
package manifestcheck

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ValidateSectionCounts 校验清单各顶层声明数组的静态条数上限。
func ValidateSectionCounts(uiAssets, provides, events, interceptors, commands, resources, engines, caps, uiSlots int) error {
	if uiAssets > MaxUIAssetsPerManifest || provides > MaxServicesPerManifest ||
		events > MaxEventsPerManifest || interceptors > MaxInterceptorsPerManifest ||
		commands > MaxCommandsPerManifest || resources > MaxResourcesPerManifest ||
		engines > MaxEnginesPerManifest || caps > MaxCapabilitiesPerManifest ||
		uiSlots > MaxUISlotsPerManifest {
		return fmt.Errorf("manifest section exceeds maximum items")
	}
	return nil
}

// ValidateActivationAndScopes 校验激活策略、理由文案与代管观察/管理范围枚举。
func ValidateActivationAndScopes(mode, reason, observe, manage string) error {
	if (mode != "" && mode != "onDemand" && mode != "onStartup") ||
		(reason != "" && !IsValidDisplayText(reason, 1, 256)) ||
		(observe != "" && observe != "all" && observe != "owned") ||
		(manage != "" && manage != "sessions") {
		return fmt.Errorf("invalid activation, observe, or manage field")
	}
	return nil
}

// ValidateNodeArtifact 校验 node 轨道的单一 any 产物路径、摘要与体积上限。
func ValidateNodeArtifact(path, sha256 string, size int64) error {
	if !IsSafeRelativePath(path) || !strings.HasPrefix(path, "dist/") || !strings.HasSuffix(path, ".mjs") {
		return fmt.Errorf("node artifact path must be a safe relative .mjs file under dist/")
	}
	if !IsLowerHex(sha256, 64) {
		return fmt.Errorf("node artifact sha256 must be 64 lowercase hex chars")
	}
	if size < 0 || size > MaxNodeBundleBytes {
		return fmt.Errorf("node artifact size out of 0..32 MiB range")
	}
	return nil
}

// ValidateNativeArtifact 校验 native-bin 轨道的单平台目标、规范路径、摘要与体积上限。
func ValidateNativeArtifact(target, path, sha256 string, size int64) error {
	if !IsSupportedTarget(target) {
		return fmt.Errorf("unsupported artifact target %q", target)
	}
	if expected := ExpectedArtifactPath(target); !IsSafeRelativePath(path) || path != expected {
		return fmt.Errorf("artifact %q path must be %q", target, expected)
	}
	if !IsLowerHex(sha256, 64) {
		return fmt.Errorf("artifact %q sha256 must be 64 lowercase hex chars", target)
	}
	if size < 0 || size > MaxBinaryBytes {
		return fmt.Errorf("artifact %q size out of 0..256 MiB range", target)
	}
	return nil
}

// CheckUIAsset 校验单条前端静态资源路径、去重、摘要及累计 32 MiB 总量上限。
func CheckUIAsset(idx int, path, sha256 string, size int64, seen map[string]struct{}, total *int64) error {
	if !IsSafeRelativePath(path) || !strings.HasPrefix(path, "ui/") {
		return fmt.Errorf("uiAssets[%d] path must be a safe relative path under ui/", idx)
	}
	if _, dup := seen[path]; dup {
		return fmt.Errorf("duplicate uiAsset path %q", path)
	}
	seen[path] = struct{}{}
	if !IsLowerHex(sha256, 64) {
		return fmt.Errorf("uiAsset %q sha256 must be 64 lowercase hex chars", path)
	}
	if size < 0 || size > MaxUIAssetsTotalBytes || *total+size > MaxUIAssetsTotalBytes {
		return fmt.Errorf("uiAssets total size exceeds 32 MiB limit")
	}
	*total += size
	return nil
}

// ValidateInjectServices 校验 inject 服务依赖数组格式、上限与去重，返回依赖集合供 provides 互检。
func ValidateInjectServices(inject []string) (map[string]struct{}, error) {
	if len(inject) > MaxInjectPerManifest {
		return nil, fmt.Errorf("inject exceeds %d items", MaxInjectPerManifest)
	}
	injSet := make(map[string]struct{}, len(inject))
	for _, name := range inject {
		if !IsValidServiceName(name) {
			return nil, fmt.Errorf("invalid inject service name %q", name)
		}
		if _, dup := injSet[name]; dup {
			return nil, fmt.Errorf("duplicate inject service %q", name)
		}
		injSet[name] = struct{}{}
	}
	return injSet, nil
}

// CheckProvidedService 校验单条跨插件服务声明，拒绝自循环提供/注入与非法版本描述。
func CheckProvidedService(name, version, description string, injSet, provSet map[string]struct{}) error {
	if !IsValidServiceName(name) {
		return fmt.Errorf("invalid provides service name %q", name)
	}
	if _, dup := provSet[name]; dup {
		return fmt.Errorf("duplicate provides service %q", name)
	}
	if _, self := injSet[name]; self {
		return fmt.Errorf("plugin must not both provide and inject %q", name)
	}
	provSet[name] = struct{}{}
	if version != "" && !IsValidSemverRelease(version) {
		return fmt.Errorf("service %q has invalid semver version", name)
	}
	if description != "" && !IsValidDisplayText(description, 1, 256) {
		return fmt.Errorf("service %q has invalid description", name)
	}
	return nil
}

// CheckTool 校验单个工具声明的名称、别名去重、展示文本、JSON Schema 与超时边界。
func CheckTool(idx int, name, title, description, kind, category string, aliases []string, inputSchema json.RawMessage, timeoutMs int, seen map[string]struct{}) error {
	if !IsValidLocalName(name) {
		return fmt.Errorf("tools[%d] has invalid local name", idx)
	}
	if _, dup := seen[name]; dup {
		return fmt.Errorf("duplicate tool name or alias %q", name)
	}
	seen[name] = struct{}{}
	if (title != "" && !IsValidDisplayText(title, 1, 80)) || !IsValidDisplayText(description, 1, 512) {
		return fmt.Errorf("tool %q title or description invalid", name)
	}
	if (kind != "" && !IsValidTagName(kind)) || (category != "" && !IsValidDisplayText(category, 1, 64)) {
		return fmt.Errorf("tool %q kind or category invalid", name)
	}
	if len(aliases) > 8 {
		return fmt.Errorf("tool %q aliases exceeds 8 items", name)
	}
	for _, alias := range aliases {
		if !IsValidLocalName(alias) {
			return fmt.Errorf("tool %q has invalid alias %q", name, alias)
		}
		if _, dup := seen[alias]; dup {
			return fmt.Errorf("duplicate tool name or alias %q", alias)
		}
		seen[alias] = struct{}{}
	}
	if err := ValidateJSONSchema(inputSchema); err != nil {
		return fmt.Errorf("tool %q inputSchema: %w", name, err)
	}
	if timeoutMs != 0 && (timeoutMs < MinToolTimeoutMs || timeoutMs > MaxTimeoutMs) {
		return fmt.Errorf("tool %q timeoutMs out of range", name)
	}
	return nil
}

// CheckCommand 校验单条斜杠/美元命令声明及前缀去重。
func CheckCommand(name, prefix, title, description, usage string, seen map[string]struct{}) error {
	if !IsValidTagName(name) || (prefix != "" && prefix != "/" && prefix != "$") {
		return fmt.Errorf("invalid command %q", name)
	}
	effPrefix := prefix
	if effPrefix == "" {
		effPrefix = "/"
	}
	key := effPrefix + name
	if _, dup := seen[key]; dup {
		return fmt.Errorf("duplicate command %q", key)
	}
	seen[key] = struct{}{}
	if !IsValidDisplayText(description, 1, 256) ||
		(title != "" && !IsValidDisplayText(title, 1, 80)) ||
		(usage != "" && !IsValidDisplayText(usage, 1, 128)) {
		return fmt.Errorf("command %q text field invalid", name)
	}
	return nil
}

// CheckResourceScheme 校验单条只读自定义资源 scheme 声明与去重。
func CheckResourceScheme(scheme, description string, seen map[string]struct{}) error {
	if !IsValidCustomScheme(scheme) {
		return fmt.Errorf("invalid or reserved resource scheme %q", scheme)
	}
	if _, dup := seen[scheme]; dup {
		return fmt.Errorf("duplicate resource scheme %q", scheme)
	}
	seen[scheme] = struct{}{}
	if description != "" && !IsValidDisplayText(description, 1, 256) {
		return fmt.Errorf("resource %q description invalid", scheme)
	}
	return nil
}

// CheckUISlot 校验单个 UI 槽位的基础元数据、HTML 入口白名单、匹配器、扩展 JSON 对象与导航归属。
func CheckUISlot(
	kind string,
	validKind bool,
	id, title, icon, entry string,
	extensions, languages, tools []string,
	order int,
	navPlacement, defaultNavSlot, settingsNavGroup string,
	toolLine, skin, replyTransform json.RawMessage,
	uiAssets, seen map[string]struct{},
) error {
	if !validKind || !IsValidTagName(id) {
		return fmt.Errorf("invalid uiSlot kind %q or id %q", kind, id)
	}
	if _, dup := seen[id]; dup {
		return fmt.Errorf("duplicate uiSlot id %q", id)
	}
	seen[id] = struct{}{}
	if (title != "" && !IsValidDisplayText(title, 1, 80)) || (icon != "" && !IsValidDisplayText(icon, 1, 64)) {
		return fmt.Errorf("uiSlot %q title or icon invalid", id)
	}
	if entry != "" {
		if !IsSafeRelativePath(entry) || !strings.HasPrefix(entry, "ui/") || !strings.HasSuffix(entry, ".html") {
			return fmt.Errorf("uiSlot %q entry must be a safe .html path under ui/", id)
		}
		if _, ok := uiAssets[entry]; !ok {
			return fmt.Errorf("uiSlot %q entry %q must be declared in uiAssets", id, entry)
		}
	}
	if len(extensions) > 32 || len(languages) > 32 || len(tools) > 32 || order < -10000 || order > 10000 {
		return fmt.Errorf("uiSlot %q matcher list or order out of range", id)
	}
	for _, ext := range extensions {
		if !IsValidDisplayText(ext, 1, 16) || strings.ContainsAny(ext, `/\ `) {
			return fmt.Errorf("uiSlot %q has invalid extension %q", id, ext)
		}
	}
	for _, lang := range languages {
		if !IsValidDisplayText(lang, 1, 32) || strings.ContainsAny(lang, `/\ `) {
			return fmt.Errorf("uiSlot %q has invalid language %q", id, lang)
		}
	}
	for _, tool := range tools {
		if !IsValidServiceName(tool) {
			return fmt.Errorf("uiSlot %q has invalid tool ref %q", id, tool)
		}
	}
	for _, it := range []struct {
		want  string
		field string
		raw   json.RawMessage
	}{{"", "toolLine", toolLine}, {"skin", "skin", skin}, {"reply_transform", "replyTransform", replyTransform}} {
		if it.want != "" && kind == it.want && len(it.raw) == 0 {
			return fmt.Errorf("uiSlot %q (%s) requires %s object", id, it.want, it.field)
		}
		if len(it.raw) == 0 {
			continue
		}
		if it.want != "" && kind != it.want {
			return fmt.Errorf("uiSlot %q (%s) must not declare %s", id, kind, it.field)
		}
		if err := ValidateStrictJSONObject(it.raw); err != nil {
			return fmt.Errorf("uiSlot %q %s %w", id, it.field, err)
		}
	}
	return checkUISlotNav(kind, id, navPlacement, defaultNavSlot, settingsNavGroup)
}

func checkUISlotNav(kind, id, navPlacement, defaultNavSlot, settingsNavGroup string) error {
	if settingsNavGroup != "" {
		if kind != "native_settings" && kind != "settings" {
			return fmt.Errorf("uiSlot %q (%s) must not declare settingsNavGroup", id, kind)
		}
		switch settingsNavGroup {
		case "basic", "agent", "vcs", "data", "about":
		default:
			return fmt.Errorf("uiSlot %q has invalid settingsNavGroup %q", id, settingsNavGroup)
		}
	}
	if navPlacement == "" && defaultNavSlot == "" {
		return nil
	}
	if kind != "page" {
		return fmt.Errorf("uiSlot %q (%s) must not declare navPlacement or defaultNavSlot", id, kind)
	}
	if navPlacement != "" && navPlacement != "any" && navPlacement != "top_bar" && navPlacement != "shortcut_list" {
		return fmt.Errorf("uiSlot %q has invalid navPlacement %q", id, navPlacement)
	}
	if defaultNavSlot != "" && defaultNavSlot != "top_bar" && defaultNavSlot != "shortcut_list" {
		return fmt.Errorf("uiSlot %q has invalid defaultNavSlot %q", id, defaultNavSlot)
	}
	if (navPlacement == "top_bar" && defaultNavSlot == "shortcut_list") ||
		(navPlacement == "shortcut_list" && defaultNavSlot == "top_bar") {
		return fmt.Errorf("uiSlot %q navPlacement %q conflicts with defaultNavSlot %q", id, navPlacement, defaultNavSlot)
	}
	return nil
}

// CheckUISlotPageSidebar 校验单个 page_sidebar 槽位对 pageId 的绑定唯一性与非 page_sidebar 禁写约束。
func CheckUISlotPageSidebar(kind, id, pageID, entry string, pages, bound map[string]struct{}) error {
	if kind != "page_sidebar" {
		if pageID != "" {
			return fmt.Errorf("uiSlot %q (%s) must not declare pageId", id, kind)
		}
		return nil
	}
	if !IsValidTagName(pageID) || entry != "" {
		return fmt.Errorf("uiSlot %q (page_sidebar) requires valid pageId and must not declare entry", id)
	}
	if _, ok := pages[pageID]; !ok {
		return fmt.Errorf("uiSlot %q (page_sidebar) references unknown pageId %q", id, pageID)
	}
	if _, dup := bound[pageID]; dup {
		return fmt.Errorf("duplicate page_sidebar bound to pageId %q", pageID)
	}
	bound[pageID] = struct{}{}
	return nil
}

// CheckUISlotSidebarFooter 校验 sidebar_footer_item 槽位对可选 modalSlotId 的合法引用与非底栏槽位禁写约束。
func CheckUISlotSidebarFooter(kind, id, modalSlotID, entry string, modals map[string]struct{}) error {
	if kind != "sidebar_footer_item" {
		if modalSlotID != "" {
			return fmt.Errorf("uiSlot %q (%s) must not declare modalSlotId", id, kind)
		}
		return nil
	}
	if entry != "" {
		return fmt.Errorf("uiSlot %q (sidebar_footer_item) must not declare entry", id)
	}
	if modalSlotID == "" {
		return nil
	}
	if !IsValidTagName(modalSlotID) {
		return fmt.Errorf("uiSlot %q (sidebar_footer_item) has invalid modalSlotId %q", id, modalSlotID)
	}
	if _, ok := modals[modalSlotID]; !ok {
		return fmt.Errorf("uiSlot %q (sidebar_footer_item) references unknown modalSlotId %q", id, modalSlotID)
	}
	return nil
}

// CheckEventHook 校验单条异步事件钩子名合法性与去重。
func CheckEventHook(name string, valid bool, seen map[string]struct{}) error {
	if !valid {
		return fmt.Errorf("unsupported event hook %q", name)
	}
	if _, dup := seen[name]; dup {
		return fmt.Errorf("duplicate event hook %q", name)
	}
	seen[name] = struct{}{}
	return nil
}

// CheckInterceptor 校验单条同步拦截器钩子、阶段、排序范围与去重。
func CheckInterceptor(hook, phase string, validHook, validPhase bool, order int, seen map[string]struct{}) error {
	if !validHook || !validPhase {
		return fmt.Errorf("invalid interceptor hook %q or phase %q", hook, phase)
	}
	if order < -10000 || order > 10000 {
		return fmt.Errorf("interceptor %q order out of range", hook)
	}
	if _, dup := seen[hook]; dup {
		return fmt.Errorf("duplicate interceptor hook %q", hook)
	}
	seen[hook] = struct{}{}
	return nil
}
