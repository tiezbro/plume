// section_references.go 实现环境卡片输出区的「引用」（references）与「计划」（plans）分节，展示去重文件芯片与图片缩略图并支持分批展开。
package environment

import (
	"path/filepath"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	refPreviewLimit          = 8
	refChipGap       float32 = 5
	refChipIconSize  float32 = 12
	refThumbWidth    float32 = 52
	refThumbHeight   float32 = 38
	refThumbIconSize float32 = 14
)

// DedupeReferences 按首次出现顺序对文件引用（按 Path）与图片引用（按 Key）去重，并丢弃路径或键为空的无效项。
func DedupeReferences(files []ReferenceFile, images []ReferenceImage) ([]ReferenceFile, []ReferenceImage) {
	var outFiles []ReferenceFile
	if len(files) > 0 {
		seenFiles := make(map[string]struct{}, len(files))
		outFiles = make([]ReferenceFile, 0, len(files))
		for _, f := range files {
			path := strings.TrimSpace(f.Path)
			if path == "" {
				continue
			}
			if _, exists := seenFiles[path]; exists {
				continue
			}
			seenFiles[path] = struct{}{}
			name := strings.TrimSpace(f.Name)
			if name == "" {
				name = filepath.Base(path)
			}
			outFiles = append(outFiles, ReferenceFile{Name: name, Path: path})
		}
	}

	var outImages []ReferenceImage
	if len(images) > 0 {
		seenImages := make(map[string]struct{}, len(images))
		outImages = make([]ReferenceImage, 0, len(images))
		for _, img := range images {
			key := strings.TrimSpace(img.Key)
			if key == "" {
				continue
			}
			if _, exists := seenImages[key]; exists {
				continue
			}
			seenImages[key] = struct{}{}
			outImages = append(outImages, ReferenceImage{Key: key, Name: strings.TrimSpace(img.Name), Bitmap: img.Bitmap})
		}
	}
	return outFiles, outImages
}

// BuildReferencesSection 构建环境卡片「引用」分区快照（PlaceOutput, Order 90）：
// 无任何有效文件或图片引用时隐藏内容并保留菜单元数据；有内容时按文件芯片行 + 图片缩略图条展示，
// 默认每类最多显示 8 项并在超限时提供「还有 N 项」一键展开入口。
func BuildReferencesSection(m locales.Messages, st *State, host Host) SectionSnapshot {

	snap := SectionSnapshot{
		ID:        SectionReferences,
		Place:     PlaceOutput,
		Order:     90,
		Label:     m.EnvSectionReferences(),
		ShowCount: true,
	}
	if st == nil {
		return snap
	}
	files, images := DedupeReferences(host.RefFiles, host.RefImages)
	total := len(files) + len(images)
	if total == 0 {
		return snap
	}

	snap.HasContent = true
	snap.ItemCount = total
	snap.Render = func() {
		ui.DynamicOn(func() bool {
			_ = st.Version()
			return st.AllReferences
		}, func(showAll bool) {
			visibleFiles := files
			visibleImages := images
			if !showAll {
				if len(visibleFiles) > refPreviewLimit {
					visibleFiles = visibleFiles[:refPreviewLimit]
				}
				if len(visibleImages) > refPreviewLimit {
					visibleImages = visibleImages[:refPreviewLimit]
				}
			}
			remaining := max(0, len(files)-refPreviewLimit) + max(0, len(images)-refPreviewLimit)

			ui.Column().Key("env-refs-body").Style(
				s.Width(s.Fill), s.Align(s.Start),
				s.Padding(theme.Space2, 0),
				s.Gap(theme.Space4),
			).Children(func() {
				if len(visibleFiles) > 0 {
					renderReferenceFilesRow(visibleFiles, host.OnOpenFile)
				}
				if len(visibleImages) > 0 {
					renderReferenceImagesRow(m, visibleImages, host.OnOpenImage)
				}
				if !showAll && remaining > 0 {
					renderReferenceMoreButton(m.EnvMoreItems(remaining), st)
				}
			})
		})
	}
	return snap
}

