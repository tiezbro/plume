// tweak_bar.go 1:1 还原 c9e681b7 的 plume.tweak 原生旋钮调参栏（支持 slider/number/toggle/select/color/text），
// 通过 80ms 防抖合批推送 web_surface.tweaks 更新实时预览，提供重置参数与显式「发送修改」给对话。
package preview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (sc *surfaceController) cancelTweakTimer() {
	if sc.tweakTimerCancel != nil {
		sc.tweakTimerCancel()
		sc.tweakTimerCancel = nil
	}
}

func (sc *surfaceController) captureTweakDefaults(
	snapID string,
	schema *pluginapi.PreviewTweakSchema,
	overwrite bool,
) {
	if snapID == "" || schema == nil {
		return
	}
	if sc.tweakSnapID != snapID {
		sc.cancelTweakTimer()
		sc.tweakSnapID = snapID
		sc.tweakValues = map[string]any{}
		sc.tweakDefaults = map[string]any{}
		sc.tweakPending = map[string]any{}
		sc.tweakDirtySig.Set(false)
	}
	for _, g := range schema.Groups {
		for _, ct := range g.Controls {
			if overwrite {
				sc.tweakDefaults[ct.Key] = ct.Value
			} else if _, ok := sc.tweakDefaults[ct.Key]; !ok {
				sc.tweakDefaults[ct.Key] = ct.Value
			}
			if _, ok := sc.tweakValues[ct.Key]; !ok {
				sc.tweakValues[ct.Key] = ct.Value
			}
		}
	}
}

func tweakSigKey(snapID, ctrlKey string) string {
	return snapID + "\x00" + ctrlKey
}

func (sc *surfaceController) tweakBoolSig(snapID, ctrlKey string, initial bool) *ui.Signal[bool] {
	k := tweakSigKey(snapID, ctrlKey)
	if sig, ok := sc.tweakBoolSigs[k]; ok {
		return sig
	}
	sig := ui.NewSignal(initial)
	sc.tweakBoolSigs[k] = sig
	return sig
}

func (sc *surfaceController) tweakFloatSig(snapID, ctrlKey string, initial float64) *ui.Signal[float64] {
	k := tweakSigKey(snapID, ctrlKey)
	if sig, ok := sc.tweakFloatSigs[k]; ok {
		return sig
	}
	sig := ui.NewSignal(initial)
	sc.tweakFloatSigs[k] = sig
	return sig
}

func (sc *surfaceController) tweakTextSig(snapID, ctrlKey string, initial string) *ui.Signal[string] {
	k := tweakSigKey(snapID, ctrlKey)
	if sig, ok := sc.tweakTextSigs[k]; ok {
		return sig
	}
	sig := ui.NewSignal(initial)
	sc.tweakTextSigs[k] = sig
	return sig
}

// syncTweakSignals 仅在事件或 RPC 回调中同步持久化旋钮信号；用户正在编辑且未强制重置时保留本地草稿防跳值。
func (sc *surfaceController) syncTweakSignals(
	snapID string,
	schema *pluginapi.PreviewTweakSchema,
	forceReset bool,
) {
	if snapID == "" || schema == nil {
		return
	}
	if !forceReset && sc.tweakDirtySig.Peek() {
		return
	}
	for _, g := range schema.Groups {
		for _, ct := range g.Controls {
			if !forceReset {
				if _, pending := sc.tweakPending[ct.Key]; pending {
					continue
				}
			}
			sc.tweakValues[ct.Key] = ct.Value
			sc.applyTweakControlSignal(snapID, ct, ct.Value)
		}
	}
}

func (sc *surfaceController) applyTweakControlSignal(
	snapID string,
	ct pluginapi.PreviewTweakControl,
	val any,
) {
	k := tweakSigKey(snapID, ct.Key)
	switch ct.Type {
	case "toggle":
		if sig, ok := sc.tweakBoolSigs[k]; ok {
			b, _ := val.(bool)
			sig.Set(b)
		}
	case "slider", "number":
		if sig, ok := sc.tweakFloatSigs[k]; ok {
			sig.Set(toFloat64(val, ct.Min))
		}
	case "select", "color", "text":
		if sig, ok := sc.tweakTextSigs[k]; ok {
			sig.Set(stringifyTweakValue(val))
		}
	}
}

func (sc *surfaceController) onTweakChanged(snapID, key string, val any) {
	if sc.disposed || snapID == "" || key == "" {
		return
	}
	if sc.tweakSnapID != snapID {
		sc.tweakSnapID = snapID
		sc.tweakValues = map[string]any{}
		sc.tweakDefaults = map[string]any{}
		sc.tweakPending = map[string]any{}
	}
	sc.tweakValues[key] = val
	sc.tweakPending[key] = val
	if !sc.tweakDirtySig.Peek() {
		sc.tweakDirtySig.Set(true)
	}
	sc.scheduleTweakFlush(snapID)
}

