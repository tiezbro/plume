// rich_diff_view.go 实现零业务依赖的通用差异工作台（diff_workspace）L2 原生虚拟化渲染原语，
// 核心入口为 ComputeVirtualListWindow 与 RenderDiffWorkspace。
package pluginsurface

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// DiffWorkspaceBadgeSpec 描述差异工作台条目、详情头或检查项的语义徽章。
type DiffWorkspaceBadgeSpec struct{ Text, Tone string }

// DiffWorkspaceActionSpec 描述差异工作台详情头的受控动作按钮规格。
type DiffWorkspaceActionSpec struct {
	ID, Label, Icon, Tone, Style string
	Disabled, RequiresBody       bool
}

// DiffWorkspaceListRowSpec 描述左侧虚拟列表中单条变更条目的展示摘要。
type DiffWorkspaceListRowSpec struct {
	ID, Title, Subtitle, Repo, State, Author string
	Number, Added, Removed                   int
	Unread                                   bool
	Badges                                   []DiffWorkspaceBadgeSpec
}

// DiffWorkspaceFileRowSpec 描述右侧代码变更手风琴流中单个文件的元信息与展开态。
type DiffWorkspaceFileRowSpec struct {
	Path, Status   string
	Added, Removed int
	Open           bool
}

// DiffWorkspaceDetailSpec 描述右侧详情区的头信息、检查/评论摘要与变更文件列表。
type DiffWorkspaceDetailSpec struct {
	Item                           DiffWorkspaceListRowSpec
	BranchHead, BranchBase         string
	Body, UntrustedHint, ErrorText string
	Untrusted, Loading             bool
	TotalFiles                     int
	Files                          []DiffWorkspaceFileRowSpec
	Checks                         []DiffWorkspaceBadgeSpec
	Comments                       []string
	Actions                        []DiffWorkspaceActionSpec
}

// DiffWorkspaceViewSpec 描述通用差异工作台（左侧虚拟列表 + 右侧详情头与按需手风琴文件流）的全部渲染输入与回调。
type DiffWorkspaceViewSpec struct {
	Key, Title                               string
	SearchQuery                              *ui.Signal[string]
	SearchPlaceholder, EmptyTitle, EmptyHint func() string
	SelectHint, UntrustedBanner, FilesTitle  func() string
	Filters                                  func() []string
	ActiveFilter, ListError, SelectedID      func() string
	Items                                    func() []DiffWorkspaceListRowSpec
	ListLoading                              func() bool
	Detail                                   func() *DiffWorkspaceDetailSpec
	ListScrollState, FilesScrollState        *ui.ScrollState
	ItemHeight, FileRowHeight                float32
	Overscan                                 int
	OnSearchChange, OnFilterChange, OnSelect func(string)
	OnRefresh, OnOpenSettings                func()
	OnAction                                 func(itemID, actionID, body string)
	OnToggleFile                             func(itemID, filePath string)
	RenderFileBody                           func(filePath string, open bool)
}

type virtualListWindow struct {
	startIdx, endIdx  int
	topPad, bottomPad float32
}

type virtualListSlot struct {
	idx      int
	key, sig string
}

type diffDetailStageKey struct {
	itemID, errText    string
	hasDetail, loading bool
}

var richExtraIcons = map[string]*ui.SVG{
	"bot": icons.Sparkles, "check": icons.Check, "approve": icons.Check, "copy": icons.Copy,
	"comment": icons.MessageSquare, "message": icons.MessageSquare, "message-square": icons.MessageSquare,
	"external": icons.ExternalLink, "external-link": icons.ExternalLink, "arrow-up-right": icons.ExternalLink,
	"eye": icons.Eye, "read": icons.Eye, "eye-off": icons.EyeOff, "unread": icons.EyeOff,
	"refresh": icons.RefreshCw, "refresh-cw": icons.RefreshCw, "pencil": icons.Pencil,
	"edit": icons.Pencil, "annotate": icons.Pencil, "paperclip": icons.Paperclip, "attach": icons.Paperclip,
}

