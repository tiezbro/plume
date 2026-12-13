// rich_gallery_view.go 实现零业务依赖的通用媒体画廊（media_gallery）L2 原生虚拟化网格、灯箱与工具卡渲染原语，
// 核心入口为 ComputeVirtualGridWindow、RenderMediaGallery 与 RenderMediaGalleryToolCard。
package pluginsurface

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	galleryMinZoom, galleryMaxZoom, galleryZoomStep float32 = 0.25, 4.0, 0.25
	galleryStageBaseH                               float32 = 380
	maxGalleryToolCardThumbs                                = 4
)

// MediaGalleryCardSpec 描述画廊网格或工具卡中单张媒体作品的展示数据。
type MediaGalleryCardSpec struct {
	ID, Title, Prompt, Model, AspectRatio string
	Kind, MediaRef, ThumbRef              string
	SessionTitle                          string
	Width, Height, FamilySize             int
	Bitmap                                *ui.Bitmap
}

// MediaGalleryLineageNode 描述灯箱底部谱系条中的单个父子节点。
type MediaGalleryLineageNode struct {
	ID, Title, Relation, MediaRef, ThumbRef string
	Active                                  bool
	Bitmap                                  *ui.Bitmap
}

// MediaGalleryLightboxSpec 描述画廊全页灯箱覆盖层的当前作品、缩放控制、谱系跳转条与交互回调。
type MediaGalleryLightboxSpec struct {
	Item                                   MediaGalleryCardSpec
	FullBitmap                             *ui.Bitmap
	Lineage                                []MediaGalleryLineageNode
	Zoom                                   float32
	Loading, CanOpenSession                bool
	CloseLabel, AnnotateLabel, AttachLabel func() string
	CopyLabel, OpenSessionLabel            func() string
	OnClose, OnPrev, OnNext                func()
	OnZoomChange                           func(zoom float32)
	OnSelectLineage, OnAnnotate            func(itemID string)
	OnAttach, OnCopy, OnOpenSession        func(itemID string)
}

// MediaGalleryViewSpec 描述通用媒体画廊主视图（搜索/空态/虚拟网格/灯箱覆盖层）的全部输入与回调。
type MediaGalleryViewSpec struct {
	Key, Title                        string
	SearchQuery                       *ui.Signal[string]
	SearchPlaceholder, EmptyTitle     func() string
	EmptyBody, NoMatchText, ErrorText func() string
	CountText                         func(count int) string
	Items                             func() []MediaGalleryCardSpec
	EmptyLibrary, Loading             func() bool
	Lightbox                          func() *MediaGalleryLightboxSpec
	ThumbBitmap                       func(item MediaGalleryCardSpec) *ui.Bitmap
	ScrollState                       *ui.ScrollState
	CardWidth, RowHeight, Gap         float32
	OverscanRows                      int
	OnSearchChange, OnSelect          func(string)
	OnRefresh                         func()
}

// MediaGalleryToolCardSpec 描述对话流内嵌媒体生成工具卡的缩略图列表与宿主跳转动作。
type MediaGalleryToolCardSpec struct {
	Key, Title, Prompt, Model     string
	Status, StatusTone, ErrorText string
	Items                         []MediaGalleryCardSpec
	ThumbBitmap                   func(item MediaGalleryCardSpec) *ui.Bitmap
	OpenGalleryLabel, AttachLabel func() string
	OnOpenLightbox, OnAttach      func(item MediaGalleryCardSpec)
}

type virtualGridWindow struct {
	cols, totalRows, startRow, endRow, startIdx, endIdx int
	topPad, bottomPad                                   float32
}

type galleryRowSlot struct {
	rowIdx, startIdx, endIdx, cols int
	isLast                         bool
	sig                            string
}

