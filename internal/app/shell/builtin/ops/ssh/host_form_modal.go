// host_form_modal.go 实现侧边栏单条主机行（含悬停操作组与分组归类）及新建/编辑主机模态表单弹窗（密码绝不回显）。
package ssh

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/ssh"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type hostFormModal struct {
	EditingID string // 空表示新建；编辑时 Password 留空保持原密码不回显
	Name      string
	Group     string
	Address   string
	Port      string
	User      string
	Password  string
	Tags      string
	Notes     string
	Favorite  bool
	ErrText   string
}

func (p *Plugin) groupHostsForSidebar(hosts []domain.PublicHost, query string, m locales.Messages) []hostSection {
	if strings.TrimSpace(query) != "" {
		return []hostSection{{
			Key:         sshSecSearch,
			Title:       fmt.Sprintf("%s (%d)", m.SshHostsTitle(), len(hosts)),
			Collapsible: false,
			Hosts:       hosts,
		}}
	}
	var pinned, ungrouped []domain.PublicHost
	byGroup := map[string][]domain.PublicHost{}
	var groupOrder []string
	for _, h := range hosts {
		if h.Favorite {
			pinned = append(pinned, h)
			continue
		}
		g := strings.TrimSpace(h.Group)
		if g == "" {
			ungrouped = append(ungrouped, h)
			continue
		}
		if _, ok := byGroup[g]; !ok {
			groupOrder = append(groupOrder, g)
		}
		byGroup[g] = append(byGroup[g], h)
	}
	var out []hostSection
	if len(pinned) > 0 {
		out = append(out, hostSection{Key: sshSecPinned, Title: m.SidebarSectionPinned(), Collapsible: true, Hosts: pinned})
	}
	for _, g := range groupOrder {
		out = append(out, hostSection{Key: "grp-" + g, Title: g, GroupToAdd: g, Collapsible: true, Hosts: byGroup[g]})
	}
	if len(ungrouped) > 0 {
		title := m.SshHostsTitle()
		if len(groupOrder) > 0 {
			title = "未分组"
		}
		out = append(out, hostSection{Key: sshSecUngrouped, Title: title, Collapsible: true, Hosts: ungrouped})
	}
	return out
}