func (sc *surfaceController) scheduleTweakFlush(snapID string) {
	sc.cancelTweakTimer()
	sc.tweakFlushGen++
	gen := sc.tweakFlushGen
	if sc.ctx == nil {
		sc.flushPendingTweaks(snapID, gen)
		return
	}
	sc.tweakTimerCancel = sc.ctx.After(tweakDebounce, func() {
		if sc.disposed || sc.tweakFlushGen != gen {
			return
		}
		sc.tweakTimerCancel = nil
		sc.flushPendingTweaks(snapID, gen)
	})
}

func (sc *surfaceController) flushPendingTweaks(snapID string, gen uint64) {
	if sc.disposed || sc.tweakFlushGen != gen || len(sc.tweakPending) == 0 {
		return
	}
	patch := cloneAnyMap(sc.tweakPending)
	clear(sc.tweakPending)
	req := pluginapi.WebSurfaceTweaksRequest{
		ResourceID: snapID,
		MountSeq:   sc.mountSeq,
		Values:     patch,
		Reset:      false,
		Send:       false,
	}
	sc.tweakSyncInFlight = true
	sc.callRPC(pluginapi.WebSurfaceRPCTweaks, req, func(res json.RawMessage, err error) {
		sc.tweakSyncInFlight = false
		if err != nil {
			sc.setErrorMessage(err.Error())
			sc.bump()
			return
		}
		var out pluginapi.WebSurfaceActionResponse
		if len(bytes.TrimSpace(res)) > 0 && json.Unmarshal(res, &out) == nil && !out.OK {
			sc.setErrorMessage(out.Message)
			sc.bump()
			return
		}
		if sc.lastErr != "" || sc.lastErrUnavailable {
			sc.clearError()
			sc.bump()
		}
	})
}

// flushPendingTweaksOnCleanup 在 Popout 移窗或卸载前立即把尚未发出的 80ms 防抖参数提交给插件，防止参数改动丢失。
func (sc *surfaceController) flushPendingTweaksOnCleanup() {
	if sc.disposed || sc.tweakSnapID == "" || len(sc.tweakPending) == 0 || sc.view.Call == nil {
		return
	}
	sc.cancelTweakTimer()
	sc.tweakFlushGen++
	patch := cloneAnyMap(sc.tweakPending)
	clear(sc.tweakPending)
	raw, err := json.Marshal(pluginapi.WebSurfaceTweaksRequest{
		ResourceID: sc.tweakSnapID,
		MountSeq:   sc.mountSeq,
		Values:     patch,
		Reset:      false,
		Send:       false,
	})
	if err != nil {
		return
	}
	sc.view.Call(pluginapi.WebSurfaceRPCTweaks, raw, nil)
}

func (sc *surfaceController) isSessionReadOnly() bool {
	if sc.lastState.ReadOnly {
		return true
	}
	if art := sc.activeArtifact(); art != nil && art.ReadOnly {
		return true
	}
	return false
}

func (sc *surfaceController) resetTweaks(snapID string) {
	if sc.disposed || snapID == "" || sc.tweakBusySig.Peek() {
		return
	}
	sc.cancelTweakTimer()
	sc.tweakFlushGen++
	clear(sc.tweakPending)
	sc.tweakBusySig.Set(true)

	req := pluginapi.WebSurfaceTweaksRequest{
		ResourceID: snapID,
		MountSeq:   sc.mountSeq,
		Reset:      true,
	}
	sc.callRPC(pluginapi.WebSurfaceRPCTweaks, req, func(res json.RawMessage, err error) {
		sc.tweakBusySig.Set(false)
		if err != nil {
			sc.setErrorMessage(err.Error())
			sc.bump()
			return
		}
		var out pluginapi.WebSurfaceActionResponse
		if len(bytes.TrimSpace(res)) > 0 {
			if decErr := json.Unmarshal(res, &out); decErr != nil {
				sc.setErrorMessage(decErr.Error())
				sc.bump()
				return
			}
		} else {
			out.OK = true
		}
		if !out.OK {
			sc.setErrorMessage(out.Message)
			sc.bump()
			return
		}
		sc.clearError()
		sc.tweakValues = cloneAnyMap(sc.tweakDefaults)
		if art := sc.activeArtifact(); art != nil && art.Tweak != nil && art.SnapshotID == snapID {
			for _, g := range art.Tweak.Groups {
				for _, ct := range g.Controls {
					defVal, ok := sc.tweakDefaults[ct.Key]
					if !ok {
						defVal = ct.Value
					}
					sc.tweakValues[ct.Key] = defVal
					sc.applyTweakControlSignal(snapID, ct, defVal)
				}
			}
		}
		sc.tweakDirtySig.Set(false)
		sc.bump()
		if out.Refresh {
			sc.loadState()
		}
	})
}