// ComputeVirtualGridWindow 根据媒体总数、列数、行高、行间距、滚动偏移、视口高度与缓冲行数计算 O(visible) 虚拟网格窗口。
// 返回可见行半开区间 [startRow, endRow)、条目半开区间 [startIdx, endIdx) 以及上下占位留白高度。
func ComputeVirtualGridWindow(
	total, cols int, rowH, gap, scrollY, viewportH float32, overscanRows int,
) (startRow, endRow, startIdx, endIdx int, topPad, bottomPad float32) {
	if total <= 0 || cols <= 0 || isInvalidPositive(rowH) {
		return 0, 0, 0, 0, 0, 0
	}
	gap, overscanRows = clampNonNegFloat(gap), max(0, overscanRows)
	viewportH, scrollY = positiveOrDefault(viewportH, rowH), clampNonNegFloat(scrollY)
	totalRows := (total + cols - 1) / cols
	stride := rowH + gap
	totalH := float32(totalRows)*rowH + float32(max(0, totalRows-1))*gap
	clampedY := min(max(float32(0), totalH-viewportH), scrollY)
	startRow = max(0, int(math.Floor(float64(clampedY)/float64(stride)))-overscanRows)
	endRow = min(totalRows, max(startRow, int(math.Ceil(float64(clampedY+viewportH)/float64(stride)))+overscanRows))
	if startRow >= endRow {
		return 0, 0, 0, 0, 0, 0
	}
	startIdx, endIdx, topPad = startRow*cols, min(total, endRow*cols), float32(startRow)*stride
	if rem := totalRows - endRow; rem > 0 {
		bottomPad = float32(rem)*rowH + float32(max(0, rem-1))*gap
	}
	return startRow, endRow, startIdx, endIdx, topPad, bottomPad
}

// RenderMediaGallery 渲染通用媒体画廊主舞台：搜索/计数顶栏、空库与无匹配态、O(visible) 虚拟网格与全页灯箱覆盖层。
func RenderMediaGallery(spec MediaGalleryViewSpec) {
	r := theme.Reader()
	spec.Key = firstNonEmptyStrVal(spec.Key, "rich-gallery")
	spec.CardWidth = positiveOrDefault(spec.CardWidth, 184)
	spec.RowHeight = positiveOrDefault(spec.RowHeight, 216)
	spec.Gap = positiveOrDefault(spec.Gap, 12)
	if spec.OverscanRows <= 0 {
		spec.OverscanRows = 2
	}
	spec.ScrollState = orNewScroll(spec.ScrollState)
	if spec.SearchQuery == nil {
		spec.SearchQuery = ui.NewSignal("")
	}
	readItems := safeReader(spec.Items)
	readLB := safeReader(spec.Lightbox)

	ui.Box().Key(spec.Key).Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip),
		s.Background(theme.ColorOf(r, colorShell)),
	).Children(func() {
		ui.Column().Key(spec.Key+"-main").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
			renderGalleryHeader(r, spec, readItems)
			renderGalleryGridArea(r, spec, readItems)
		})
		ui.Show(func() bool { return readLB() != nil }, func() {
			renderGalleryLightboxOverlay(r, spec.Key, readLB)
		})
	})
}

func renderGalleryHeader(r ui.Reader[theme.Palette], spec MediaGalleryViewSpec, readItems func() []MediaGalleryCardSpec) {
	key := spec.Key
	ui.Row().Key(key+"-hdr").Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space10, theme.Space16),
		s.Align(s.Center), s.Gap(theme.Space10), s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(r, colorLineSoft)),
	).Children(func() {
		ui.Text(firstNonEmptyStrVal(spec.Title, "Media Gallery")).Style(
			s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
			s.TextColor(theme.ColorOf(r, colorInk)), s.SingleLine(true), s.NoShrink(true),
		)
		display.Badge(display.BadgeSpec{
			Key: key + "-count", Tone: display.BadgeNeutral, FontSize: theme.FontMicro,
			Text: func() string {
				n := len(readItems())
				if spec.CountText != nil {
					return spec.CountText(n)
				}
				return strconv.Itoa(n)
			},
		})
		ui.Spacer()
		ui.Box().Style(s.Width(240), s.Shrink(1), s.MinWidth(120)).Children(func() {
			form.TextField(form.TextFieldSpec{
				BoxKey: key + "-search-box", InputKey: key + "-search-in", ClearKey: key + "-search-clr",
				Value: spec.SearchQuery, Label: spec.SearchPlaceholder, Placeholder: spec.SearchPlaceholder,
				PrefixIcon: icons.Search, Height: theme.HeightMD, CardBg: true, Clearable: true, OnChange: spec.OnSearchChange,
			})
		})
		if spec.OnRefresh != nil {
			richSmallIconBtn(key+"-refresh", icons.RefreshCw, func() string { return "Refresh" }, spec.OnRefresh)
		}
	})
}

