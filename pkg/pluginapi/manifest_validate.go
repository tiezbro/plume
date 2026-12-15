// Plume v2.2 插件清单校验薄壳，将全部纯函数结构与语义规则委托至 pkg/internal/manifestcheck。
package pluginapi

import (
	"fmt"

	"github.com/wJiaaa/plume/pkg/internal/manifestcheck"
)

// Validate 校验外部插件清单的全部结构与语义规则（禁止占用 plume.* 命名空间，强制产物与 v2.2 契约校验）。
func (m Manifest) Validate() error {
	if err := m.validateInner(); err != nil {
		return NewError(CodeInvalidManifest, err.Error())
	}
	return nil
}

func (m Manifest) validateInner() error {
	v := manifestcheck.NewValidator()
	v.Header(m.ManifestVersion, m.ID, m.Version, m.DisplayName, m.Description, m.API.Major, m.API.MinMinor, m.API.MaxMinor)
	v.Check(validateManifestArtifacts(m.Runtime, m.Artifacts))
	if m.Execution != "" && !ValidExecutionMode(m.Execution) {
		v.Check(fmt.Errorf("unsupported execution mode %q", m.Execution))
	}
	v.SectionCounts(len(m.UIAssets), len(m.Provides), len(m.Events), len(m.Interceptors), len(m.Commands), len(m.Resources), len(m.Engines), len(m.Capabilities), len(m.UISlots))
	v.ActivationAndScopes(string(m.Activation.Mode), m.Activation.Reason, string(m.Observe), string(m.Manage))
	for i, a := range m.UIAssets {
		v.UIAsset(i, a.Path, a.SHA256, a.Size)
	}
	v.Inject(m.Inject)
	for _, s := range m.Provides {
		v.ProvidedService(s.Name, s.Version, s.Description)
	}
	for _, ev := range m.Events {
		v.EventHook(string(ev), ValidEventHook(ev))
	}
	for _, ic := range m.Interceptors {
		v.Interceptor(string(ic.Hook), string(ic.Phase), ValidInterceptorHook(ic.Hook), ValidInterceptorPhase(ic.Phase), ic.Order)
	}
	v.Check(validateManifestTools(m.Tools))
	for _, c := range m.Commands {
		v.Command(c.Name, c.Prefix, c.Title, c.Description, c.Usage)
	}
	for _, r := range m.Resources {
		v.ResourceScheme(r.Scheme, r.Description)
	}
	for _, eng := range m.Engines {
		v.Engine(eng.ID, eng.DisplayName, eng.Description, eng.Icon, string(eng.ModelMode), eng.Capabilities.ApprovalGranularity, eng.NativeTools)
	}
	for _, cg := range m.Capabilities {
		v.CapabilityGrant(string(cg.Name), ValidCapability(cg.Name), cg.Scope, cg.Reason, cg.Domains, cg.Binaries, cg.SearchHints != nil, len(cg.SearchHints))
		for _, h := range cg.SearchHints {
			v.SearchHint(string(h.Root), h.Subpath, h.Glob, h.OS)
		}
	}
	for _, s := range m.UISlots {
		v.UISlot(
			string(s.Kind), ValidUISlotKind(s.Kind),
			s.ID, s.Title, s.Icon, s.Entry,
			s.Extensions, s.Languages, s.Tools,
			s.Order,
			string(s.NavPlacement), string(s.DefaultNavSlot), string(s.SettingsNavGroup),
			s.ToolLine, s.Skin, s.ReplyTransform,
		)
		v.Check(validateUISlotPresentation(s))
	}
	for _, s := range m.UISlots {
		v.UISlotPageSidebar(string(s.Kind), s.ID, s.PageID, s.Entry)
	}
	if m.Limits != nil {
		v.Limits(m.Limits.MaxToolConcurrency, m.Limits.MaxMemoryMB)
	}
	return v.Err()
}

func validateManifestArtifacts(rt RuntimeKind, arts map[string]Artifact) error {
	if !ValidRuntimeKind(rt) {
		return fmt.Errorf("unsupported runtime %q", rt)
	}
	if rt == RuntimeNode {
		art, ok := arts["any"]
		if !ok || len(arts) != 1 {
			return fmt.Errorf("node runtime must declare exactly one \"any\" artifact")
		}
		return manifestcheck.ValidateNodeArtifact(art.Path, art.SHA256, art.Size)
	}
	if len(arts) < 1 || len(arts) > 6 {
		return fmt.Errorf("native-bin artifacts must declare 1..6 platform entries")
	}
	for target, art := range arts {
		if err := manifestcheck.ValidateNativeArtifact(target, art.Path, art.SHA256, art.Size); err != nil {
			return err
		}
	}
	return nil
}

func validateManifestTools(tools []ToolDef) error {
	if len(tools) > MaxToolsPerManifest {
		return fmt.Errorf("tools exceeds %d items", MaxToolsPerManifest)
	}
	seen := make(map[string]struct{}, len(tools))
	for i, td := range tools {
		if err := manifestcheck.CheckTool(i, td.Name, td.Title, td.Description, td.Kind, td.Category, td.Aliases, td.InputSchema, td.TimeoutMs, seen); err != nil {
			return err
		}
	}
	return nil
}
