// startpage_dialogs.go 渲染零闪烁的内置浏览器起始页局部背景浮层与 Satin 极简弹窗：
// 背景设置采用浏览器区域内无黑幕轻盈毛玻璃浮层（绝不盖黑聊天区），所有内部状态走细粒度 Signal 原地更新，0 重建 0 闪烁。
package browser

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// buildBackgroundPopoverPanel 在浏览器起始页区域内部右下角弹出无黑幕轻盈毛玻璃背景设置浮层：
// 绝不遮挡左侧聊天区、绝不重挂载外框、点选预设时背后 Safari 丝绸波浪实时交叉淡入预览。
func (c *startPageController) buildBackgroundPopoverPanel(
	r ui.Reader[theme.Palette],
	uiCtx *ui.Context,
	availWFn func() float32,
) {
	c.bgPanelMountCount++
	initBg := c.snapshot().Background.Normalize()
	modeSig := ui.NewSignal(initBg.Mode)
	presetSig := ui.NewSignal(initBg.Preset)
	blurSig := ui.NewSignal(initBg.Blur)
	levelSig := ui.NewSignal(initBg.BlurLevel - 1)

	syncFromStore := func() {
		cur := c.snapshot().Background.Normalize()
		modeSig.Set(cur.Mode)
		presetSig.Set(cur.Preset)
		blurSig.Set(cur.Blur)
		levelSig.Set(cur.BlurLevel - 1)
	}

	// 入场平滑微缩淡入（150ms EasePlumeOut，ReduceMotion 瞬切，稳态 0fps）
	enterAnim := ui.NewAnimated(float32(0), ui.Animation{Duration: 150 * time.Millisecond, Ease: theme.EasePlumeOut})
	if ui.Untrack(theme.ReducedOf(r)) {
		enterAnim.Jump(1)
	} else if uiCtx != nil {
		uiCtx.Post(func() { enterAnim.Set(1) })
	} else {
		enterAnim.Jump(1)
	}

	// 仅覆盖浏览器起始页区域的透明点击关闭层（绝对零黑幕，绝不波及左侧聊天与顶栏）
	ui.Box().Key("sp-bg-popover-dismiss").Style(
		s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0), s.ZIndex(24),
		s.Background(s.Transparent),
	).OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			c.bgPanelOpenSig.Set(false)
		}
	})

	card := ui.Box().Key("sp-bg-popover-card").Role(ui.RoleDialog).Label(panelLocFn(locales.Messages.BrowserStartBgTitle)).Style(
		s.Position(s.Absolute), s.Bottom(48), s.Right(12), s.ZIndex(26),
		s.Width(func() s.Length {
			w := availWFn() - 24
			if w > 332 {
				w = 332
			}
			if w < 240 {
				w = 240
			}
			return s.Px(w)
		}),
		s.Origin(1, 1), s.Overflow(s.Clip), s.BorderWidth(0.5),
		ui.LiveOpacity(enterAnim.Get),
		ui.LivePose(func() s.Transform {
			v := enterAnim.Get()
			return s.Transform{Y: (1 - v) * 6, Scale: 0.96 + 0.04*v}
		}),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(16), s.BorderColor(cur.LineFloat), theme.PopoverShadowAttr(cur.DarkMix))
		}),
	)
	primitive.AttachBackdropBlur(card, primitive.BackdropBlurSpec{
		Level:  primitive.BlurStrong,
		Radius: primitive.RadiusDialog,
		Tint: func(cur theme.Palette) s.Color {
			return cur.Float.Alpha(theme.Lerp(0.84, 0.80, cur.DarkMix))
		},
		Fallback: func(cur theme.Palette) s.Color {
			return cur.Float.Alpha(theme.Lerp(0.95, 0.93, cur.DarkMix))
		},
	})

	type bgPresetOpt struct {
		mode   string
		preset string
		label  func(locales.Messages) string
	}
	opts := []bgPresetOpt{
		{spBgModeNone, "", locales.Messages.BrowserStartBgNone},
		{spBgModePreset, spBgPresetMist, locales.Messages.BrowserStartBgMist},
		{spBgModePreset, spBgPresetAurora, locales.Messages.BrowserStartBgAurora},
		{spBgModePreset, spBgPresetDawn, locales.Messages.BrowserStartBgDawn},
		{spBgModePreset, spBgPresetForest, locales.Messages.BrowserStartBgForest},
	}

	card.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space12), s.Gap(theme.Space12)).Children(func() {
			// 顶栏：标题 + 右侧轻量关闭按钮
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(panelLocFn(locales.Messages.BrowserStartBgTitle)).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightSemibold),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
				action.IconButton(action.IconSpec{
					Key:       "sp-bg-close",
					Icon:      icons.Close,
					Label:     panelLocFn(locales.Messages.BrowserStartArrangeDone),
					Size:      22,
					IconSize:  12,
					Radius:    999,
					NoTooltip: true,
					OnClick:   func() { c.bgPanelOpenSig.Set(false) },
				})
			})

			// 5 枚去套娃单层圆角波浪缩略图（直接以波浪圆角预览块作点击体，选中亮起 2px 强调外环）
			ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
				for _, item := range opts {
					it := item
					isSel := func() bool {
						m := modeSig.Get()
						if it.mode == spBgModeNone {
							return m == spBgModeNone
						}
						return m == spBgModePreset && presetSig.Get() == it.preset
					}
					ui.Column().Key("sp-bg-slot-"+it.mode+"-"+it.preset).Style(
						s.Grow(1), s.Basis(0), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space4),
					).Children(func() {
						primitive.ClickableBox(primitive.ClickableBoxSpec{
							Key:       "sp-bg-opt-" + it.mode + "-" + it.preset,
							Label:     panelLocFn(it.label),
							Tone:      primitive.ToneBare,
							Radius:    primitive.RadiusBtn,
							FillWidth: true,
							Height:    38,
							OnClick: func() {
								c.updateBackground(it.mode, it.preset, "", nil, 0)
								syncFromStore()
								c.bgCacheKey = ""
								c.bumpLocal()
							},
							ExtraStyle: []s.Attr{
								s.Overflow(s.Clip), theme.HoverOf(r),
								theme.StyleOf(r, func(cur theme.Palette) s.Attr {
									bw := float32(0.5)
									bc := cur.Line
									if isSel() {
										bw = 2
										bc = cur.Accent
									}
									bg := cur.Shell
									if it.mode == spBgModeNone {
										bg = cur.CardHover
									}
									return s.Of(s.BorderWidth(bw), s.BorderColor(bc), s.Background(bg))
								}),
							},
							Children: func(_ primitive.InteractiveState) {
								if it.mode == spBgModePreset {
									ui.DynamicOn(func() bool { return r.Get().DarkMix >= 0.5 }, func(dark bool) {
										if bmp := c.presetPreviewBitmap(it.preset, dark); bmp != nil {
											ui.Image(bmp).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
										}
									})
								}
							},
						})
						ui.Text(panelLocFn(it.label)).Style(
							s.FontSize(theme.FontMicro), s.SingleLine(true),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
								if isSel() {
									return cur.Accent
								}
								return cur.InkMuted
							})),
						)
					})
				}
			})

			// 背景虚化开关 + 强度三档（原地响应，0 重建外层卡片）
			ui.Show(func() bool { return modeSig.Get() != spBgModeNone }, func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
						ui.Text(panelLocFn(locales.Messages.BrowserStartBgBlurToggle)).Style(
							s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
						)
						form.Switch("sp-bg-blur-sw", panelLocFn(locales.Messages.BrowserStartBgBlurToggle), blurSig, func(on bool) {
							v := on
							c.updateBackground("", "", "", &v, 0)
							c.bgCacheKey = ""
							c.bumpLocal()
						})
					})
					ui.Show(blurSig.Get, func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space8)).Children(func() {
							ui.Text(panelLocFn(locales.Messages.BrowserStartBgBlurLevel)).Style(
								s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
							)
							m := panelLocNow()
							form.Segmented("sp-bg-blur-lvl", levelSig, []string{
								m.BrowserStartBgBlurLight(),
								m.BrowserStartBgBlurMedium(),
								m.BrowserStartBgBlurHeavy(),
							}, true, func(idx int) {
								c.updateBackground("", "", "", nil, idx+1)
								c.bgCacheKey = ""
								c.bumpLocal()
							})
						})
					})
				})
			})

			// 底部操作行：左上传本地图片、右恢复默认
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space8)).Children(func() {
				action.Button(action.ButtonSpec{
					Key:   "sp-bg-upload",
					Label: panelLocFn(locales.Messages.BrowserStartBgUpload),
					Icon:  icons.Image,
					Tone:  action.ToneSecondary,
					Size:  action.SizeXS,
					OnClick: func() {
						c.pickImageAndStore(uiCtx, "bg", panelLocNow().BrowserStartBgUpload(), func(fileName string) {
							c.updateBackground(spBgModeCustom, "", fileName, nil, 0)
							syncFromStore()
							c.bgCacheKey = ""
							c.bumpLocal()
						})
					},
				})
				action.Button(action.ButtonSpec{
					Key:   "sp-bg-reset",
					Label: panelLocFn(locales.Messages.BrowserStartBgReset),
					Tone:  action.ToneSecondary,
					Size:  action.SizeXS,
					OnClick: func() {
						c.resetBackground()
						syncFromStore()
						c.bgCacheKey = ""
						c.bumpLocal()
					},
				})
			})
		})
	})
}