func renderGalleryGridArea(r ui.Reader[theme.Palette], spec MediaGalleryViewSpec, readItems func() []MediaGalleryCardSpec) {
	key := spec.Key
	readEmptyLib := safeReader(spec.EmptyLibrary)
	readLoading := safeReader(spec.Loading)
	readErr := safeReader(spec.ErrorText)

	gridHost := ui.Column().Key(key+"-grid-host").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip))
	// 构建期单次绑定测量信号，防止滚动闭包内重复分配。
	gridSize := gridHost.Size()
	gridHost.Children(func() {
		ui.Show(func() bool { return readErr() != "" }, func() {
			ui.Box().Key(key+"-err").Style(s.Width(s.Fill), s.Padding(theme.Space8, theme.Space16)).Children(func() {
				ui.Text(readErr).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorDanger)))
			})
		})
		ui.Show(func() bool { return len(readItems()) > 0 }, func() {
			winMemo := ui.NewMemo(func() virtualGridWindow {
				items, sz := readItems(), gridSize.Get()
				vw, vh := positiveOrDefault(sz.Width, 820), positiveOrDefault(sz.Height, 600)
				cols := computeGalleryColumns(vw-theme.Space16*2, spec.CardWidth, spec.Gap)
				sr, er, si, ei, tp, bp := ComputeVirtualGridWindow(
					len(items), cols, spec.RowHeight, spec.Gap, spec.ScrollState.Y(), vh, spec.OverscanRows,
				)
				return virtualGridWindow{
					cols: cols, totalRows: (len(items) + cols - 1) / cols,
					startRow: sr, endRow: er, startIdx: si, endIdx: ei, topPad: tp, bottomPad: bp,
				}
			})
			rowSlotsMemo := ui.NewMemoFunc(func() []galleryRowSlot {
				items := readItems()
				win := winMemo.Get()
				if win.startRow >= win.endRow || win.cols <= 0 || len(items) == 0 {
					return nil
				}
				slots := make([]galleryRowSlot, 0, win.endRow-win.startRow)
				for row := win.startRow; row < win.endRow; row++ {
					si := row * win.cols
					if si >= len(items) {
						break
					}
					ei := min(len(items), si+win.cols)
					slots = append(slots, galleryRowSlot{
						rowIdx: row, startIdx: si, endIdx: ei, cols: win.cols,
						isLast: row == win.totalRows-1, sig: galleryRowSignature(items[si:ei], win.cols),
					})
				}
				return slots
			}, slices.Equal)

			layout.NativeScroll(key+"-grid-scroll", spec.ScrollState, layout.NativeScrollOptions{ShowBarOnHover: true}, func() {
				ui.Column().Key(key+"-grid-pad").Style(s.Width(s.Fill), s.Padding(theme.Space12, theme.Space16)).Children(func() {
					topH := func() s.Length { return s.Px(winMemo.Get().topPad) }
					botH := func() s.Length { return s.Px(winMemo.Get().bottomPad) }
					ui.Box().Key(key+"-grid-top").Style(s.Width(s.Fill), s.NoShrink(true), s.Height(topH))
					ui.For(rowSlotsMemo, func(sl galleryRowSlot) int { return sl.rowIdx }, func(sl galleryRowSlot) {
						if items := ui.Untrack(readItems); sl.startIdx >= 0 && sl.startIdx < len(items) {
							renderGalleryVirtualRow(r, spec, sl, items[sl.startIdx:min(sl.endIdx, len(items))])
						}
					})
					ui.Box().Key(key+"-grid-bot").Style(s.Width(s.Fill), s.NoShrink(true), s.Height(botH))
				})
			})
		}, func() {
			renderRichEmptyBox(r, key+"-empty", icons.Images,
				func() string {
					if !readEmptyLib() && !readLoading() {
						return textOr(spec.NoMatchText, "No matching media")
					}
					return loadingOrText(readLoading(), spec.EmptyTitle, "No media yet")
				},
				func() string {
					if readLoading() || !readEmptyLib() {
						return ""
					}
					return textOr(spec.EmptyBody, "")
				},
			)
		})
	})
}