func renderReferenceFilesRow(files []ReferenceFile, onOpenFile func(string)) {
	r := theme.Reader()
	// 文件数量较少时以利落单行文件项呈现（对标参考图），较多时采用紧凑流式标签避免撑爆浮卡视口。
	if len(files) <= 4 {
		ui.Column().Key("env-refs-files").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			for i, file := range files {
				f := file
				look := icons.FileLookFor(f.Name, false, false)
				ic := look.Icon
				if ic == nil {
					ic = icons.File
				}
				action.RowSurface(primitive.ClickableBoxSpec{
					Key:              "env-ref-file-" + strconv.Itoa(i),
					Label:            func() string { return f.Name },
					Tooltip:          func() string { return f.Name },
					TooltipPlacement: theme.TooltipLeft,
					Tone:             primitive.ToneGhost,
					Height:           26,
					Padding:          s.Padding(0, theme.Space10),
					Justify:          s.Start,
					OnClick: func() {
						if onOpenFile != nil {
							onOpenFile(f.Path)
						}
					},
					Children: func(primitive.InteractiveState) {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10), s.MinWidth(0)).Children(func() {
							ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								ui.Icon(ic).Style(
									s.Width(14), s.Height(14),
									s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
								)
							})
							ui.Text(f.Name).Style(
								s.FontSize(theme.FontCaption),
								theme.StyleOf(r, func(cur theme.Palette) s.Attr {
									return s.Of(s.TextColor(cur.Ink.Alpha(0.86)), s.GroupHover(s.TextColor(cur.Ink)), s.GroupPressed(s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
								}),
								s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
							)
						})
					},
				})
			}
		})
		return
	}
	ui.Row().Key("env-refs-files").Style(s.Width(s.Fill), s.Padding(0, theme.Space10), s.Wrap(true), s.Gap(theme.Space6)).Children(func() {
		for i, file := range files {
			f := file
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        "env-ref-file-" + strconv.Itoa(i),
				Label:      func() string { return f.Name },
				Tooltip:    func() string { return f.Path },
				Tone:       primitive.ToneSecondary,
				Radius:     primitive.RadiusSM,
				Height:     theme.HeightSM,
				Padding:    s.Padding(0, theme.Space8, 0, theme.Space6),
				Gap:        refChipGap,
				ExtraStyle: []s.Attr{s.MaxWidth(s.Percent(100)), s.MinWidth(0)},
				OnClick: func() {
					if onOpenFile != nil {
						onOpenFile(f.Path)
					}
				},
				Children: func(primitive.InteractiveState) {
					ui.Icon(icons.File).Style(
						s.Width(refChipIconSize),
						s.Height(refChipIconSize),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
						s.NoShrink(true),
					)
					ui.Text(f.Name).Style(
						s.FontSize(theme.FontCaption),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)), s.GroupPressed(s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
						}),
						s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
					)
				},
			})
		}
	})
}

func renderReferenceImagesRow(m locales.Messages, images []ReferenceImage, onOpenImage func(int)) {
	r := theme.Reader()
	prefix := m.EnvSectionReferences()
	// 当图片附带可读文件名时以清晰单行「图标/缩略图 + 文件名」呈现；否则以紧凑缩略图条呈现。
	hasNames := false
	for _, img := range images {
		if strings.TrimSpace(img.Name) != "" {
			hasNames = true
			break
		}
	}
	if hasNames {
		ui.Column().Key("env-refs-images").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			for i, img := range images {
				imgIdx := i
				label := prefix + " " + strconv.Itoa(imgIdx+1)
				name := strings.TrimSpace(img.Name)
				if name == "" {
					name = label
				}
				bmp := img.Bitmap
				action.RowSurface(primitive.ClickableBoxSpec{
					Key:              "env-ref-img-" + strconv.Itoa(imgIdx),
					Label:            func() string { return label },
					Tooltip:          func() string { return name },
					TooltipPlacement: theme.TooltipLeft,
					Tone:             primitive.ToneGhost,
					Height:           26,
					Padding:          s.Padding(0, theme.Space10),
					Justify:          s.Start,
					OnClick: func() {
						if onOpenImage != nil {
							onOpenImage(imgIdx)
						}
					},
					Children: func(primitive.InteractiveState) {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10), s.MinWidth(0)).Children(func() {
							if bmp != nil {
								ui.Box().Style(
									s.Width(16), s.Height(16), s.Radius(3), s.Overflow(s.Clip), s.NoShrink(true),
									s.BorderWidth(1), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineFloat })),
								).Children(func() {
									ui.Image(bmp).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
								})
							} else {
								ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
									ui.Icon(icons.Image).Style(
										s.Width(14), s.Height(14),
										s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
									)
								})
							}
							ui.Text(name).Style(
								s.FontSize(theme.FontCaption),
								theme.StyleOf(r, func(cur theme.Palette) s.Attr {
									return s.Of(s.TextColor(cur.Ink.Alpha(0.86)), s.GroupHover(s.TextColor(cur.Ink)), s.GroupPressed(s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
								}),
								s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
							)
						})
					},
				})
			}
		})
		return
	}
	ui.Row().Key("env-refs-images").Style(s.Width(s.Fill), s.Padding(0, theme.Space10), s.Wrap(true), s.Gap(theme.Space6)).Children(func() {
		for i, img := range images {
			imgIdx := i
			label := prefix + " " + strconv.Itoa(imgIdx+1)
			bmp := img.Bitmap
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:     "env-ref-img-" + strconv.Itoa(imgIdx),
				Label:   func() string { return label },
				Tone:    primitive.ToneBare,
				Radius:  primitive.RadiusSM,
				Width:   refThumbWidth,
				Height:  refThumbHeight,
				Align:   s.Center,
				Justify: s.Center,
				ExtraStyle: []s.Attr{
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.BorderWidth(1), s.Radius(cur.RSM), s.BorderColor(cur.LineFloat), s.Background(cur.Card))
					}),
					s.Overflow(s.Clip),
					s.Hover(s.Opacity(0.92)),
				},
				OnClick: func() {
					if onOpenImage != nil {
						onOpenImage(imgIdx)
					}
				},
				Children: func(primitive.InteractiveState) {
					if bmp != nil {
						ui.Image(bmp).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
					} else {
						ui.Icon(icons.Image).Style(s.Width(refThumbIconSize), s.Height(refThumbIconSize), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
					}
				},
			})
		}
	})
}