// ComputeVirtualListWindow 根据条目总数、定高行高、滚动偏移、视口高度与缓冲行数计算 O(visible) 虚拟窗口。
// 返回半开区间 [startIdx, endIdx) 与上下占位留白高度，保证 topPad + visibleH + bottomPad == total * itemH。
func ComputeVirtualListWindow(
	total int, itemH, scrollY, viewportH float32, overscan int,
) (startIdx, endIdx int, topPad, bottomPad float32) {
	if total <= 0 || isInvalidPositive(itemH) {
		return 0, 0, 0, 0
	}
	overscan, viewportH = max(0, overscan), positiveOrDefault(viewportH, itemH)
	clampedY := min(max(float32(0), float32(total)*itemH-viewportH), clampNonNegFloat(scrollY))
	startIdx = max(0, int(math.Floor(float64(clampedY)/float64(itemH)))-overscan)
	endIdx = min(total, max(startIdx, int(math.Ceil(float64(clampedY+viewportH)/float64(itemH)))+overscan))
	return startIdx, endIdx, float32(startIdx) * itemH, float32(total-endIdx) * itemH
}

// RenderDiffWorkspace 渲染通用差异工作台（左侧虚拟列表 + 右侧详情头、外部内容横幅、动作栏、检查/评论摘要与虚拟文件流）。
func RenderDiffWorkspace(spec DiffWorkspaceViewSpec) {
	r := theme.Reader()
	spec.Key = firstNonEmptyStrVal(spec.Key, "rich-diff-ws")
	spec.ItemHeight = positiveOrDefault(spec.ItemHeight, 68)
	spec.FileRowHeight = positiveOrDefault(spec.FileRowHeight, 36)
	if spec.Overscan <= 0 {
		spec.Overscan = 3
	}
	spec.ListScrollState, spec.FilesScrollState = orNewScroll(spec.ListScrollState), orNewScroll(spec.FilesScrollState)
	if spec.SearchQuery == nil {
		spec.SearchQuery = ui.NewSignal("")
	}
	ui.Row().Key(spec.Key).Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip), s.Background(theme.ColorOf(r, colorShell)),
	).Children(func() {
		renderDiffSidebar(r, spec)
		renderDiffDetailPane(r, spec)
	})
}

func renderVirtualList[T any](
	key string, scroll *ui.ScrollState, hostSize ui.Reader[ui.Size], itemH float32, overscan int,
	readItems func() []T, slotOf func(int, T) virtualListSlot, renderItem func(int, T),
) {
	winMemo := ui.NewMemo(func() virtualListWindow {
		vh := positiveOrDefault(hostSize.Get().Height, 600)
		stIdx, enIdx, tp, bp := ComputeVirtualListWindow(len(readItems()), itemH, scroll.Y(), vh, overscan)
		return virtualListWindow{startIdx: stIdx, endIdx: enIdx, topPad: tp, bottomPad: bp}
	})
	slotMemo := ui.NewMemoFunc(func() []virtualListSlot {
		items, win := readItems(), winMemo.Get()
		if win.startIdx >= win.endIdx || win.startIdx >= len(items) {
			return nil
		}
		end := min(win.endIdx, len(items))
		slots := make([]virtualListSlot, 0, end-win.startIdx)
		for i := win.startIdx; i < end; i++ {
			slots = append(slots, slotOf(i, items[i]))
		}
		return slots
	}, slices.Equal)
	layout.NativeScroll(key+"-scroll", scroll, layout.NativeScrollOptions{ShowBarOnHover: true}, func() {
		topH := func() s.Length { return s.Px(winMemo.Get().topPad) }
		botH := func() s.Length { return s.Px(winMemo.Get().bottomPad) }
		ui.Box().Key(key+"-top").Style(s.Width(s.Fill), s.NoShrink(true), s.Height(topH))
		ui.For(slotMemo, func(sl virtualListSlot) string { return sl.key }, func(sl virtualListSlot) {
			if items := ui.Untrack(readItems); sl.idx >= 0 && sl.idx < len(items) {
				renderItem(sl.idx, items[sl.idx])
			}
		})
		ui.Box().Key(key+"-bot").Style(s.Width(s.Fill), s.NoShrink(true), s.Height(botH))
	})
}