func renderGalleryVirtualRow(
	r ui.Reader[theme.Palette], spec MediaGalleryViewSpec, sl galleryRowSlot, rowItems []MediaGalleryCardSpec,
) {
	mb := spec.Gap
	if sl.isLast {
		mb = 0
	}
	ui.Row().Key(fmt.Sprintf("%s-grow-%d", spec.Key, sl.rowIdx)).Style(
		s.Width(s.Fill), s.Height(spec.RowHeight), s.NoShrink(true), s.Gap(spec.Gap), s.Margin(0, 0, mb, 0),
	).Children(func() {
		for _, item := range rowItems {
			renderGalleryThumbCard(r, spec.Key, item, spec.RowHeight, spec.ThumbBitmap, spec.OnSelect)
		}
		for pad := len(rowItems); pad < sl.cols; pad++ {
			ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(spec.RowHeight))
		}
	})
}

func renderGalleryThumbCard(
	r ui.Reader[theme.Palette], key string, item MediaGalleryCardSpec,
	rowH float32, thumbFn func(MediaGalleryCardSpec) *ui.Bitmap, onSelect func(string),
) {
	bmp := resolveCardBitmap(item, thumbFn)
	title := firstNonEmptyStrVal(item.Title, item.Prompt, item.ID)
	cardID := item.ID
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key: key + "-card-" + cardID, Label: func() string { return title },
		Tone: primitive.ToneCard, Radius: primitive.RadiusCard, Height: rowH,
		ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip)},
		OnClick: func() {
			if onSelect != nil {
				onSelect(cardID)
			}
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				renderMediaPreviewBox(r, bmp, max(float32(96), rowH-60), item.AspectRatio, true)
				ui.Column().Style(
					s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
					s.Padding(theme.Space6, theme.Space8), s.Gap(theme.Space2), s.Justify(s.Center),
				).Children(func() {
					ui.Text(title).Style(
						s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
						s.TextColor(theme.ColorOf(r, colorInk)), s.SingleLine(true),
					)
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
						richGrowText(r, firstNonEmptyStrVal(item.Model, item.AspectRatio, item.Kind), theme.FontMicro, theme.WeightRegular, colorInkFaint)
						if item.FamilySize > 1 {
							richMicroBadge(key+"-fam-"+cardID, strconv.Itoa(item.FamilySize), "info", false)
						}
					})
				})
			})
		},
	})
}

func renderGalleryLightboxOverlay(r ui.Reader[theme.Palette], key string, readLB func() *MediaGalleryLightboxSpec) {
	// 以 ui.Show 门控 Escape 快捷键，避免依赖子树焦点或与上层弹窗抢键。
	ui.Shortcut(0, ui.KeyEscape, func() {
		if lb := ui.Untrack(readLB); lb != nil && lb.OnClose != nil {
			lb.OnClose()
		}
	})
	sigMemo := ui.NewMemo(func() string {
		if lb := readLB(); lb != nil {
			return galleryLightboxSignature(lb)
		}
		return ""
	})
	backdrop := ui.Column().Key(key+"-lb-backdrop").Style(
		s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
		s.ZIndex(30), s.Padding(theme.Space16),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
			return cur.Shell.Alpha(theme.Lerp(0.94, 0.96, cur.DarkMix))
		})),
	)
	backdrop.OnClick(func() {}) // 拦截底层画廊网格点击穿透
	backdrop.Children(func() {
		ui.DynamicOn(sigMemo.Get, func(sig string) {
			if lb := ui.Untrack(readLB); sig != "" && lb != nil {
				renderGalleryLightboxPanel(r, key+"-lb", lb)
			}
		})
	})
}