func (p *Plugin) buildSidebarHostRow(
	m locales.Messages,
	kp, hostID string,
	snapMemo *ui.Memo[*sidebarHostsSnap],
) {
	c := ui.Current()
	r := theme.Reader()
	rowKey := kp + "ssh-host-row-" + hostID
	readHost := func() domain.PublicHost { return snapMemo.Get().ByID[hostID] }
	peekHost := func() domain.PublicHost { return snapMemo.Peek().ByID[hostID] }
	isConnected := p.tabsBool(func() bool { return p.isHostConnected(hostID) })
	isActive := p.tabsBool(func() bool { return p.isHostActiveTab(hostID) })

	hoveredSig := ui.NewSignal(false)
	pressedSig := ui.NewSignal(false)
	var shell ui.Element
	revealMemo := ui.NewMemo(func() bool {
		return hoveredSig.Get() || (shell.Valid() && shell.FocusWithin())
	})

	shell = ui.Box().Key(rowKey).Ref(&shell).Style(
		s.Width(s.Fill),
		s.Dynamic(func() s.Attr {
			cur := r.Get()
			hov := hoveredSig.Get()
			act := isActive()
			bg := s.Transparent
			switch {
			case pressedSig.Get():
				bg = cur.Elevated
			case act && hov:
				bg = cur.Ink.Alpha(theme.Lerp(0.085, 0.14, cur.DarkMix))
			case act:
				bg = cur.Ink.Alpha(theme.Lerp(0.06, 0.11, cur.DarkMix))
			case hov:
				bg = cur.CardHover
			}
			return s.Of(s.Radius(cur.RBtn), s.Background(bg))
		}),
		theme.HoverOf(r),
	)
	shell.OnHover(func(in bool) { hoveredSig.Set(in) })

	shell.Children(func() {
		mainBtn := action.RowSurface(primitive.ClickableBoxSpec{
			Key:              rowKey + "-btn",
			Label:            func() string { return readHost().Name },
			Tooltip:          func() string { return formatHostRowTooltip(readHost()) },
			TooltipPlacement: theme.TooltipRight,
			Tone:             primitive.ToneBare,
			Radius:           primitive.RadiusBtn,
			ExtraStyle: []s.Attr{
				s.Dynamic(func() s.Attr {
					rightPad := float32(8)
					if revealMemo.Get() {
						// 3 颗 22px 悬停操作按钮 + 间距，防与主机名/地址叠字。
						rightPad = 78
					}
					return s.Padding(6, rightPad, 6, 10)
				}),
				theme.LivePressMotion(),
			},
			OnClick: func() {
				if !p.focusConnectedHostTab(hostID) {
					p.connectHostAsync(hostID)
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Box().Style(
						s.Width(7), s.Height(7), s.Radius(3.5), s.NoShrink(true),
						s.Dynamic(func() s.Attr {
							cur := r.Get()
							if isConnected() {
								return s.Of(s.Background(cur.Ok), s.BorderWidth(0))
							}
							return s.Of(s.Background(s.Transparent), s.BorderWidth(1.2), s.BorderColor(cur.InkFaint.Alpha(0.55)))
						}),
					)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
							ui.Text(func() string { return readHost().Name }).Style(
								s.FontSize(13.5), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
								s.Dynamic(func() s.Attr {
									cur := r.Get()
									w := theme.WeightRegular
									if isActive() {
										w = theme.WeightMedium
									}
									return s.Of(s.FontWeight(w), s.TextColor(cur.Ink))
								}),
							)
							ui.Show(func() bool { return readHost().Favorite && !revealMemo.Get() }, func() {
								ui.Icon(icons.StarFilled).Style(
									s.Width(10.5), s.Height(10.5), s.NoShrink(true),
									s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning.Alpha(0.85) })),
								)
							})
						})
						ui.Text(func() string {
							item := readHost()
							baseSub := fmt.Sprintf("%s@%s", item.User, item.Endpoint())
							if !revealMemo.Get() && len(item.Tags) > 0 {
								return baseSub + " · " + item.Tags[0]
							}
							return baseSub
						}).Style(
							s.FontSize(11.5), s.SingleLine(true), s.MinWidth(0),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
						)
					})
				})
			},
		})
		mainBtn.OnPress(func(down bool) { pressedSig.Set(down) })

		ui.Show(revealMemo, func() {
			theme.ApplyMotion(
				ui.Row().Key(rowKey+"-hover-actions").Style(
					s.Position(s.Absolute), s.Right(6), s.Top(0), s.Bottom(0), s.Align(s.Center), s.Gap(2),
				),
				anim.HoverRevealTransition(),
			).Children(func() {
				connLbl := func() string {
					if isConnected() {
						return "新建连接"
					}
					return liveMessages(c, m).SshHostConnect()
				}
				action.IconButton(action.IconSpec{
					Key:      kp + "ssh-conn-" + hostID,
					Icon:     icons.Terminal,
					Label:    connLbl,
					Tooltip:  connLbl,
					Size:     22,
					IconSize: 13,
					OnClick:  func() { p.connectHostAsync(hostID) },
				})
				starLbl := func() string {
					if readHost().Favorite {
						return "取消收藏"
					}
					return "收藏"
				}
				ui.DynamicOn(func() bool { return readHost().Favorite }, func(fav bool) {
					starIcon := icons.Star
					if fav {
						starIcon = icons.StarFilled
					}
					action.IconButton(action.IconSpec{
						Key:      kp + "ssh-star-" + hostID,
						Icon:     starIcon,
						Label:    starLbl,
						Tooltip:  starLbl,
						Size:     22,
						IconSize: 13,
						Active:   func() bool { return fav },
						OnClick: func() {
							if st := p.Store(); st != nil {
								_, _ = st.ToggleFavorite(hostID)
								p.notifyHosts()
							}
						},
					})
				})
				editLbl := func() string { return liveMessages(c, m).SshHostEditTitle() }
				action.IconButton(action.IconSpec{
					Key:      kp + "ssh-edit-" + hostID,
					Icon:     icons.Pencil,
					Label:    editLbl,
					Tooltip:  editLbl,
					Size:     22,
					IconSize: 13,
					OnClick:  func() { p.openEditHostModal(peekHost()) },
				})
			})
		})
	})
}

func formatHostRowTooltip(item domain.PublicHost) string {
	tip := fmt.Sprintf("%s@%s", item.User, item.Endpoint())
	if item.Group != "" {
		tip += " · " + item.Group
	}
	if len(item.Tags) > 0 {
		tip += " [" + strings.Join(item.Tags, ", ") + "]"
	}
	if item.Notes != "" {
		tip += "\n" + item.Notes
	}
	return tip
}

// buildPasswordTextField 渲染与 form.TextField 同源外观的密码掩码输入框，严格调用 .Password(true) 阻止回显与复制。
func buildPasswordTextField(inputKey string, val *ui.Signal[string], label, placeholder string, onChange func(string)) {
	r := theme.Reader()
	ui.Row().Key(inputKey+"-box").Style(
		s.Width(s.Fill), s.Height(theme.HeightDefault), s.Padding(0, theme.Space8), s.Gap(theme.Space6),
		s.BorderWidth(1), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.Line),
				s.Hover(s.BorderColor(cur.InkFaint.Alpha(0.55))),
				s.FocusWithin(s.BorderColor(cur.InkFaint.Alpha(0.55))),
			)
		}),
		theme.HoverWithOf(r, motion.FieldFocusSpec()),
	).Children(func() {
		ti := ui.TextInputBase(val).Placeholder(placeholder).Password(true)
		if onChange != nil {
			ti.OnChange(func() { onChange(val.Peek()) })
		}
		ti.Key(inputKey).Label(label).Style(
			s.FontSize(theme.FontControl), s.Grow(1), s.MinWidth(0),
			s.PlaceholderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		).ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
	})
}