func renderDiffSidebar(r ui.Reader[theme.Palette], spec DiffWorkspaceViewSpec) {
	key := spec.Key
	readItems, readSel := safeReader(spec.Items), safeReader(spec.SelectedID)
	readFilters, readActive := safeReader(spec.Filters), safeReader(spec.ActiveFilter)
	readLoading, readErr := safeReader(spec.ListLoading), safeReader(spec.ListError)
	ui.Column().Key(key+"-sidebar").Style(
		s.Width(312), s.NoShrink(true), s.Height(s.Fill), s.BorderWidth(0, 1, 0, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Of(s.Background(cur.Sidebar), s.BorderColor(cur.LineSoft)) }),
	).Children(func() {
		ui.Column().Key(key+"-side-hdr").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space10, theme.Space12), s.Gap(theme.Space8),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(r, colorLineSoft)),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				richGrowText(r, firstNonEmptyStrVal(spec.Title, "Diff Workspace"), theme.FontTitle, theme.WeightSemibold, colorInk)
				if spec.OnRefresh != nil {
					richSmallIconBtn(key+"-refresh", icons.RefreshCw, textFnOr(nil, "Refresh"), spec.OnRefresh)
				}
				if spec.OnOpenSettings != nil {
					richSmallIconBtn(key+"-settings", icons.Settings, textFnOr(nil, "Settings"), spec.OnOpenSettings)
				}
			})
			form.TextField(form.TextFieldSpec{
				BoxKey: key + "-search-box", InputKey: key + "-search-in", ClearKey: key + "-search-clr",
				Value: spec.SearchQuery, Label: spec.SearchPlaceholder, Placeholder: spec.SearchPlaceholder,
				PrefixIcon: icons.Search, Height: theme.HeightMD, CardBg: true, Clearable: true, OnChange: spec.OnSearchChange,
			})
			filterMemo := ui.NewMemoFunc(readFilters, slices.Equal)
			ui.Show(func() bool { return len(filterMemo.Get()) > 0 }, func() {
				richWrapRow(key+"-filters", theme.Space4, func() {
					ui.For(filterMemo, func(f string) string { return f }, func(f string) {
						name := f
						action.Chip(action.ChipSpec{
							Key: key + "-flt-" + name, Label: name, Height: theme.HeightXS, FontSize: theme.FontLabel,
							Accent: true, Selected: func() bool { return readActive() == name },
							OnClick: func() { callStr(spec.OnFilterChange, name) },
						})
					})
				})
			})
		})
		host := ui.Column().Key(key+"-list-host").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip))
		// 构建期单次绑定测量信号，防止滚动闭包内重复分配。
		hostSize := host.Size()
		host.Children(func() {
			ui.Show(func() bool { return readErr() != "" }, func() {
				ui.Text(readErr).Key(key+"-list-err").Style(
					s.Width(s.Fill), s.Padding(theme.Space8, theme.Space12),
					s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorDanger)),
				)
			})
			ui.Show(func() bool { return len(readItems()) > 0 }, func() {
				renderVirtualList(key+"-list", spec.ListScrollState, hostSize, spec.ItemHeight, spec.Overscan, readItems,
					func(i int, row DiffWorkspaceListRowSpec) virtualListSlot {
						return virtualListSlot{idx: i, key: row.ID, sig: diffListRowSignature(row)}
					},
					func(_ int, row DiffWorkspaceListRowSpec) {
						renderDiffListRow(r, key, row, spec.ItemHeight, readSel, spec.OnSelect)
					},
				)
			}, func() {
				renderRichEmptyBox(r, key+"-list-empty", icons.GitPullRequest,
					func() string { return loadingOrText(readLoading(), spec.EmptyTitle, "No items") },
					func() string { return loadingOrText(readLoading(), spec.EmptyHint, "") })
			})
		})
	})
}