func renderGalleryLightboxPanel(r ui.Reader[theme.Palette], key string, lb *MediaGalleryLightboxSpec) {
	zoom := clampGalleryZoom(lb.Zoom)
	item := lb.Item
	itemID := item.ID
	title := firstNonEmptyStrVal(item.Title, item.Prompt, itemID)
	addAct := func(suffix string, lbl func() string, def string, ic *ui.SVG, tone action.ButtonTone, fn func(string)) {
		if fn != nil {
			richSmallBtn(key+suffix, textFnOr(lbl, def), ic, tone, func() { fn(itemID) })
		}
	}

	ui.Column().Key(key+"-panel").Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.BorderWidth(1), s.Overflow(s.Clip), settingsCardStyle(r),
	).Children(func() {
		ui.Row().Key(key+"-bar").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space8, theme.Space12),
			s.Align(s.Center), s.Gap(theme.Space6), s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(r, colorLineSoft)),
		).Children(func() {
			richGrowText(r, title, theme.FontSmall, theme.WeightSemibold, colorInk)
			if lb.OnZoomChange != nil {
				richSmallIconBtn(key+"-zout", icons.ZoomOut, func() string { return "Zoom out" }, func() {
					lb.OnZoomChange(clampGalleryZoom(zoom - galleryZoomStep))
				})
				pct := fmt.Sprintf("%d%%", int(math.Round(float64(zoom*100))))
				action.Button(action.ButtonSpec{
					Key: key + "-zreset", Label: func() string { return pct },
					Tone: action.ToneGhost, Size: action.SizeXS, OnClick: func() { lb.OnZoomChange(1.0) },
				})
				richSmallIconBtn(key+"-zin", icons.ZoomIn, func() string { return "Zoom in" }, func() {
					lb.OnZoomChange(clampGalleryZoom(zoom + galleryZoomStep))
				})
			}
			addAct("-annotate", lb.AnnotateLabel, "Annotate", icons.Pencil, action.ToneOutline, lb.OnAnnotate)
			addAct("-attach", lb.AttachLabel, "Attach", icons.Paperclip, action.TonePrimary, lb.OnAttach)
			addAct("-copy", lb.CopyLabel, "Copy", icons.Copy, action.ToneOutline, lb.OnCopy)
			if lb.CanOpenSession {
				addAct("-session", lb.OpenSessionLabel, "Open session", icons.ArrowUpRight, action.ToneGhost, lb.OnOpenSession)
			}
			if lb.OnClose != nil {
				richSmallIconBtn(key+"-close", icons.Close, textFnOr(lb.CloseLabel, "Close"), lb.OnClose)
			}
		})

		ui.Row().Key(key+"-stage").Style(
			s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center),
			s.Padding(theme.Space12), s.Gap(theme.Space12), s.Background(theme.ColorOf(r, colorShell)),
		).Children(func() {
			if lb.OnPrev != nil {
				richSmallIconBtn(key+"-prev", icons.ChevronLeft, func() string { return "Previous" }, lb.OnPrev)
			}
			bmp := lb.FullBitmap
			if bmp == nil {
				bmp = item.Bitmap
			}
			ui.Box().Key(key+"-img-wrap").Style(
				s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip),
			).Children(func() {
				if bmp != nil {
					ui.Image(bmp).Fit(ui.Contain).Style(s.MaxWidth(s.Percent(100)), s.Height(galleryStageBaseH*zoom))
					return
				}
				ui.Column().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					ui.Icon(icons.Image).Style(s.Width(28), s.Height(28), s.TextColor(theme.ColorOf(r, colorInkFaint)))
					ui.Text(firstNonEmptyStrVal(item.AspectRatio, item.Model, item.MediaRef)).Style(
						s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorInkFaint)),
					)
				})
			})
			if lb.OnNext != nil {
				richSmallIconBtn(key+"-next", icons.Chevron, func() string { return "Next" }, lb.OnNext)
			}
		})

		if strings.TrimSpace(item.Prompt) != "" || len(lb.Lineage) > 0 {
			ui.Column().Key(key+"-foot").Style(
				s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space8, theme.Space12), s.Gap(theme.Space8),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, colorLineSoft)),
			).Children(func() {
				if strings.TrimSpace(item.Prompt) != "" {
					ui.Text(item.Prompt).Style(
						s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorInkMuted)), s.SingleLine(true),
					)
				}
				if len(lb.Lineage) > 0 {
					richWrapRow(key+"-lineage", theme.Space6, func() {
						for _, node := range lb.Lineage {
							n := node
							lbl := firstNonEmptyStrVal(n.Title, n.ID)
							if n.Relation != "" {
								lbl = n.Relation + ": " + lbl
							}
							action.Chip(action.ChipSpec{
								Key: key + "-ln-" + n.ID, Label: lbl, Height: theme.HeightXS, FontSize: theme.FontLabel,
								Accent: true, Selected: func() bool { return n.Active },
								OnClick: func() {
									if lb.OnSelectLineage != nil {
										lb.OnSelectLineage(n.ID)
									}
								},
							})
						}
					})
				}
			})
		}
	})
}

