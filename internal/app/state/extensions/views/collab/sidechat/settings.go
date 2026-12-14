// settings.go 实现侧边聊天插件设置页原生视图 V11（BuildSettings）：
// 覆盖默认模型（deps.ModelPicker）、跟随主会话模型开关、关闭标签前确认偏好、
// 保存反馈与错误回滚/重试恢复，经 sidechat.get_settings / set_settings / set_default_model 持久化。
package sidechat

import (
	"encoding/json"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	settingsFeedbackNone uint8 = iota
	settingsFeedbackSaved
	settingsFeedbackError
)

type settingsController struct {
	view    pluginsurface.View
	deps    Deps
	viewKey string
	r       ui.Reader[theme.Palette]
	mounted bool
	opGen   uint64
	dirty   bool

	defaultModelSig    *ui.Signal[string]
	lastCustomModelSig *ui.Signal[string]
	followMainSig      *ui.Signal[bool]
	confirmCloseSig    *ui.Signal[bool]
	modelPickerOpenSig *ui.Signal[uint64]
	busySig            *ui.Signal[bool]
	feedbackKindSig    *ui.Signal[uint8]
	feedbackMsgSig     *ui.Signal[string]
	retryOp            func()
}

// BuildSettings 渲染侧边聊天（plume.side-chat）的原生设置页视图（V11）。
// 通过 sidechat.get_settings / set_settings / set_default_model 与插件后端同步，
// 主题与语言热切零重建，保存失败自动回滚并提供显式重试。
func BuildSettings(v pluginsurface.View, deps Deps) {
	initModel := ""
	initConfirm := true
	var initSnap settingsPayload
	if decodeJSON(v.InitialContext, &initSnap) {
		initModel, initConfirm, _ = initSnap.resolved()
	}

	ctrl := &settingsController{
		view:               v,
		deps:               deps,
		viewKey:            scopedViewKey("sidechat-settings", v),
		r:                  theme.Reader(),
		mounted:            true,
		defaultModelSig:    ui.NewSignal(initModel),
		lastCustomModelSig: ui.NewSignal(initModel),
		followMainSig:      ui.NewSignal(initModel == ""),
		confirmCloseSig:    ui.NewSignal(initConfirm),
		modelPickerOpenSig: ui.NewSignal[uint64](0),
		busySig:            ui.NewSignal(false),
		feedbackKindSig:    ui.NewSignal(settingsFeedbackNone),
		feedbackMsgSig:     ui.NewSignal(""),
	}

	unsub := func() {}
	if v.Subscribe != nil {
		unsub = v.Subscribe(ctrl.handleEvent)
	}
	ui.OnCleanup(func() {
		ctrl.mounted = false
		unsub()
	})

	// 挂载后经 uiCtx.Post 发起初始配置加载，避免视图构建期内同步写信号触发 OwnedWrites。
	if uiCtx := ui.Current(); uiCtx != nil {
		uiCtx.Post(func() {
			if ctrl.mounted {
				ctrl.loadSettings()
			}
		})
	}
	ctrl.buildRoot()
}

func (c *settingsController) handleEvent(topic string, payload json.RawMessage) {
	if !c.mounted || c.busySig.Peek() {
		return
	}
	t := strings.TrimSpace(topic)
	if t != topicSettingsUpdated && t != topicSideChatSettings {
		return
	}
	var snap settingsPayload
	if !decodeJSON(payload, &snap) {
		return
	}
	modelID, confirmClose, _ := snap.resolved()
	c.applyAuthoritative(modelID, confirmClose)
}

func (c *settingsController) applyAuthoritative(modelID string, confirmClose bool) {
	trimmed := strings.TrimSpace(modelID)
	c.defaultModelSig.Set(trimmed)
	c.followMainSig.Set(trimmed == "")
	if trimmed != "" {
		c.lastCustomModelSig.Set(trimmed)
	}
	c.confirmCloseSig.Set(confirmClose)
}