func renderDiffListRow(
	r ui.Reader[theme.Palette], key string, row DiffWorkspaceListRowSpec,
	itemH float32, readSel func() string, onSelect func(string),
) {
	rowID := row.ID
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key: key + "-row-" + rowID, Label: func() string { return row.Title },
		Tone: primitive.ToneGhost, Radius: primitive.RadiusNone, FillWidth: true, Height: itemH,
		Padding: s.Padding(theme.Space8, theme.Space12), Selected: func() bool { return readSel() == rowID },
		ExtraStyle: []s.Attr{s.NoShrink(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(r, colorLineSoft))},
		OnClick:    func() { callStr(onSelect, rowID) },
		Children: func(_ primitive.InteractiveState) {
			ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space4), s.Justify(s.Center)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					if row.Unread {
						ui.Box().Key(key+"-unread-"+rowID).Style(
							s.Width(7), s.Height(7), s.Radius(4), s.NoShrink(true), s.Background(theme.ColorOf(r, colorAccent)),
						)
					}
					richGrowText(r, row.Title, theme.FontSmall, theme.WeightMedium, colorInk)
					renderDiffDeltaCompact(row.Added, row.Removed)
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					richGrowText(r, formatDiffMeta(row, "", ""), theme.FontLabel, theme.WeightRegular, colorInkFaint)
					for i, b := range row.Badges[:min(len(row.Badges), 4)] {
						if txt := strings.TrimSpace(b.Text); txt != "" {
							richMicroBadge(fmt.Sprintf("%s-rb-%s-%d", key, rowID, i), txt, b.Tone, false)
						}
					}
				})
			})
		},
	})
}

func renderDiffDetailPane(r ui.Reader[theme.Palette], spec DiffWorkspaceViewSpec) {
	key := spec.Key
	readDetail, readSel := safeReader(spec.Detail), safeReader(spec.SelectedID)
	stageMemo := ui.NewMemo(func() diffDetailStageKey {
		if d := readDetail(); d != nil {
			return diffDetailStageKey{itemID: d.Item.ID, hasDetail: true, loading: d.Loading, errText: d.ErrorText}
		}
		return diffDetailStageKey{itemID: readSel()}
	})
	ui.Column().Key(key+"-detail").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
		ui.DynamicOn(stageMemo.Get, func(st diffDetailStageKey) {
			if st.errText != "" || !st.hasDetail {
				renderRichEmptyBox(r, key+"-detail-msg", icons.FileDiff, func() string {
					if st.errText != "" {
						return st.errText
					}
					return loadingOrText(st.loading, spec.SelectHint, "Select an item")
				}, nil)
				return
			}
			renderDiffDetailHeader(r, spec, readDetail)
			renderDiffFilesVirtualStream(r, spec, readDetail)
		})
	})
}

