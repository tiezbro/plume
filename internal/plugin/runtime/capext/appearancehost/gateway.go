// gateway.go 实现 appearance.read 与 appearance.write 受控能力网关与敏感写操作手势核验。
package appearancehost

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/appearance"
	"plume/internal/core/appearance/background"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

// HostPrefsSnapshot 描述宿主偏好设置中与外观相关的只读脱敏快照。
type HostPrefsSnapshot struct {
	ThemeSource    string
	ResolvedDark   bool
	GlobalBackdrop *background.GlobalConfig
	Grain          string
}

// Deps 汇集外观能力网关所需的宿主领域服务、偏好回调、统一手势校验器与暂存资产读取器。
type Deps struct {
	Service           *appearance.Service
	DataDir           string
	ReadHostState     func() HostPrefsSnapshot
	SetGlobalBackdrop func(bg *background.GlobalConfig) error
	SetGrain          func(grain string) error
	SetSystemTheme    func(themeSource string) error
	VerifyGesture     func(pluginID, generation, surfaceID, actionKind, targetID, token string) bool
	ReadStagedAsset   func(pluginID, assetPath string) ([]byte, error)
}

type gateway struct {
	deps *Deps
}

// Register 向 capimpl.Router 注册 appearance.read 与 appearance.write 处理器。
func Register(r *capimpl.Router, deps *Deps) {
	if r == nil || deps == nil {
		return
	}
	gw := &gateway{deps: deps}
	r.RegisterExtra(pluginapi.CapAppearanceRead, gw.handleRead)
	r.RegisterExtra(pluginapi.CapAppearanceWrite, gw.handleWrite)
}

func (g *gateway) handleRead(_ context.Context, req capgate.Request) (json.RawMessage, error) {
	if g.deps == nil || g.deps.Service == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "appearance service unavailable")
	}
	switch strings.TrimSpace(req.Action) {
	case "", pluginapi.AppearanceActionGetState:
		return marshalJSON(g.buildStateResponse())
	case pluginapi.AppearanceActionListStaticSkins:
		view := g.deps.Service.View()
		return marshalJSON(pluginapi.AppearanceListStaticSkinsResponse{
			StaticSkins: toAPIStaticSkins(view.StaticSkins),
		})
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported appearance.read action %q", req.Action))
	}
}

func (g *gateway) handleWrite(_ context.Context, req capgate.Request) (json.RawMessage, error) {
	if g.deps == nil || g.deps.Service == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "appearance service unavailable")
	}
	switch strings.TrimSpace(req.Action) {
	case pluginapi.AppearanceActionApplyOverride:
		return g.handleApplyOverride(req)
	case pluginapi.AppearanceActionClearOverride:
		return g.handleClearOverride(req)
	case pluginapi.AppearanceActionSelectStaticSkin:
		return g.handleSelectStaticSkin(req)
	case pluginapi.AppearanceActionSetBackdrop:
		return g.handleSetBackdrop(req)
	case pluginapi.AppearanceActionSetGrain:
		return g.handleSetGrain(req)
	case pluginapi.AppearanceActionSetSystemTheme:
		return g.handleSetSystemTheme(req)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported appearance.write action %q", req.Action))
	}
}

func (g *gateway) handleApplyOverride(req capgate.Request) (json.RawMessage, error) {
	var in pluginapi.AppearanceOverrideRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid apply_override payload")
	}
	cur := g.deps.Service.View().Active
	// 若当前运行期覆写属于另一插件，跨属主抢占必须经一次性用户点击手势核验。
	if cur.Source == appearance.SourceRuntime && cur.OwnerPluginID != "" && cur.OwnerPluginID != req.Caller.PluginID {
		if err := g.requireGesture(req.Caller, in.SurfaceID, "appearance.apply_override", in.Skin.ID, in.GestureToken); err != nil {
			return nil, err
		}
	}
	skin, err := toAppearanceSkin(g.deps, req.Caller.PluginID, in.Skin)
	if err != nil {
		return nil, err
	}
	if _, err := g.deps.Service.SetRuntimeOverride(req.Caller.PluginID, skin); err != nil {
		return nil, mapAppearanceError(err)
	}
	return marshalJSON(g.buildStateResponse())
}

func (g *gateway) handleClearOverride(req capgate.Request) (json.RawMessage, error) {
	var in pluginapi.AppearanceClearOverrideRequest
	if len(req.Payload) > 0 {
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid clear_override payload")
		}
	}
	cur := g.deps.Service.View().Active
	if cur.Source != appearance.SourceNone && cur.OwnerPluginID != "" && cur.OwnerPluginID != req.Caller.PluginID {
		if err := g.requireGesture(req.Caller, in.SurfaceID, "appearance.clear_override", cur.OwnerPluginID, in.GestureToken); err != nil {
			return nil, err
		}
	}
	if _, err := g.deps.Service.ClearOverride(); err != nil {
		return nil, mapAppearanceError(err)
	}
	return marshalJSON(g.buildStateResponse())
}

func (g *gateway) handleSelectStaticSkin(req capgate.Request) (json.RawMessage, error) {
	var in pluginapi.AppearanceSelectStaticSkinRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil || strings.TrimSpace(in.SkinID) == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "select_static_skin requires non-empty skinId")
	}
	cur := g.deps.Service.View().Active
	if cur.Source == appearance.SourceRuntime && cur.OwnerPluginID != "" && cur.OwnerPluginID != req.Caller.PluginID {
		if err := g.requireGesture(req.Caller, in.SurfaceID, "appearance.select_static_skin", in.SkinID, in.GestureToken); err != nil {
			return nil, err
		}
	}
	if _, err := g.deps.Service.SelectStaticSkin(in.SkinID); err != nil {
		return nil, mapAppearanceError(err)
	}
	return marshalJSON(g.buildStateResponse())
}