// RenderMediaGalleryToolCard 渲染对话流内嵌媒体生成工具卡（零嵌套滚动条），支持点击缩略图直达灯箱与附加到输入框。
func RenderMediaGalleryToolCard(spec MediaGalleryToolCardSpec) {
	r := theme.Reader()
	key := firstNonEmptyStrVal(spec.Key, "rich-gallery-card")
	title := firstNonEmptyStrVal(spec.Title, "Generated Media")

	display.Card(display.CardSpec{
		Key: key, Variant: display.CardSurface, PadY: theme.Space10, PadX: theme.Space12, Gap: theme.Space8,
	}, func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			ui.Icon(icons.Images).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(theme.ColorOf(r, colorInkMuted)))
			richGrowText(r, title, theme.FontSmall, theme.WeightMedium, colorInk)
			if spec.Status != "" {
				richMicroBadge(key+"-status", spec.Status, spec.StatusTone, true)
			}
		})
		if spec.ErrorText != "" {
			ui.Text(spec.ErrorText).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorDanger)))
		}
		if len(spec.Items) == 0 {
			return
		}
		ui.Row().Key(key+"-thumbs").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8)).Children(func() {
			for _, it := range spec.Items[:min(len(spec.Items), maxGalleryToolCardThumbs)] {
				item := it
				bmp := resolveCardBitmap(item, spec.ThumbBitmap)
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key: key + "-th-" + item.ID, Label: func() string { return firstNonEmptyStrVal(item.Title, item.Prompt, item.ID) },
					Tone: primitive.ToneCard, Radius: primitive.RadiusSM, Width: 112, Height: 84,
					ExtraStyle: []s.Attr{s.Overflow(s.Clip)},
					OnClick: func() {
						if spec.OnOpenLightbox != nil {
							spec.OnOpenLightbox(item)
						}
					},
					Children: func(_ primitive.InteractiveState) {
						renderMediaPreviewBox(r, bmp, 84, item.AspectRatio, false)
					},
				})
			}
		})
		first := spec.Items[0]
		ui.Row().Key(key+"-acts").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			if spec.OnOpenLightbox != nil {
				richSmallBtn(key+"-open-lb", textFnOr(spec.OpenGalleryLabel, "Open in gallery"), icons.Maximize2, action.ToneOutline, func() {
					spec.OnOpenLightbox(first)
				})
			}
			if spec.OnAttach != nil {
				richSmallBtn(key+"-attach", textFnOr(spec.AttachLabel, "Attach to composer"), icons.Paperclip, action.TonePrimary, func() {
					spec.OnAttach(first)
				})
			}
		})
	})
}