// buildAppEditorDialog 渲染零闪烁 Plume Satin「添加/编辑应用」单栏表单弹窗：
// 打开期间由外层布尔 ui.Show 稳定保活，内部模式/色盘/抓取态/错误提示全走细粒度 Signal 原地刷新，0 重建 0 闪烁。
func (c *startPageController) buildAppEditorDialog(r ui.Reader[theme.Palette], uiCtx *ui.Context) {
	c.appModalMountCount++
	isEdit := c.appModal.editID != ""
	titleFn := panelLocFn(locales.Messages.BrowserStartAppAddTitle)
	if isEdit {
		titleFn = panelLocFn(locales.Messages.BrowserStartAppEditTitle)
	}
	overlay.ModalDialog(overlay.ModalDialogSpec{
		DialogKey: "sp-app-editor-dialog",
		Label:     titleFn,
		Width:     420,
		OnClose:   c.closeAppModal,
		Body: func() {
			saveApp := func() {
				rawURL := strings.TrimSpace(c.appModal.urlSig.Peek())
				name := strings.TrimSpace(c.appModal.nameSig.Peek())
				if name == "" && rawURL != "" {
					if norm, err := c.normalizeURL(rawURL); err == nil {
						name = c.deriveAppName(norm)
					}
				}
				app := StartPageAppItem{
					ID:        c.appModal.editID,
					Name:      name,
					URL:       rawURL,
					IconMode:  spModeFromIndex(c.appModal.modeSig.Peek()),
					IconText:  strings.TrimSpace(c.appModal.textSig.Peek()),
					IconColor: c.appModal.colorSig.Peek(),
					IconFile:  c.appModal.iconFileSig.Peek(),
				}
				if err := c.saveApp(app); err != nil {
					c.appModal.errSig.Set(panelLocNow().BrowserStartAppInvalid())
					return
				}
				c.closeAppModal()
				c.bumpLocal()
			}

			m := panelLocNow()
			ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space20), s.Gap(theme.Space12)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Text(titleFn).Style(
						s.FontSize(theme.FontH3), s.FontWeight(theme.WeightSemibold),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
					type previewKey struct {
						name, url, text, color, iconFile string
						modeIdx                          int
					}
					ui.DynamicOn(func() previewKey {
						return previewKey{
							name:     strings.TrimSpace(c.appModal.nameSig.Get()),
							url:      strings.TrimSpace(c.appModal.urlSig.Get()),
							text:     strings.TrimSpace(c.appModal.textSig.Get()),
							color:    c.appModal.colorSig.Get(),
							iconFile: c.appModal.iconFileSig.Get(),
							modeIdx:  c.appModal.modeSig.Get(),
						}
					}, func(pk previewKey) {
						c.renderAppIconBox(r, StartPageAppItem{
							Name:      pk.name,
							URL:       pk.url,
							IconMode:  spModeFromIndex(pk.modeIdx),
							IconText:  pk.text,
							IconColor: pk.color,
							IconFile:  pk.iconFile,
						}, 42, 11)
					})
				})

				form.Field(form.FieldSpec{
					Key:   "sp-app-url-field",
					Label: m.BrowserStartAppURLLabel(),
					Error: c.appModal.errSig.Get,
				}, func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							_, _ = form.TextField(form.TextFieldSpec{
								BoxKey:      "sp-app-url-box",
								InputKey:    "sp-app-url-in",
								Value:       c.appModal.urlSig,
								Label:       locales.BrowserStartAppURLLabel,
								Placeholder: locales.BrowserStartAppURLPlaceholder,
								PrefixIcon:  icons.Link2,
								AutoFocus:   !isEdit,
								OnChange: func(v string) {
									c.appModal.errSig.Set("")
									if !c.appModal.nameTched {
										if norm, err := c.normalizeURL(v); err == nil {
											c.appModal.nameSig.Set(c.deriveAppName(norm))
										}
									}
								},
							})
						})
						action.Button(action.ButtonSpec{
							Key: "sp-app-fetch-icon",
							Label: func() string {
								if c.appModal.fetchingSig.Get() {
									return panelLocNow().BrowserStartAppFetching()
								}
								return panelLocNow().BrowserStartAppFetchIcon()
							},
							Icon:     icons.Globe,
							Tone:     action.ToneSecondary,
							Size:     action.SizeMD,
							Disabled: c.appModal.fetchingSig.Get,
							OnClick:  func() { c.triggerFetchFavicon(uiCtx) },
						})
					})
				})

				form.Field(form.FieldSpec{
					Key:   "sp-app-name-field",
					Label: m.BrowserStartAppNameLabel(),
				}, func() {
					_, _ = form.TextField(form.TextFieldSpec{
						BoxKey:      "sp-app-name-box",
						InputKey:    "sp-app-name-in",
						Value:       c.appModal.nameSig,
						Label:       locales.BrowserStartAppNameLabel,
						Placeholder: locales.BrowserStartAppNamePlaceholder,
						PrefixIcon:  icons.Type,
						OnChange:    func(string) { c.appModal.nameTched = true },
						OnTextKey: func(k ui.TextKey) bool {
							if k.Key == ui.KeyEnter {
								saveApp()
								return true
							}
							return false
						},
					})
				})

				form.Field(form.FieldSpec{
					Key:   "sp-app-icon-field",
					Label: m.BrowserStartAppIconLabel(),
				}, func() {
					ui.Row().Style(s.Align(s.Center)).Children(func() {
						form.Segmented("sp-app-icon-mode", c.appModal.modeSig, []string{
							m.BrowserStartAppIconAuto(),
							m.BrowserStartAppIconText(),
							m.BrowserStartAppIconUpload(),
						}, true)
					})
				})

				ui.Show(func() bool { return c.appModal.modeSig.Get() == 1 }, func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(88)).Children(func() {
							_, _ = form.TextField(form.TextFieldSpec{
								BoxKey:      "sp-app-icontext-box",
								InputKey:    "sp-app-icontext-in",
								Value:       c.appModal.textSig,
								Label:       locales.BrowserStartAppIconTextLabel,
								Placeholder: locales.BrowserStartAppIconTextPlaceholder,
							})
						})
						ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
							for _, key := range c.iconColors() {
								colKey := key
								isSel := func() bool { return c.appModal.colorSig.Get() == colKey }
								primitive.ClickableBox(primitive.ClickableBoxSpec{
									Key:     "sp-app-color-" + colKey,
									Label:   func() string { return colKey },
									Tone:    primitive.ToneBare,
									Radius:  primitive.RadiusPill,
									Width:   24,
									Height:  24,
									Align:   s.Center,
									Justify: s.Center,
									OnClick: func() { c.appModal.colorSig.Set(colKey) },
									ExtraStyle: []s.Attr{
										s.BorderWidth(1.5),
										theme.StyleOf(r, func(cur theme.Palette) s.Attr {
											pair := resolveStartPageIconSwatch(cur, colKey)
											bc := s.Transparent
											if isSel() {
												bc = pair.bg
											}
											return s.Of(s.BorderColor(bc))
										}),
									},
									Children: func(_ primitive.InteractiveState) {
										ui.Box().Style(
											s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center),
											theme.StyleOf(r, func(cur theme.Palette) s.Attr {
												pair := resolveStartPageIconSwatch(cur, colKey)
												return s.Of(s.Radius(cur.RPill), s.Background(pair.bg))
											}),
										).Children(func() {
											ui.Show(isSel, func() {
												ui.Icon(icons.CheckBold).Style(
													s.Width(10), s.Height(10),
													s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
														return resolveStartPageIconSwatch(cur, colKey).fg
													})),
												)
											})
										})
									},
								})
							}
						})
					})
				})

				ui.Show(func() bool { return c.appModal.modeSig.Get() == 2 }, func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Start)).Children(func() {
						action.Button(action.ButtonSpec{
							Key:   "sp-app-upload-img",
							Label: panelLocFn(locales.Messages.BrowserStartAppUploadBtn),
							Icon:  icons.Image,
							Tone:  action.ToneSecondary,
							Size:  action.SizeSM,
							OnClick: func() {
								c.pickImageAndStore(uiCtx, "icons", panelLocNow().BrowserStartAppUploadBtn(), func(fileName string) {
									delete(c.iconMissing, fileName)
									delete(c.iconCache, fileName)
									c.appModal.iconFileSig.Set(fileName)
									c.appModal.modeSig.Set(2)
								})
							},
						})
					})
				})

				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Padding(theme.Space4, 0, 0, 0)).Children(func() {
					if isEdit {
						editID := c.appModal.editID
						editName := strings.TrimSpace(c.appModal.nameSig.Peek())
						action.Button(action.ButtonSpec{
							Key:   "sp-app-edit-delete",
							Label: panelLocFn(locales.Messages.CommonDelete),
							Icon:  icons.Trash2,
							Tone:  action.ToneGhost,
							Size:  action.SizeSM,
							OnClick: func() {
								c.closeAppModal()
								c.delConfirm = spDeleteConfirmState{appID: editID, appName: editName}
								c.delConfirmOpenSig.Set(true)
							},
						})
					} else {
						ui.Box()
					}
					ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
						action.Button(action.ButtonSpec{
							Key:     "sp-app-cancel",
							Label:   panelLocFn(locales.Messages.CommonCancel),
							Tone:    action.ToneSecondary,
							Size:    action.SizeSM,
							OnClick: c.closeAppModal,
						})
						action.Button(action.ButtonSpec{
							Key:     "sp-app-save",
							Label:   panelLocFn(locales.Messages.CommonSave),
							Tone:    action.TonePrimary,
							Size:    action.SizeSM,
							OnClick: saveApp,
						})
					})
				})
			})
		},
	})
}