func renderDiffDetailHeader(r ui.Reader[theme.Palette], spec DiffWorkspaceViewSpec, readDetail func() *DiffWorkspaceDetailSpec) {
	key := spec.Key
	commentActSig, commentTxtSig := ui.NewSignal(""), ui.NewSignal("")
	sigMemo := ui.NewMemo(func() string {
		if d := readDetail(); d != nil {
			return diffDetailHeaderSignature(d)
		}
		return ""
	})
	ui.DynamicOn(sigMemo.Get, func(sig string) {
		d := ui.Untrack(readDetail)
		if sig == "" || d == nil {
			return
		}
		itemID := d.Item.ID
		ui.Column().Key(key+"-dh-"+itemID).Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space12, theme.Space16), s.Gap(theme.Space8),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(r, colorLineSoft)),
		).Children(func() {
			if d.Untrusted {
				hint := d.UntrustedHint
				ui.Row().Key(key+"-untrusted-"+itemID).Style(
					s.Width(s.Fill), s.Padding(theme.Space6, theme.Space10), s.Align(s.Center),
					s.Gap(theme.Space8), s.BorderWidth(1), calloutBoxStyle(r, uischema.ToneWarning, false),
				).Children(func() {
					ui.Icon(icons.ShieldAlert).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(calloutAccentOf(r, uischema.ToneWarning)))
					ui.Text(func() string {
						return firstNonEmptyStrVal(hint, textOr(spec.UntrustedBanner, "External content is untrusted reference material."))
					}).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorInk)), s.Grow(1), s.MinWidth(0))
				})
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
				richGrowText(r, d.Item.Title, theme.FontH2, theme.WeightSemibold, colorInk)
				renderDiffDeltaCompact(d.Item.Added, d.Item.Removed)
			})
			if meta := formatDiffMeta(d.Item, d.BranchHead, d.BranchBase); meta != "" {
				ui.Text(meta).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorInkMuted)), s.SingleLine(true))
			}
			if len(d.Actions) > 0 {
				richWrapRow(key+"-act-"+itemID, theme.Space6, func() {
					for _, a := range d.Actions {
						act := a
						ic := lookupRichIcon(act.Icon)
						action.Button(action.ButtonSpec{
							Key: key + "-act-" + itemID + "-" + act.ID, Label: func() string { return act.Label },
							Icon: ic, Tone: mapDiffActionButtonTone(act.Style, act.Tone), Size: action.SizeSM,
							Disabled: func() bool { return act.Disabled },
							OnClick: func() {
								if act.RequiresBody {
									if commentActSig.Peek() == act.ID {
										commentActSig.Set("")
									} else {
										commentActSig.Set(act.ID)
									}
								} else if spec.OnAction != nil {
									spec.OnAction(itemID, act.ID, "")
								}
							},
						})
					}
				})
			}
			ui.Show(func() bool { return commentActSig.Get() != "" }, func() {
				ck := key + "-cmt-" + itemID
				submit := func() {
					if actID, body := commentActSig.Peek(), strings.TrimSpace(commentTxtSig.Peek()); actID != "" && body != "" {
						commentTxtSig.Set("")
						commentActSig.Set("")
						if spec.OnAction != nil {
							spec.OnAction(itemID, actID, body)
						}
					}
				}
				ui.Row().Key(ck).Style(
					s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.Padding(theme.Space6, theme.Space8), s.BorderWidth(1), settingsCardStyle(r),
				).Children(func() {
					box, _ := form.TextField(form.TextFieldSpec{
						BoxKey: ck + "-box", InputKey: ck + "-in", Value: commentTxtSig,
						Placeholder: func() string { return "Write a comment..." }, Height: theme.HeightMD, OnSubmit: submit,
					})
					box.Style(s.Grow(1), s.MinWidth(0))
					richSmallBtn(ck+"-submit", textFnOr(nil, "Submit"), nil, action.TonePrimary, submit)
					richSmallBtn(ck+"-cancel", textFnOr(nil, "Cancel"), nil, action.ToneGhost, func() { commentActSig.Set("") })
				})
			})
			if body := strings.TrimSpace(d.Body); body != "" {
				ui.Text(body).Style(s.FontSize(theme.FontSmall), s.LineHeight(1.45), s.TextColor(theme.ColorOf(r, colorInkMuted)))
			}
			if len(d.Checks) > 0 {
				richWrapRow(key+"-chk-"+itemID, theme.Space6, func() {
					for i, chk := range d.Checks[:min(len(d.Checks), 8)] {
						richMicroBadge(fmt.Sprintf("%s-chk-%s-%d", key, itemID, i), chk.Text, chk.Tone, true)
					}
				})
			}
			if len(d.Comments) > 0 {
				ui.Column().Key(key+"-cmts-"+itemID).Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
					for i, line := range d.Comments[:min(len(d.Comments), 6)] {
						ui.Text(line).Key(fmt.Sprintf("%s-cmts-%s-%d", key, itemID, i)).Style(
							s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorInkMuted)), s.SingleLine(true),
						)
					}
				})
			}
		})
	})
}

func renderDiffFilesVirtualStream(
	r ui.Reader[theme.Palette], spec DiffWorkspaceViewSpec, readDetail func() *DiffWorkspaceDetailSpec,
) {
	key := spec.Key
	host := ui.Column().Key(key+"-files-host").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip))
	hostSize := host.Size()
	readFiles := func() []DiffWorkspaceFileRowSpec {
		if d := readDetail(); d != nil {
			return d.Files
		}
		return nil
	}
	host.Children(func() {
		ui.Row().Key(key+"-files-bar").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Height(30), s.Padding(0, theme.Space16),
			s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(r, colorLineSoft)),
		).Children(func() {
			ui.Text(func() string {
				if d := readDetail(); d != nil {
					return fmt.Sprintf("%s (%d)", textOr(spec.FilesTitle, "Files"), max(d.TotalFiles, len(d.Files)))
				}
				return fmt.Sprintf("%s (0)", textOr(spec.FilesTitle, "Files"))
			}).Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
				s.FontFeatures("tnum"), s.TextColor(theme.ColorOf(r, colorInkMuted)),
			)
		})
		renderVirtualList(key+"-files", spec.FilesScrollState, hostSize, spec.FileRowHeight, spec.Overscan, readFiles,
			func(i int, f DiffWorkspaceFileRowSpec) virtualListSlot {
				sig := f.Path + "\x00" + f.Status + "|" + strconv.Itoa(f.Added) + "/" + strconv.Itoa(f.Removed) + "|" + strconv.FormatBool(f.Open)
				return virtualListSlot{idx: i, key: f.Path, sig: sig}
			},
			func(_ int, f DiffWorkspaceFileRowSpec) {
				itemID := ""
				if d := ui.Untrack(readDetail); d != nil {
					itemID = d.Item.ID
				}
				renderDiffFileAccordionRow(r, key, itemID, f, spec.FileRowHeight, spec.OnToggleFile, spec.RenderFileBody)
			},
		)
	})
}