func (sc *surfaceController) sendTweaks(snapID string) {
	if sc.disposed || snapID == "" || sc.tweakBusySig.Peek() || !sc.tweakDirtySig.Peek() || sc.isSessionReadOnly() {
		return
	}
	// 发送前立刻合入尚未触发防抖定时器的末段修改，确保一次完整提交不丢任何参数。
	sc.cancelTweakTimer()
	sc.tweakFlushGen++
	for k, v := range sc.tweakPending {
		sc.tweakValues[k] = v
	}
	clear(sc.tweakPending)
	vals := cloneAnyMap(sc.tweakValues)
	sc.tweakBusySig.Set(true)

	req := pluginapi.WebSurfaceTweaksRequest{
		ResourceID: snapID,
		MountSeq:   sc.mountSeq,
		Values:     vals,
		Reset:      false,
		Send:       true,
	}
	sc.callRPC(pluginapi.WebSurfaceRPCTweaks, req, func(res json.RawMessage, err error) {
		sc.tweakBusySig.Set(false)
		if err != nil {
			sc.setErrorMessage(err.Error())
			sc.bump()
			return
		}
		var out pluginapi.WebSurfaceActionResponse
		if len(bytes.TrimSpace(res)) > 0 {
			if decErr := json.Unmarshal(res, &out); decErr != nil {
				sc.setErrorMessage(decErr.Error())
				sc.bump()
				return
			}
		} else {
			out.OK = true
		}
		if !out.OK {
			sc.setErrorMessage(out.Message)
			sc.bump()
			return
		}
		sc.clearError()
		sc.tweakDirtySig.Set(false)
		sc.bump()
		if out.Refresh {
			sc.loadState()
		}
	})
}

func tweakSchemaKey(snapID string, schema *pluginapi.PreviewTweakSchema) string {
	if snapID == "" || schema == nil || len(schema.Groups) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(snapID)
	for gi, g := range schema.Groups {
		b.WriteByte('|')
		b.WriteString(firstNonEmpty(g.ID, fmt.Sprintf("g%d", gi)))
		for _, ct := range g.Controls {
			b.WriteByte(',')
			b.WriteString(ct.Key)
			b.WriteByte(':')
			b.WriteString(ct.Type)
		}
	}
	return b.String()
}

func (sc *surfaceController) buildTweakBar(
	keyPrefix string,
	snapID string,
	schema *pluginapi.PreviewTweakSchema,
) {
	if schema == nil || len(schema.Groups) == 0 {
		return
	}
	r := sc.r
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	ui.Column().Key(keyPrefix+"-tweak-bar").Style(
		s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.Gap(theme.Space10),
		s.BorderWidth(1, 0, 0, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Sidebar), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		for gi, grp := range schema.Groups {
			g := grp
			grpID := firstNonEmpty(g.ID, fmt.Sprintf("grp-%d", gi))
			grpTitle := firstNonEmpty(g.Title, grpID)
			ui.Column().Key(keyPrefix+"-tg-"+sanitizeKey(grpID)).Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
				ui.Text(grpTitle).Style(
					s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightSemibold), s.TextColor(inkMuted),
				)
				for _, ctrl := range g.Controls {
					ct := ctrl
					curVal := sc.tweakValues[ct.Key]
					if curVal == nil {
						curVal = ct.Value
					}
					sc.buildTweakControlRow(snapID, keyPrefix+"-tc-"+sanitizeKey(ct.Key), ct, curVal)
				}
			})
		}

		// 底部操作栏：重置 + 仅用户主动点击「发送修改」才将参数变动提交给对话模型。
		ui.Row().Key(keyPrefix+"-tweak-actions").Style(
			s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(theme.Space6),
		).Children(func() {
			action.Button(action.ButtonSpec{
				Key:   keyPrefix + "-tweak-reset",
				Label: locales.PreviewWebTweakReset,
				Icon:  icons.RotateCcw,
				Tone:  action.ToneGhost,
				Size:  action.SizeXS,
				Disabled: func() bool {
					_ = sc.revSig.Get()
					return sc.isSessionReadOnly() || !sc.tweakDirtySig.Get() || sc.tweakBusySig.Get()
				},
				OnClick: func() { sc.resetTweaks(snapID) },
			})
			action.Button(action.ButtonSpec{
				Key:   keyPrefix + "-tweak-send",
				Label: locales.PreviewWebTweakSend,
				Icon:  icons.Send,
				Tone:  action.TonePrimary,
				Size:  action.SizeXS,
				Disabled: func() bool {
					_ = sc.revSig.Get()
					return sc.isSessionReadOnly() || !sc.tweakDirtySig.Get() || sc.tweakBusySig.Get()
				},
				OnClick: func() { sc.sendTweaks(snapID) },
			})
		})
	})
}