func renderReferenceMoreButton(label string, st *State) {
	r := theme.Reader()
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     "env-refs-more",
		Label:   func() string { return label },
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusSM,
		Height:  theme.HeightSM,
		Padding: s.Padding(0, theme.Space6),
		OnClick: func() {
			st.AllReferences = true
			st.Touch()
		},
		Children: func(primitive.InteractiveState) {
			ui.Text(label).Style(
				s.FontSize(theme.FontCaption),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.InkMuted)), s.GroupPressed(s.TextColor(cur.InkMuted)), theme.HoverAttr(cur.Animating))
				}),
				s.SingleLine(true),
			)
		},
	})
}

// BuildPlansSection 构建环境卡片输出区「计划」分节（PlaceOutput, Order 80），列出本会话已批准落盘的计划文件。
func BuildPlansSection(m locales.Messages, _ *State, host Host) SectionSnapshot {
	snap := SectionSnapshot{
		ID:        SectionPlans,
		Place:     PlaceOutput,
		Order:     80,
		Label:     m.EnvSectionPlans(),
		ShowCount: true,
	}
	if len(host.ApprovedPlans) == 0 {
		return snap
	}
	plans := host.ApprovedPlans
	snap.HasContent = true
	snap.ItemCount = len(plans)
	snap.Render = func() {
		r := theme.Reader()
		ui.Column().Key("env-plans-list").Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			for i, item := range plans {
				pl := item
				lbl := strings.TrimSpace(pl.Title)
				if lbl == "" {
					lbl = filepath.Base(pl.FilePath)
				}
				action.RowSurface(primitive.ClickableBoxSpec{
					Key:     "env-plan-" + strconv.Itoa(i),
					Label:   func() string { return lbl },
					Tooltip: func() string { return pl.FilePath },
					Tone:    primitive.ToneBare,
					Height:  theme.HeightSM,
					Padding: s.Padding(0, theme.Space6),
					ExtraStyle: []s.Attr{
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(
								s.BorderWidth(1), s.Radius(cur.RSM), s.Background(cur.Card),
								s.Hover(s.Background(cur.CardHover)), s.BorderColor(cur.LineSoft),
								theme.HoverAttr(cur.Animating),
							)
						}),
					},
					OnClick: func() {
						if host.OnOpenPlan != nil {
							host.OnOpenPlan(pl)
						}
					},
					Children: func(primitive.InteractiveState) {
						ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Icon(icons.FileText).Style(
								s.Width(refChipIconSize),
								s.Height(refChipIconSize),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
								s.NoShrink(true),
							)
							ui.Text(lbl).Style(
								s.FontSize(theme.FontCaption),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
								s.SingleLine(true),
								s.Grow(1),
								s.MinWidth(0),
							)
						})
					},
				})
			}
		})
	}
	return snap
}