func (p *Plugin) buildHostFormModal(m locales.Messages) {
	d := p.hostModal
	if d == nil {
		return
	}
	c := ui.Current()
	r := theme.Reader()
	nameSig, addrSig, portSig := ui.NewSignal(d.Name), ui.NewSignal(d.Address), ui.NewSignal(d.Port)
	userSig, pwdSig := ui.NewSignal(d.User), ui.NewSignal(d.Password)
	groupSig, tagsSig, notesSig := ui.NewSignal(d.Group), ui.NewSignal(d.Tags), ui.NewSignal(d.Notes)
	errSig := ui.NewSignal(d.ErrText)
	closeFn := func() { p.closeHostModal() }

	render := func(lm locales.Messages) {
		title := lm.SshHostNewTitle()
		if d.EditingID != "" {
			title = lm.SshHostEditTitle()
		}
		addField := func(key string, sig *ui.Signal[string], dst *string, label, placeholder string) ui.Element {
			box, _ := form.TextField(form.TextFieldSpec{
				InputKey:    key,
				Value:       sig,
				Label:       func() string { return label },
				Placeholder: func() string { return placeholder },
				OnChange:    func(v string) { *dst = v },
			})
			return box
		}
		overlay.ModalDialog(overlay.ModalDialogSpec{
			DialogKey: "ssh-host-form-dialog",
			Label:     func() string { return title },
			Width:     460,
			OnClose:   closeFn,
			Body: func() {
				ui.Column().Key("ssh-host-form-body").Style(s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space10)).Children(func() {
					ui.Text(title).Style(
						s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
					addField("ssh-f-name", nameSig, &d.Name, lm.SshHostFieldName(), lm.SshHostFieldName())
					ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
						addField("ssh-f-addr", addrSig, &d.Address, lm.SshHostFieldAddress(), "10.0.0.10").Style(s.Grow(3), s.MinWidth(0))
						addField("ssh-f-port", portSig, &d.Port, lm.SshHostFieldPort(), "22").Style(s.Grow(1), s.MinWidth(68))
					})
					addField("ssh-f-user", userSig, &d.User, lm.SshHostFieldUser(), "root")

					// 密码输入：严格调用 .Password(true) 掩码，编辑已有主机时绝不回显旧密码。
					pwdPh := lm.SshHostFieldPassword()
					if d.EditingID != "" {
						pwdPh = lm.SshHostPasswordKeepHint()
					}
					buildPasswordTextField("ssh-f-pwd", pwdSig, lm.SshHostFieldPassword(), pwdPh, func(v string) { d.Password = v })

					ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
						addField("ssh-f-group", groupSig, &d.Group, lm.SshHostFieldGroup(), lm.SshHostFieldGroup()).Style(s.Grow(1), s.MinWidth(0))
						addField("ssh-f-tags", tagsSig, &d.Tags, lm.SshHostFieldTags(), "web, prod").Style(s.Grow(1), s.MinWidth(0))
					})
					addField("ssh-f-notes", notesSig, &d.Notes, lm.SshHostFieldNotes(), lm.SshHostFieldNotes())
					ui.Show(func() bool { return errSig.Get() != "" }, func() {
						ui.Text(errSig).Style(
							s.FontSize(theme.FontCaption),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
						)
					})

					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.Padding(theme.Space6, 0, 0, 0)).Children(func() {
						if d.EditingID != "" {
							overlay.DialogActionButton("ssh-host-del", lm.SshHostDelete(), overlay.DialogToneDanger, false, func() {
								if st := p.Store(); st != nil {
									_ = st.Delete(d.EditingID)
								}
								p.hostModal = nil
								p.notifyModals()
								p.notifyHosts()
							})
						}
						ui.Box().Style(s.Grow(1))
						overlay.DialogActionButton("ssh-host-cancel", lm.CommonCancel(), overlay.DialogToneSecondary, false, closeFn)
						overlay.DialogActionButton("ssh-host-save", lm.SshHostSave(), overlay.DialogTonePrimary, false, func() {
							port, err := strconv.Atoi(strings.TrimSpace(d.Port))
							if err != nil || port < 1 || port > 65535 {
								d.ErrText = "端口须为 1-65535"
								errSig.Set(d.ErrText)
								return
							}
							st := p.Store()
							if st == nil {
								return
							}
							if _, uerr := st.Upsert(domain.HostInput{
								ID: d.EditingID, Name: d.Name, Group: d.Group, Address: d.Address,
								Port: port, User: d.User, Password: d.Password,
								Tags: strings.Split(d.Tags, ","), Favorite: d.Favorite, Notes: d.Notes,
							}); uerr != nil {
								d.ErrText = uerr.Error()
								errSig.Set(d.ErrText)
								return
							}
							p.hostModal = nil
							p.notifyModals()
							p.notifyHosts()
						})
					})
				})
			},
		})
	}
	if c != nil {
		ui.DynamicOn(c.Locale, func(loc string) { render(locales.In(loc)) })
		return
	}
	render(m)
}