func (c *startPageController) buildAddEngineDialog(r ui.Reader[theme.Palette]) {
	c.engineModalMountCount++
	overlay.ModalDialog(overlay.ModalDialogSpec{
		DialogKey: "sp-add-engine-dialog",
		Label:     panelLocFn(locales.Messages.BrowserStartEngineAddTitle),
		Width:     400,
		OnClose:   c.closeAddEngineModal,
		Body: func() {
			submit := func() {
				name := strings.TrimSpace(c.engineModal.nameSig.Peek())
				tmpl := strings.TrimSpace(c.engineModal.urlSig.Peek())
				if err := c.addSearchEngine(name, tmpl); err != nil {
					c.engineModal.errSig.Set(panelLocNow().BrowserStartEngineInvalid())
					return
				}
				c.closeAddEngineModal()
				c.bumpEngineChanged()
			}

			m := panelLocNow()
			ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space20), s.Gap(theme.Space12)).Children(func() {
				ui.Text(panelLocFn(locales.Messages.BrowserStartEngineAddTitle)).Style(
					s.FontSize(theme.FontH3), s.FontWeight(theme.WeightSemibold),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
				form.Field(form.FieldSpec{
					Key:   "sp-eng-name-field",
					Label: m.BrowserStartEngineNameLabel(),
				}, func() {
					_, _ = form.TextField(form.TextFieldSpec{
						BoxKey:      "sp-eng-name-box",
						InputKey:    "sp-eng-name-in",
						Value:       c.engineModal.nameSig,
						Label:       locales.BrowserStartEngineNameLabel,
						Placeholder: locales.BrowserStartEngineNamePlaceholder,
						AutoFocus:   true,
					})
				})
				form.Field(form.FieldSpec{
					Key:   "sp-eng-url-field",
					Label: m.BrowserStartEngineURLTitle(),
					Hint:  m.BrowserStartEngineURLHint(),
					Error: c.engineModal.errSig.Get,
				}, func() {
					_, _ = form.TextField(form.TextFieldSpec{
						BoxKey:      "sp-eng-url-box",
						InputKey:    "sp-eng-url-in",
						Value:       c.engineModal.urlSig,
						Label:       locales.BrowserStartEngineURLTitle,
						Placeholder: locales.BrowserStartEngineURLPlaceholder,
						OnTextKey: func(k ui.TextKey) bool {
							if k.Key == ui.KeyEnter {
								submit()
								return true
							}
							return false
						},
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(theme.Space8)).Children(func() {
					action.Button(action.ButtonSpec{
						Key:     "sp-eng-cancel",
						Label:   panelLocFn(locales.Messages.CommonCancel),
						Tone:    action.ToneSecondary,
						Size:    action.SizeSM,
						OnClick: c.closeAddEngineModal,
					})
					action.Button(action.ButtonSpec{
						Key:     "sp-eng-save",
						Label:   panelLocFn(locales.Messages.CommonSave),
						Tone:    action.TonePrimary,
						Size:    action.SizeSM,
						OnClick: submit,
					})
				})
			})
		},
	})
}