func (sc *surfaceController) buildTweakControlRow(
	snapID string,
	key string,
	ctrl pluginapi.PreviewTweakControl,
	curVal any,
) {
	r := sc.r
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	lbl := firstNonEmpty(ctrl.Label, ctrl.Key)

	ui.Row().Key(key).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
		ui.Text(lbl).Style(
			s.FontSize(theme.FontCaption), s.TextColor(ink), s.Width(112),
			s.SingleLine(true), s.Ellipsis("…"), s.NoShrink(true),
		)
		switch ctrl.Type {
		case "toggle":
			checked, _ := curVal.(bool)
			sig := sc.tweakBoolSig(snapID, ctrl.Key, checked)
			form.Switch(key+"-sw", lbl, sig, func(v bool) {
				sc.onTweakChanged(snapID, ctrl.Key, v)
			})
		case "slider":
			fv := toFloat64(curVal, ctrl.Min)
			sig := sc.tweakFloatSig(snapID, ctrl.Key, fv)
			form.Slider(form.SliderSpec{
				Key:   key + "-sl",
				Label: lbl,
				Value: sig,
				Min:   ctrl.Min,
				Max:   ctrl.Max,
				Step:  ctrl.Step,
				Width: 148,
				OnChange: func(v float64) {
					sc.onTweakChanged(snapID, ctrl.Key, v)
				},
			})
			ui.Text(func() string {
				return fmt.Sprintf("%.2g", sig.Get())
			}).Style(s.FontSize(theme.FontLabel), s.TextColor(inkMuted))
		case "number":
			fv := toFloat64(curVal, ctrl.Min)
			sig := sc.tweakFloatSig(snapID, ctrl.Key, fv)
			form.NumberField(form.NumberFieldSpec{
				Key:   key + "-num",
				Label: lbl,
				Value: sig,
				Min:   ctrl.Min,
				Max:   ctrl.Max,
				Step:  ctrl.Step,
				OnChange: func(v float64) {
					sc.onTweakChanged(snapID, ctrl.Key, v)
				},
			})
		case "select":
			curStr := stringifyTweakValue(curVal)
			sig := sc.tweakTextSig(snapID, ctrl.Key, curStr)
			ui.Row().Style(s.Grow(1), s.Wrap(true), s.Gap(theme.Space4)).Children(func() {
				for _, opt := range ctrl.Options {
					o := opt
					action.Chip(action.ChipSpec{
						Key:      key + "-opt-" + sanitizeKey(o.Value),
						Label:    firstNonEmpty(o.Label, o.Value),
						Selected: func() bool { return sig.Get() == o.Value },
						OnClick: func() {
							sig.Set(o.Value)
							sc.onTweakChanged(snapID, ctrl.Key, o.Value)
						},
					})
				}
			})
		case "color":
			strVal := stringifyTweakValue(curVal)
			sig := sc.tweakTextSig(snapID, ctrl.Key, strVal)
			_, _ = form.ColorField(form.ColorFieldSpec{
				Key:   key + "-col",
				Label: lbl,
				Value: sig,
				Width: 124,
				OnChange: func(hexVal string) {
					sc.onTweakChanged(snapID, ctrl.Key, hexVal)
				},
			})
		default:
			strVal := stringifyTweakValue(curVal)
			sig := sc.tweakTextSig(snapID, ctrl.Key, strVal)
			ui.Row().Style(s.Grow(1), s.MinWidth(100)).Children(func() {
				_, _ = form.TextField(form.TextFieldSpec{
					BoxKey:   key + "-box",
					InputKey: key + "-in",
					Value:    sig,
					Label:    func() string { return lbl },
					Height:   theme.HeightSM,
					FontSize: theme.FontCaption,
					OnChange: func(v string) {
						sc.onTweakChanged(snapID, ctrl.Key, v)
					},
				})
			})
		}
	})
}

func toFloat64(v any, fallback float64) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	default:
		return fallback
	}
}

func stringifyTweakValue(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
