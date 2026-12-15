// 基于严格 JSON AST 的 Manifest v2 子节点与声明集合解码器。
package pluginapi

import (
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/internal/manifestcheck"
	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

func decodeManifestBody(root *strictjson.Node, m *Manifest) error {
	artNode := root.Get("artifacts")
	if artNode.Kind != strictjson.KindObject {
		return fmt.Errorf("manifest artifacts must be an object")
	}
	m.Artifacts = make(map[string]Artifact, len(artNode.Fields))
	for _, af := range artNode.Fields {
		art, err := decodeArtifactNode(af.Value)
		if err != nil {
			return fmt.Errorf("manifest artifact %q: %w", af.Key, err)
		}
		m.Artifacts[af.Key] = art
	}
	r := strictjson.FieldReader{Node: root}
	m.Execution = ExecutionMode(r.OptStr("execution"))
	m.Observe = StewardObserveScope(r.OptStr("observe"))
	m.Manage = StewardManageScope(r.OptStr("manage"))
	m.Inject = r.OptStrs("inject")
	m.Providers = r.OptBool("providers")
	evs := r.OptStrs("events")
	if r.Err != nil {
		return r.Err
	}
	if root.Get("execution") != nil && m.Execution == "" {
		return fmt.Errorf("manifest execution must not be empty when present")
	}
	if evs != nil {
		m.Events = make([]EventHook, len(evs))
		for i, s := range evs {
			m.Events[i] = EventHook(s)
		}
	}
	var err error
	if m.UIAssets, err = strictjson.DecodeArrayField(root, "uiAssets", decodeAssetDigestNode); err != nil {
		return err
	}
	if n := root.Get("activation"); n != nil {
		if m.Activation, err = decodeActivationNode(n); err != nil {
			return fmt.Errorf("manifest activation: %w", err)
		}
	}
	if m.Provides, err = strictjson.DecodeArrayField(root, "provides", decodeServiceDeclNode); err != nil {
		return err
	}
	if m.Tools, err = strictjson.DecodeArrayField(root, "tools", decodeToolDefNode); err != nil {
		return err
	}
	if m.Interceptors, err = strictjson.DecodeArrayField(root, "interceptors", decodeInterceptorNode); err != nil {
		return err
	}
	if m.Commands, err = strictjson.DecodeArrayField(root, "commands", decodeCommandDeclNode); err != nil {
		return err
	}
	if m.Resources, err = strictjson.DecodeArrayField(root, "resources", decodeResourceSchemeNode); err != nil {
		return err
	}
	if m.Engines, err = strictjson.DecodeArrayField(root, "engines", decodeEngineDeclNode); err != nil {
		return err
	}
	if m.Capabilities, err = strictjson.DecodeArrayField(root, "capabilities", decodeCapabilityGrantNode); err != nil {
		return err
	}
	if m.UISlots, err = strictjson.DecodeArrayField(root, "uiSlots", decodeUISlotNode); err != nil {
		return err
	}
	if n := root.Get("limits"); n != nil {
		if m.Limits, err = decodeLimitsNode(n); err != nil {
			return fmt.Errorf("manifest limits: %w", err)
		}
	}
	return nil
}

func decodeVersionRangeNode(n *strictjson.Node) (VersionRange, error) {
	if err := n.CheckObjectFields([]string{"major", "minMinor", "maxMinor"}, nil); err != nil {
		return VersionRange{}, err
	}
	maj, err := n.Get("major").AsUint16()
	if err != nil {
		return VersionRange{}, fmt.Errorf("major: %w", err)
	}
	minM, err := n.Get("minMinor").AsUint16()
	if err != nil {
		return VersionRange{}, fmt.Errorf("minMinor: %w", err)
	}
	maxM, err := n.Get("maxMinor").AsUint16()
	if err != nil {
		return VersionRange{}, fmt.Errorf("maxMinor: %w", err)
	}
	return VersionRange{Major: maj, MinMinor: minM, MaxMinor: maxM}, nil
}

func decodeVersionNode(n *strictjson.Node) (Version, error) {
	if err := n.CheckObjectFields([]string{"major", "minor"}, nil); err != nil {
		return Version{}, err
	}
	maj, err := n.Get("major").AsUint16()
	if err != nil {
		return Version{}, fmt.Errorf("major: %w", err)
	}
	minV, err := n.Get("minor").AsUint16()
	if err != nil {
		return Version{}, fmt.Errorf("minor: %w", err)
	}
	return Version{Major: maj, Minor: minV}, nil
}

func decodeArtifactNode(n *strictjson.Node) (Artifact, error) {
	if err := n.CheckObjectFields([]string{"path", "sha256"}, []string{"size"}); err != nil {
		return Artifact{}, err
	}
	r := strictjson.FieldReader{Node: n}
	art := Artifact{Path: r.ReqStr("path"), SHA256: r.ReqStr("sha256")}
	if r.Err != nil {
		return Artifact{}, r.Err
	}
	sz, _, err := n.OptInt64("size")
	if err != nil || sz < 0 {
		return Artifact{}, fmt.Errorf("size must be a non-negative integer")
	}
	art.Size = sz
	return art, nil
}

func decodeAssetDigestNode(n *strictjson.Node) (AssetDigest, error) {
	art, err := decodeArtifactNode(n)
	if err != nil {
		return AssetDigest{}, err
	}
	return AssetDigest{Path: art.Path, SHA256: art.SHA256, Size: art.Size}, nil
}

func decodeActivationNode(n *strictjson.Node) (ActivationSpec, error) {
	if err := n.CheckObjectFields(nil, []string{"mode", "reason"}); err != nil {
		return ActivationSpec{}, err
	}
	r := strictjson.FieldReader{Node: n}
	spec := ActivationSpec{Mode: ActivationMode(r.OptStr("mode")), Reason: r.OptStr("reason")}
	return spec, r.Err
}

func decodeServiceDeclNode(n *strictjson.Node) (ServiceDecl, error) {
	if err := n.CheckObjectFields([]string{"name"}, []string{"version", "description"}); err != nil {
		return ServiceDecl{}, err
	}
	r := strictjson.FieldReader{Node: n}
	svc := ServiceDecl{Name: r.ReqStr("name"), Version: r.OptStr("version"), Description: r.OptStr("description")}
	return svc, r.Err
}

func decodeToolDefNode(n *strictjson.Node) (ToolDef, error) {
	req := []string{"name", "description", "inputSchema"}
	opt := []string{"title", "kind", "category", "aliases", "readOnly", "topLevelOnly", "dangerous", "timeoutMs"}
	if err := n.CheckObjectFields(req, opt); err != nil {
		return ToolDef{}, err
	}
	r := strictjson.FieldReader{Node: n}
	td := ToolDef{
		Name:         r.ReqStr("name"),
		Description:  r.ReqStr("description"),
		Title:        r.OptStr("title"),
		Kind:         r.OptStr("kind"),
		Category:     r.OptStr("category"),
		Aliases:      r.OptStrs("aliases"),
		ReadOnly:     r.OptBool("readOnly"),
		TopLevelOnly: r.OptBool("topLevelOnly"),
		Dangerous:    r.OptBool("dangerous"),
		InputSchema:  r.RawMax("inputSchema", true, true, MaxPayloadBytes),
	}
	if r.Err != nil {
		return ToolDef{}, r.Err
	}
	if v, ok, err := n.OptInt64("timeoutMs"); err != nil {
		return ToolDef{}, err
	} else if ok {
		if v < MinToolTimeoutMs || v > MaxTimeoutMs {
			return ToolDef{}, fmt.Errorf("timeoutMs must be integer in %d..%d", MinToolTimeoutMs, MaxTimeoutMs)
		}
		td.TimeoutMs = int(v)
	}
	return td, nil
}

func decodeInterceptorNode(n *strictjson.Node) (InterceptorDecl, error) {
	if err := n.CheckObjectFields([]string{"hook", "phase"}, []string{"order"}); err != nil {
		return InterceptorDecl{}, err
	}
	r := strictjson.FieldReader{Node: n}
	ic := InterceptorDecl{Hook: InterceptorHook(r.ReqStr("hook")), Phase: InterceptorPhase(r.ReqStr("phase"))}
	if r.Err != nil {
		return InterceptorDecl{}, r.Err
	}
	order, _, err := n.OptInt64("order")
	if err != nil || order < -10000 || order > 10000 {
		return InterceptorDecl{}, fmt.Errorf("order must be integer in -10000..10000")
	}
	ic.Order = int(order)
	return ic, nil
}

func decodeCommandDeclNode(n *strictjson.Node) (CommandDecl, error) {
	if err := n.CheckObjectFields([]string{"name", "description"}, []string{"prefix", "title", "usage"}); err != nil {
		return CommandDecl{}, err
	}
	r := strictjson.FieldReader{Node: n}
	c := CommandDecl{
		Name:        r.ReqStr("name"),
		Description: r.ReqStr("description"),
		Prefix:      r.OptStr("prefix"),
		Title:       r.OptStr("title"),
		Usage:       r.OptStr("usage"),
	}
	return c, r.Err
}

func decodeResourceSchemeNode(n *strictjson.Node) (ResourceSchemeDecl, error) {
	if err := n.CheckObjectFields([]string{"scheme"}, []string{"description", "readOnly"}); err != nil {
		return ResourceSchemeDecl{}, err
	}
	r := strictjson.FieldReader{Node: n}
	res := ResourceSchemeDecl{Scheme: r.ReqStr("scheme"), Description: r.OptStr("description"), ReadOnly: r.OptBool("readOnly")}
	return res, r.Err
}

func decodeEngineDeclNode(n *strictjson.Node) (EngineDecl, error) {
	opt := []string{"description", "icon", "modelMode", "capabilities", "nativeTools"}
	if err := n.CheckObjectFields([]string{"id", "displayName"}, opt); err != nil {
		return EngineDecl{}, err
	}
	r := strictjson.FieldReader{Node: n}
	eng := EngineDecl{
		ID:          r.ReqStr("id"),
		DisplayName: r.ReqStr("displayName"),
		Description: r.OptStr("description"),
		Icon:        r.OptStr("icon"),
		ModelMode:   EngineModelMode(r.OptStr("modelMode")),
		NativeTools: r.OptStrs("nativeTools"),
	}
	if r.Err != nil {
		return EngineDecl{}, r.Err
	}
	if (n.Get("icon") != nil && eng.Icon == "") || (n.Get("modelMode") != nil && eng.ModelMode == "") {
		return EngineDecl{}, fmt.Errorf("engine %q icon or modelMode must not be empty", eng.ID)
	}
	if cn := n.Get("capabilities"); cn != nil {
		caps, err := decodeEngineCapabilitiesNode(cn)
		if err != nil {
			return EngineDecl{}, fmt.Errorf("engine %q capabilities: %w", eng.ID, err)
		}
		eng.Capabilities = caps
	}
	return eng, nil
}

func decodeCapabilityGrantNode(n *strictjson.Node) (CapabilityGrant, error) {
	if err := n.CheckObjectFields([]string{"name"}, []string{"scope", "domains", "binaries", "searchHints", "reason"}); err != nil {
		return CapabilityGrant{}, err
	}
	r := strictjson.FieldReader{Node: n}
	cg := CapabilityGrant{
		Name:     Capability(r.ReqStr("name")),
		Scope:    r.OptStr("scope"),
		Domains:  r.OptStrs("domains"),
		Binaries: r.OptStrs("binaries"),
		Reason:   r.OptStr("reason"),
	}
	if r.Err != nil {
		return CapabilityGrant{}, r.Err
	}
	var err error
	if cg.SearchHints, err = strictjson.DecodeArrayField(n, "searchHints", decodeBinarySearchHintNode); err != nil {
		return CapabilityGrant{}, err
	}
	return cg, nil
}

func decodeUISlotNode(n *strictjson.Node) (UISlotDecl, error) {
	req := []string{"kind", "id"}
	opt := []string{
		"title", "entry", "presentation", "icon", "pageId",
		"extensions", "languages", "tools",
		"order", "multiInstance", "toolbar",
		"navPlacement", "defaultNavSlot", "settingsNavGroup",
		"toolLine", "skin", "replyTransform",
	}
	if err := n.CheckObjectFields(req, opt); err != nil {
		return UISlotDecl{}, err
	}
	r := strictjson.FieldReader{Node: n}
	s := UISlotDecl{
		Kind:             UISlotKind(r.ReqStr("kind")),
		ID:               r.ReqStr("id"),
		Title:            r.OptStr("title"),
		Entry:            r.OptStr("entry"),
		Presentation:     UISlotPresentation(r.OptStr("presentation")),
		Icon:             r.OptStr("icon"),
		PageID:           r.OptStr("pageId"),
		Extensions:       r.OptStrs("extensions"),
		Languages:        r.OptStrs("languages"),
		Tools:            r.OptStrs("tools"),
		MultiInstance:    r.OptBool("multiInstance"),
		Toolbar:          r.OptBool("toolbar"),
		NavPlacement:     NavPlacement(r.OptStr("navPlacement")),
		DefaultNavSlot:   NavSlot(r.OptStr("defaultNavSlot")),
		SettingsNavGroup: SettingsNavGroup(r.OptStr("settingsNavGroup")),
		ToolLine:         r.RawMax("toolLine", false, true, MaxPayloadBytes),
		Skin:             r.RawMax("skin", false, true, MaxPayloadBytes),
		ReplyTransform:   r.RawMax("replyTransform", false, true, MaxPayloadBytes),
	}
	if r.Err != nil {
		return UISlotDecl{}, r.Err
	}
	if n.Get("presentation") != nil && s.Presentation == "" {
		return UISlotDecl{}, fmt.Errorf("uiSlot %q presentation must not be empty when present", s.ID)
	}
	if ord, _, err := n.OptInt64("order"); err != nil || ord < -10000 || ord > 10000 {
		return UISlotDecl{}, fmt.Errorf("order must be integer in -10000..10000")
	} else {
		s.Order = int(ord)
	}
	return s, nil
}

func decodeLimitsNode(n *strictjson.Node) (*ResourceLimits, error) {
	if err := n.CheckObjectFields(nil, []string{"maxToolConcurrency", "maxMemoryMB"}); err != nil {
		return nil, err
	}
	lim := &ResourceLimits{}
	if v, ok, err := n.OptInt64("maxToolConcurrency"); err != nil {
		return nil, err
	} else if ok {
		if v < MinToolConcurrency || v > MaxToolConcurrency {
			return nil, fmt.Errorf("maxToolConcurrency must be in %d..%d", MinToolConcurrency, MaxToolConcurrency)
		}
		lim.MaxToolConcurrency = int(v)
	}
	if v, ok, err := n.OptInt64("maxMemoryMB"); err != nil {
		return nil, err
	} else if ok {
		if v < 1 || v > MaxMemoryMB {
			return nil, fmt.Errorf("maxMemoryMB must be in 1..%d", MaxMemoryMB)
		}
		lim.MaxMemoryMB = int(v)
	}
	return lim, nil
}

func decodeMediaRefNode(n *strictjson.Node) (MediaRef, error) {
	if err := n.CheckObjectFields([]string{"uri"}, []string{"mediaUri", "mimeType", "alt"}); err != nil {
		return MediaRef{}, err
	}
	r := strictjson.FieldReader{Node: n}
	m := MediaRef{URI: r.ReqStr("uri"), MediaURI: r.OptStr("mediaUri"), MimeType: r.OptStr("mimeType"), Alt: r.OptStr("alt")}
	if r.Err != nil || !manifestcheck.IsValidDisplayText(m.URI, 1, 512) {
		return MediaRef{}, fmt.Errorf("invalid media ref")
	}
	if m.MediaURI != "" && (!strings.HasPrefix(m.MediaURI, "media://") || len(m.MediaURI) > 512 || !IsSafeRelativePath(strings.TrimPrefix(m.MediaURI, "media://"))) {
		return MediaRef{}, fmt.Errorf("invalid media ref mediaUri")
	}
	return m, nil
}