func renderMediaPreviewBox(r ui.Reader[theme.Palette], bmp *ui.Bitmap, height float32, hint string, cover bool) {
	height = positiveOrDefault(height, 148)
	ui.Box().Style(
		s.Width(s.Fill), s.Height(height), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip),
		s.Background(theme.ColorOf(r, colorElevated)),
	).Children(func() {
		if bmp != nil {
			fit := ui.Contain
			if cover {
				fit = ui.Cover
			}
			ui.Image(bmp).Fit(fit).Style(s.Width(s.Fill), s.Height(s.Fill))
			return
		}
		ui.Column().Style(s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
			ui.Icon(icons.Image).Style(s.Width(18), s.Height(18), s.TextColor(theme.ColorOf(r, colorInkFaint)))
			if strings.TrimSpace(hint) != "" {
				ui.Text(hint).Style(s.FontSize(theme.FontMicro), s.TextColor(theme.ColorOf(r, colorInkFaint)))
			}
		})
	})
}

func computeGalleryColumns(availW, cardW, gap float32) int {
	if availW <= cardW || cardW <= 0 {
		return 1
	}
	return max(1, int(math.Floor(float64(availW+gap)/float64(cardW+gap))))
}

func clampGalleryZoom(z float32) float32 {
	if isInvalidPositive(z) {
		return 1.0
	}
	return min(galleryMaxZoom, max(galleryMinZoom, z))
}

func resolveCardBitmap(item MediaGalleryCardSpec, fn func(MediaGalleryCardSpec) *ui.Bitmap) *ui.Bitmap {
	if item.Bitmap != nil || fn == nil {
		return item.Bitmap
	}
	return fn(item)
}

func galleryRowSignature(items []MediaGalleryCardSpec, cols int) string {
	var b strings.Builder
	b.WriteString(strconv.Itoa(cols))
	for _, it := range items {
		b.WriteString("\x00" + it.ID + "|" + it.Title + "|" + it.ThumbRef)
		b.WriteString("|" + strconv.Itoa(it.FamilySize) + "|" + strconv.FormatBool(it.Bitmap != nil))
	}
	return b.String()
}

func galleryLightboxSignature(lb *MediaGalleryLightboxSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\x00%s\x00%s|%d|%t|%t|%t",
		lb.Item.ID, lb.Item.Title, lb.Item.Prompt,
		int(math.Round(float64(clampGalleryZoom(lb.Zoom)*100))), lb.Loading, lb.FullBitmap != nil, lb.CanOpenSession)
	for _, n := range lb.Lineage {
		fmt.Fprintf(&b, "\x01%s:%s:%t", n.ID, n.Relation, n.Active)
	}
	return b.String()
}

func colorShell(cur theme.Palette) s.Color    { return cur.Shell }
func colorElevated(cur theme.Palette) s.Color { return cur.Elevated }
func isInvalidPositive(v float32) bool {
	return math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v <= 0
}
func textFnOr(fn func() string, fb string) func() string {
	return func() string { return textOr(fn, fb) }
}
func clampNonNegFloat(v float32) float32 {
	if isInvalidPositive(v) {
		return 0
	}
	return v
}
func positiveOrDefault(v, def float32) float32 {
	if isInvalidPositive(v) {
		return def
	}
	return v
}
func orNewScroll(st *ui.ScrollState) *ui.ScrollState {
	if st != nil {
		return st
	}
	return ui.NewScrollState()
}
func safeReader[T any](fn func() T) func() T {
	if fn != nil {
		return fn
	}
	return func() (zero T) { return zero }
}
func textOr(fn func() string, fb string) string {
	if fn != nil {
		if v := strings.TrimSpace(fn()); v != "" {
			return v
		}
	}
	return fb
}
func firstNonEmptyStrVal(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