func renderDiffFileAccordionRow(
	r ui.Reader[theme.Palette], key, itemID string, f DiffWorkspaceFileRowSpec,
	rowH float32, onToggle func(itemID, filePath string), renderBody func(filePath string, open bool),
) {
	filePath, chev := f.Path, icons.Chevron
	if f.Open {
		chev = icons.ChevronDown
	}
	ui.Column().Key(key+"-file-"+filePath).Style(
		s.Width(s.Fill), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(r, colorLineSoft)),
	).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: key + "-fhdr-" + filePath, Label: func() string { return filePath },
			Tone: primitive.ToneGhost, Radius: primitive.RadiusNone, FillWidth: true, Height: rowH,
			Padding: s.Padding(0, theme.Space16), Expanded: func() bool { return f.Open },
			OnClick: func() {
				if onToggle != nil {
					onToggle(itemID, filePath)
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
					ui.Icon(chev).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(theme.ColorOf(r, colorInkFaint)))
					ui.Icon(icons.FileDiff).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.TextColor(theme.ColorOf(r, colorInkMuted)))
					ui.Text(filePath).Style(
						s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorInk)),
						s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					)
					renderDiffDeltaCompact(f.Added, f.Removed)
					if st := strings.TrimSpace(f.Status); st != "" {
						ui.Text(strings.ToUpper(st[:1])).Style(
							s.Font("monospace"), s.FontSize(theme.FontMicro), s.FontWeight(theme.WeightSemibold),
							s.TextColor(theme.ColorOf(r, colorInkMuted)), s.NoShrink(true),
						)
					}
				})
			},
		})
		// 仅在文件展开态调用正文插槽，确保折叠文件零 DiffState 实例化与零补丁拉取。
		if f.Open && renderBody != nil {
			renderBody(filePath, true)
		}
	})
}

func renderDiffDeltaCompact(added, removed int) {
	if added <= 0 && removed <= 0 {
		return
	}
	ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
		mono := s.Of(s.Font("monospace"), s.FontSize(theme.FontMicro), s.FontFeatures("tnum"), s.SingleLine(true))
		if added > 0 {
			ui.Text("+"+strconv.Itoa(added)).Style(mono, s.TextColor(s.Palette.Success))
		}
		if removed > 0 {
			ui.Text("-"+strconv.Itoa(removed)).Style(mono, s.TextColor(s.Palette.Danger))
		}
	})
}

func richMicroBadge(key, txt, tone string, dot bool) {
	display.Badge(display.BadgeSpec{
		Key: key, Text: func() string { return txt }, Tone: parseRichBadgeTone(tone), Dot: dot, FontSize: theme.FontMicro,
	})
}

func richGrowText(r ui.Reader[theme.Palette], txt string, size float32, weight s.Weight, col func(theme.Palette) s.Color) {
	ui.Text(txt).Style(s.FontSize(size), s.FontWeight(weight), s.TextColor(theme.ColorOf(r, col)), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
}

func richWrapRow(key string, gap float32, children func()) {
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(gap)).Children(children)
}

func renderRichEmptyBox(r ui.Reader[theme.Palette], key string, icon *ui.SVG, titleFn, subFn func() string) {
	ui.Column().Key(key).Style(
		s.Width(s.Fill), s.Grow(1), s.Padding(theme.Space24, theme.Space16),
		s.Align(s.Center), s.Justify(s.Center), s.Gap(theme.Space6),
	).Children(func() {
		ui.Icon(icon).Style(s.Width(22), s.Height(22), s.TextColor(theme.ColorOf(r, colorInkFaint)))
		ui.Text(titleFn).Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, colorInkMuted)))
		ui.Show(func() bool { return subFn != nil && subFn() != "" }, func() {
			ui.Text(subFn).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorInkFaint)))
		})
	})
}