func (c *settingsController) loadSettings() {
	if c.view.Call == nil {
		return
	}
	c.opGen++
	gen := c.opGen
	c.busySig.Set(true)
	c.view.Call(rpcGetSettings, json.RawMessage("{}"), func(raw json.RawMessage, err error) {
		if !c.mounted || gen != c.opGen {
			return
		}
		c.busySig.Set(false)
		if err != nil {
			c.retryOp = c.loadSettings
			c.feedbackKindSig.Set(settingsFeedbackError)
			c.feedbackMsgSig.Set(err.Error())
			return
		}
		if c.dirty {
			return
		}
		var snap settingsPayload
		if decodeJSON(raw, &snap) {
			modelID, confirmClose, _ := snap.resolved()
			c.applyAuthoritative(modelID, confirmClose)
		}
		c.retryOp = nil
		if c.feedbackKindSig.Peek() == settingsFeedbackError {
			c.feedbackKindSig.Set(settingsFeedbackNone)
			c.feedbackMsgSig.Set("")
		}
	})
}

func (c *settingsController) saveDefaultModel(nextModel, prevModel string) {
	trimmed := strings.TrimSpace(nextModel)
	prevTrimmed := strings.TrimSpace(prevModel)
	c.dirty = true
	c.defaultModelSig.Set(trimmed)
	c.followMainSig.Set(trimmed == "")
	if trimmed != "" {
		c.lastCustomModelSig.Set(trimmed)
	}
	if c.view.Call == nil {
		c.feedbackKindSig.Set(settingsFeedbackSaved)
		c.feedbackMsgSig.Set("")
		return
	}

	c.opGen++
	gen := c.opGen
	c.busySig.Set(true)
	c.feedbackKindSig.Set(settingsFeedbackNone)
	c.feedbackMsgSig.Set("")

	args := marshalJSON(map[string]any{"defaultModelId": trimmed})
	c.view.Call(rpcSetDefaultModel, args, func(raw json.RawMessage, err error) {
		if !c.mounted || gen != c.opGen {
			return
		}
		c.busySig.Set(false)
		if err != nil {
			// 保存失败立即回滚本地状态并保留显式重试入口。
			c.defaultModelSig.Set(prevTrimmed)
			c.followMainSig.Set(prevTrimmed == "")
			c.retryOp = func() { c.saveDefaultModel(trimmed, prevTrimmed) }
			c.feedbackKindSig.Set(settingsFeedbackError)
			c.feedbackMsgSig.Set(err.Error())
			return
		}
		var snap settingsPayload
		if decodeJSON(raw, &snap) {
			modelID, confirmClose, hasConfirm := snap.resolved()
			c.defaultModelSig.Set(modelID)
			c.followMainSig.Set(modelID == "")
			if modelID != "" {
				c.lastCustomModelSig.Set(modelID)
			}
			if hasConfirm {
				c.confirmCloseSig.Set(confirmClose)
			}
		}
		c.retryOp = nil
		c.feedbackKindSig.Set(settingsFeedbackSaved)
		c.feedbackMsgSig.Set("")
	})
}