func (g *gateway) handleSetBackdrop(req capgate.Request) (json.RawMessage, error) {
	if g.deps.SetGlobalBackdrop == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "host global backdrop setter unavailable")
	}
	var in pluginapi.AppearanceBackdropRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid set_backdrop payload")
	}
	var next *background.GlobalConfig
	if !in.Clear && in.Backdrop != nil {
		cfg, err := buildGlobalBackdrop(g.deps, req.Caller.PluginID, in.Backdrop)
		if err != nil {
			return nil, err
		}
		next = cfg
	}
	if err := g.deps.SetGlobalBackdrop(next); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, err.Error())
	}
	return marshalJSON(g.buildStateResponse())
}

func (g *gateway) handleSetGrain(req capgate.Request) (json.RawMessage, error) {
	if g.deps.SetGrain == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "host grain setter unavailable")
	}
	var in pluginapi.AppearanceGrainRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid set_grain payload")
	}
	grain, err := ValidateGrain(in.Grain)
	if err != nil {
		return nil, err
	}
	if err := g.deps.SetGrain(grain); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, err.Error())
	}
	return marshalJSON(g.buildStateResponse())
}

func (g *gateway) handleSetSystemTheme(req capgate.Request) (json.RawMessage, error) {
	if g.deps.SetSystemTheme == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "host system theme setter unavailable")
	}
	var in pluginapi.AppearanceSystemThemeRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid set_system_theme payload")
	}
	src, err := ValidateThemeSource(in.ThemeSource)
	if err != nil {
		return nil, err
	}
	if err := g.requireGesture(req.Caller, in.SurfaceID, "appearance.set_system_theme", src, in.GestureToken); err != nil {
		return nil, err
	}
	if err := g.deps.SetSystemTheme(src); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, err.Error())
	}
	return marshalJSON(g.buildStateResponse())
}

func (g *gateway) requireGesture(caller capgate.CallerIdentity, surfaceID, actionKind, targetID, token string) error {
	tok := strings.TrimSpace(token)
	if tok == "" {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("%s requires a valid gestureToken", actionKind))
	}
	if g.deps.VerifyGesture == nil {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("%s gesture verifier not configured", actionKind))
	}
	if !g.deps.VerifyGesture(caller.PluginID, caller.Generation, strings.TrimSpace(surfaceID), actionKind, strings.TrimSpace(targetID), tok) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("%s gesture verification failed", actionKind))
	}
	return nil
}

func (g *gateway) buildStateResponse() pluginapi.AppearanceStateResponse {
	view := g.deps.Service.View()
	var hostPrefs HostPrefsSnapshot
	if g.deps.ReadHostState != nil {
		hostPrefs = g.deps.ReadHostState()
	}
	themeSource := hostPrefs.ThemeSource
	if themeSource == "" {
		themeSource = "system"
	}
	resolvedDark := hostPrefs.ResolvedDark
	if sk, ok := view.ActiveSkin(); ok {
		resolvedDark = sk.Base == "dark"
	}
	var globalBG *pluginapi.AppearanceBackdropConfig
	if hostPrefs.GlobalBackdrop != nil && background.IsValidFileName(hostPrefs.GlobalBackdrop.File) {
		onNew := hostPrefs.GlobalBackdrop.OnNewChat
		inChat := hostPrefs.GlobalBackdrop.InChat
		globalBG = &pluginapi.AppearanceBackdropConfig{
			ImageRef:  hostPrefs.GlobalBackdrop.File,
			Fit:       string(hostPrefs.GlobalBackdrop.Fit),
			Opacity:   hostPrefs.GlobalBackdrop.Strength,
			Filter:    string(hostPrefs.GlobalBackdrop.Effect),
			OnNewChat: &onNew,
			InChat:    &inChat,
		}
	}
	return pluginapi.AppearanceStateResponse{
		ThemeSource:    themeSource,
		ResolvedDark:   resolvedDark,
		Source:         string(view.Active.Source),
		OwnerPluginID:  view.Active.OwnerPluginID,
		Revision:       view.Active.Revision,
		ActiveSkin:     toAPISkin(view.Active.Skin),
		GlobalBackdrop: globalBG,
		Grain:          hostPrefs.Grain,
		StaticSkins:    toAPIStaticSkins(view.StaticSkins),
	}
}

func mapAppearanceError(err error) error {
	if err == nil {
		return nil
	}
	switch appearance.ErrorCodeOf(err) {
	case appearance.ErrMissingSkin:
		return pluginapi.NewError(pluginapi.CodeNotFound, err.Error())
	case appearance.ErrInvalidSkin,
		appearance.ErrInvalidName,
		appearance.ErrInvalidBase,
		appearance.ErrInvalidColors,
		appearance.ErrInvalidBackdrop,
		appearance.ErrInvalidBackground,
		appearance.ErrInvalidRadius,
		appearance.ErrLowContrast:
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	default:
		return pluginapi.NewError(pluginapi.CodeHandlerError, err.Error())
	}
}

func marshalJSON(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "failed to encode appearance response")
	}
	return b, nil
}