func richSmallIconBtn(key string, icon *ui.SVG, label func() string, onClick func()) {
	action.IconButton(action.IconSpec{Key: key, Icon: icon, Label: label, Size: theme.HeightSM, IconSize: 13, ShrinkZero: true, OnClick: onClick})
}

func richSmallBtn(key string, label func() string, icon *ui.SVG, tone action.ButtonTone, onClick func()) {
	action.Button(action.ButtonSpec{Key: key, Label: label, Icon: icon, Tone: tone, Size: action.SizeSM, OnClick: onClick})
}

func diffListRowSignature(row DiffWorkspaceListRowSpec) string {
	var b strings.Builder
	b.WriteString(row.Title + "\x00" + row.Subtitle + "\x00" + row.Repo + "#" + strconv.Itoa(row.Number))
	b.WriteString("|" + row.Author + "|" + strconv.FormatBool(row.Unread) + "|" + strconv.Itoa(row.Added) + "/" + strconv.Itoa(row.Removed))
	for _, bg := range row.Badges {
		b.WriteString("\x01" + bg.Text + ":" + bg.Tone)
	}
	return b.String()
}

func diffDetailHeaderSignature(d *DiffWorkspaceDetailSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\x00%s\x00%s->%s\x00%s|%t|%t|%d|%d",
		d.Item.ID, d.Item.Title, d.BranchHead, d.BranchBase, d.Body, d.Untrusted, d.Item.Unread, len(d.Checks), len(d.Comments))
	for _, a := range d.Actions {
		fmt.Fprintf(&b, "\x01%s:%s:%t", a.ID, a.Label, a.Disabled)
	}
	return b.String()
}

func formatDiffMeta(row DiffWorkspaceListRowSpec, head, base string) string {
	var parts []string
	if row.Repo != "" && row.Number > 0 {
		parts = append(parts, fmt.Sprintf("%s#%d", row.Repo, row.Number))
	} else if id := firstNonEmptyStrVal(row.Repo); id != "" {
		parts = append(parts, id)
	} else if row.Number > 0 {
		parts = append(parts, fmt.Sprintf("#%d", row.Number))
	}
	for _, extra := range []string{row.Author, row.Subtitle} {
		if extra != "" {
			parts = append(parts, extra)
		}
	}
	if head != "" || base != "" {
		parts = append(parts, head+" -> "+base)
		if row.State != "" {
			parts = append(parts, row.State)
		}
	}
	return strings.Join(parts, " · ")
}

func mapDiffActionButtonTone(styleName, tone string) action.ButtonTone {
	if st := strings.ToLower(strings.TrimSpace(styleName)); st == "primary" {
		return action.TonePrimary
	} else if st != "" {
		return mapActionTone(uischema.ActionStyle(st))
	}
	switch strings.ToLower(strings.TrimSpace(tone)) {
	case "danger":
		return action.ToneDangerOutline
	case "info":
		return action.ToneAccent
	default:
		return action.ToneOutline
	}
}

func parseRichBadgeTone(raw string) display.BadgeTone {
	switch k := strings.ToLower(strings.TrimSpace(raw)); k {
	case "accent":
		return display.BadgeInfo
	case "ok", "passed":
		return display.BadgeSuccess
	case "warn", "pending", "in_progress", "queued", "running":
		return display.BadgeWarning
	case "error", "failure", "failed", "timed_out":
		return display.BadgeDanger
	default:
		return mapBadgeTone(uischema.Tone(k))
	}
}

func lookupRichIcon(name string) *ui.SVG {
	k := strings.ToLower(strings.TrimSpace(name))
	if ic := richExtraIcons[k]; ic != nil {
		return ic
	}
	return surfaceIconMap[k]
}

func callStr(fn func(string), v string) {
	if fn != nil {
		fn(v)
	}
}

func loadingOrText(loading bool, fn func() string, fb string) string {
	if loading {
		return map[bool]string{true: "Loading..."}[fb != ""]
	}
	return textOr(fn, fb)
}