func (c *settingsController) saveConfirmClose(nextConfirm, prevConfirm bool) {
	c.dirty = true
	c.confirmCloseSig.Set(nextConfirm)
	if c.view.Call == nil {
		c.feedbackKindSig.Set(settingsFeedbackSaved)
		c.feedbackMsgSig.Set("")
		return
	}

	c.opGen++
	gen := c.opGen
	c.busySig.Set(true)
	c.feedbackKindSig.Set(settingsFeedbackNone)
	c.feedbackMsgSig.Set("")

	curModel := strings.TrimSpace(c.defaultModelSig.Peek())
	args := marshalJSON(map[string]any{
		"defaultModelId":  curModel,
		"confirmCloseTab": nextConfirm,
	})
	c.view.Call(rpcSetSettings, args, func(raw json.RawMessage, err error) {
		if !c.mounted || gen != c.opGen {
			return
		}
		c.busySig.Set(false)
		if err != nil {
			// 持久化失败自动回滚开关并展示可重试错误横幅。
			c.confirmCloseSig.Set(prevConfirm)
			c.retryOp = func() { c.saveConfirmClose(nextConfirm, prevConfirm) }
			c.feedbackKindSig.Set(settingsFeedbackError)
			c.feedbackMsgSig.Set(err.Error())
			return
		}
		var snap settingsPayload
		if decodeJSON(raw, &snap) {
			modelID, confirmClose, hasConfirm := snap.resolved()
			c.defaultModelSig.Set(modelID)
			c.followMainSig.Set(modelID == "")
			if hasConfirm {
				c.confirmCloseSig.Set(confirmClose)
			}
		}
		c.retryOp = nil
		c.feedbackKindSig.Set(settingsFeedbackSaved)
		c.feedbackMsgSig.Set("")
	})
}

func (c *settingsController) buildRoot() {
	inkCol := theme.ColorOf(c.r, palInk)
	mutedCol := theme.ColorOf(c.r, palMuted)
	faintCol := theme.ColorOf(c.r, palFaint)

	ui.Column().Key(c.viewKey).Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
		// 1. 跟随主会话模型开关。
		ui.Row().Key(c.viewKey+"-follow-row").Style(
			s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10),
		).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Text(textSettingsFollowMainLabel).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(inkCol),
				)
				ui.Text(textSettingsFollowMainHint).Style(
					s.FontSize(theme.FontLabel), s.TextColor(faintCol),
				)
			})
			form.Switch(c.viewKey+"-follow-sw", textSettingsFollowMainLabel, c.followMainSig, func(on bool) {
				prevModel := strings.TrimSpace(c.defaultModelSig.Peek())
				if on {
					if prevModel != "" {
						c.lastCustomModelSig.Set(prevModel)
					}
					c.saveDefaultModel("", prevModel)
					return
				}
				if savedCustom := strings.TrimSpace(c.lastCustomModelSig.Peek()); savedCustom != "" {
					c.followMainSig.Set(false)
					c.saveDefaultModel(savedCustom, prevModel)
					return
				}
				// 尚无已选自定义模型时绝不落入「关闭但无自定义模型」的无效空态：
				// 立即回弹开关至开启态并程序化展开模型选择器，待用户真正选定模型后再由 OnSelect 切为关闭态。
				c.followMainSig.Set(true)
				if c.deps.ModelPicker != nil {
					c.modelPickerOpenSig.Update(func(v uint64) uint64 { return v + 1 })
				}
			})
		})

		// 2. 默认模型选择器（经 deps.ModelPicker 按视图隔离状态）。
		ui.Row().Key(c.viewKey+"-model-row").Style(
			s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10),
		).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Text(textSettingsDefaultModelLabel).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(inkCol),
				)
				ui.Text(textSettingsDefaultModelHint).Style(
					s.FontSize(theme.FontLabel), s.TextColor(faintCol),
				)
			})
			c.buildSettingsModelControl()
		})

		// 3. 关闭标签前确认开关。
		ui.Row().Key(c.viewKey+"-confirm-row").Style(
			s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10),
		).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Text(textSettingsConfirmCloseLabel).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(inkCol),
				)
				ui.Text(textSettingsConfirmCloseHint).Style(
					s.FontSize(theme.FontLabel), s.TextColor(faintCol),
				)
			})
			form.Switch(c.viewKey+"-confirm-sw", textSettingsConfirmCloseLabel, c.confirmCloseSig, func(on bool) {
				c.saveConfirmClose(on, !on)
			})
		})

		// 4. 加载中 / 保存成功 / 错误恢复反馈区。
		c.buildFeedbackSection()

		// 5. 快捷键提示行。
		ui.Row().Key(c.viewKey+"-shortcuts").Style(
			s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10), s.Wrap(true),
			s.Padding(theme.Space8, 0, 0, 0), s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(theme.ColorOf(c.r, palLineSoft)),
		).Children(func() {
			ui.Text(textSettingsShortcutsLabel).Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.TextColor(mutedCol),
			)
			buildKeycapHint(c.r, textSettingsShortcutPanel, shortcutHint())
			buildKeycapHint(c.r, textSettingsShortcutBtw, "/btw")
		})
	})
}

func (c *settingsController) buildSettingsModelControl() {
	if c.deps.ModelPicker != nil {
		ui.DynamicOn(c.defaultModelSig.Get, func(sel string) {
			c.deps.ModelPicker(ModelPickerOptions{
				Key:                c.viewKey + "-model-picker",
				Selected:           sel,
				Width:              168,
				FollowDefaultLabel: textSettingsFollowMainLabel,
				FollowDefaultHint:  textSettingsFollowMainHint,
				Disabled:           c.busySig.Get,
				OpenNow:            c.modelPickerOpenSig,
				OnSelect: func(picked string) {
					prev := strings.TrimSpace(c.defaultModelSig.Peek())
					c.saveDefaultModel(picked, prev)
				},
			})
		})
		return
	}
	displayFn := func() string {
		if id := strings.TrimSpace(c.defaultModelSig.Get()); id != "" {
			return id
		}
		return textSettingsFollowMainLabel()
	}
	ui.Box().Key(c.viewKey+"-model-readonly").Style(
		s.Height(theme.HeightDefault), s.Padding(0, theme.Space10), s.BorderWidth(1),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		theme.StyleOf(c.r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Text(displayFn).Style(
			s.FontSize(theme.FontSmall), s.TextColor(theme.ColorOf(c.r, palMuted)), s.SingleLine(true),
		)
	})
}

func (c *settingsController) buildFeedbackSection() {
	ui.Show(c.busySig.Get, func() {
		ui.Row().Key(c.viewKey+"-saving").Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			ui.Icon(icons.RefreshCw).Style(s.Width(12), s.Height(12), s.TextColor(theme.ColorOf(c.r, palFaint)))
			ui.Text(locales.CommonLoading).Style(s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(c.r, palMuted)))
		})
	})

	ui.Show(func() bool { return c.feedbackKindSig.Get() == settingsFeedbackSaved }, func() {
		feedback.Banner(feedback.BannerSpec{
			Key:    c.viewKey + "-saved",
			Tone:   feedback.BannerSuccess,
			Icon:   icons.CheckCircle,
			Detail: textSettingsSavedNotice,
		})
	})

	ui.Show(func() bool { return c.feedbackKindSig.Get() == settingsFeedbackError }, func() {
		feedback.Banner(feedback.BannerSpec{
			Key:    c.viewKey + "-error",
			Tone:   feedback.BannerDanger,
			Icon:   icons.TriangleAlert,
			Detail: c.feedbackMsgSig.Get,
			Actions: func() {
				action.Button(action.ButtonSpec{
					Key:      c.viewKey + "-retry",
					Label:    locales.CommonRetry,
					Icon:     icons.RotateCcw,
					Tone:     action.ToneSecondary,
					Size:     action.SizeXS,
					Disabled: c.busySig.Get,
					OnClick: func() {
						if c.retryOp != nil {
							c.retryOp()
						}
					},
				})
			},
		})
	})
}

func buildKeycapHint(r ui.Reader[theme.Palette], labelFn func() string, keys string) {
	ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
		ui.Text(labelFn).Style(
			s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(r, palMuted)), s.SingleLine(true),
		)
		ui.Box().Style(
			s.Height(theme.HeightXS), s.Padding(0, theme.Space6), s.BorderWidth(1),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RXS), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			ui.Text(keys).Style(
				s.Font("monospace"), s.FontSize(theme.FontMicro),
				s.TextColor(theme.ColorOf(r, palInk)), s.SingleLine(true),
			)
		})
	})
}
