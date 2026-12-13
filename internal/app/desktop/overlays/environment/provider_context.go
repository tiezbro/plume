// provider_context.go 实现概览/环境卡片实时会话上下文分节：
// 子代理（subagents）、侧边提问（sideQuestions，带右侧「打开」交互标签）与已用技能（skills）。
package registry

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/environment"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	contextPreviewLimit   = 4
	contextRowHeight      = float32(26)
	contextRowIconSize    = float32(14)
	contextRunningDotSize = float32(6)
)

type subagentsProvider struct{}

// NewSubagentsProvider 返回概览卡片「子代理」分节提供器（PlaceBackground, Order 5）。
func NewSubagentsProvider() SectionProvider { return subagentsProvider{} }

func (subagentsProvider) ID() environment.SectionID { return SectionSubagents }
func (subagentsProvider) Place() environment.Place  { return environment.PlaceBackground }
func (subagentsProvider) Order() int                { return 5 }
func (subagentsProvider) Title(ctx ProviderContext) string {
	return ctx.Messages.EnvRegSectionSubagents()
}
func (subagentsProvider) Attention(ProviderContext) string { return "" }

func (subagentsProvider) Build(ctx ProviderContext) environment.SectionSnapshot {
	running := false
	for _, it := range ctx.Subagents {
		if it.Running {
			running = true
			break
		}
	}
	snap := environment.SectionSnapshot{
		ID:        SectionSubagents,
		Place:     environment.PlaceBackground,
		Order:     5,
		Label:     ctx.Messages.EnvRegSectionSubagents(),
		ShowCount: true,
		ItemCount: len(ctx.Subagents),
		Running:   running,
	}
	if len(ctx.Subagents) == 0 {
		return snap
	}
	snap.Label = untrackedSay(locales.EnvRegSectionSubagents)
	snap.HasContent = true
	items := ctx.Subagents
	snap.Render = func() {
		visible := items
		if len(visible) > contextPreviewLimit {
			visible = visible[:contextPreviewLimit]
		}
		ui.Column().Key("env-subagents-list").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			for idx, raw := range visible {
				it := raw
				title := strings.TrimSpace(it.Title)
				if title == "" {
					title = "@" + strings.TrimSpace(it.Agent)
				}
				var onClick func()
				if ctx.OnOpenSubagent != nil && it.TaskID != "" {
					sid, tid := ctx.Host.SessionID, it.TaskID
					onClick = func() { ctx.OnOpenSubagent(sid, tid) }
				} else if ctx.OnOpenAllSubagents != nil {
					onClick = ctx.OnOpenAllSubagents
				}
				renderContextItemRow(contextItemRowSpec{
					key:      "env-subagent-" + strconv.Itoa(idx),
					icon:     icons.Bot,
					title:    title,
					trailing: it.Elapsed,
					running:  it.Running,
					danger:   it.Failed,
					tooltip:  title,
					onClick:  onClick,
				})
			}
			if len(items) > len(visible) && ctx.OnOpenAllSubagents != nil {
				renderEnvViewAllLink("env-subagents-view-all", locales.EnvRegViewAllAction(), ctx.OnOpenAllSubagents)
			}
		})
	}
	return snap
}

type sideQuestionsProvider struct{}

// NewSideQuestionsProvider 返回概览卡片「侧边提问」分节提供器（PlaceBackground, Order 8）。
func NewSideQuestionsProvider() SectionProvider { return sideQuestionsProvider{} }

func (sideQuestionsProvider) ID() environment.SectionID { return SectionSideQuestions }
func (sideQuestionsProvider) Place() environment.Place  { return environment.PlaceBackground }
func (sideQuestionsProvider) Order() int                { return 8 }
func (sideQuestionsProvider) Title(ctx ProviderContext) string {
	return ctx.Messages.EnvRegSectionSideQuestions()
}
func (sideQuestionsProvider) Attention(ProviderContext) string { return "" }

func (sideQuestionsProvider) Build(ctx ProviderContext) environment.SectionSnapshot {
	running := false
	for _, it := range ctx.SideQuestions {
		if it.Running {
			running = true
			break
		}
	}
	snap := environment.SectionSnapshot{
		ID:        SectionSideQuestions,
		Place:     environment.PlaceBackground,
		Order:     8,
		Label:     ctx.Messages.EnvRegSectionSideQuestions(),
		ShowCount: true,
		ItemCount: len(ctx.SideQuestions),
		Running:   running,
	}
	if len(ctx.SideQuestions) == 0 {
		return snap
	}
	snap.Label = untrackedSay(locales.EnvRegSectionSideQuestions)
	snap.HasContent = true
	items := ctx.SideQuestions
	snap.Render = func() {
		visible := items
		if len(visible) > contextPreviewLimit {
			visible = visible[:contextPreviewLimit]
		}
		ui.Column().Key("env-sideq-list").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			for idx, raw := range visible {
				it := raw
				title := strings.TrimSpace(it.Title)
				if title == "" {
					title = it.SessionID
				}
				var onClick func()
				if ctx.OnOpenSideQuestion != nil {
					pid, sid := ctx.Host.SessionID, it.SessionID
					onClick = func() { ctx.OnOpenSideQuestion(pid, sid) }
				}
				renderContextItemRow(contextItemRowSpec{
					key:         "env-sideq-" + strconv.Itoa(idx),
					icon:        icons.MessagesSquare,
					title:       title,
					actionLabel: locales.EnvRegOpenAction(),
					running:     it.Running,
					tooltip:     title,
					onClick:     onClick,
				})
			}
		})
	}
	return snap
}

type skillsProvider struct{}

// NewSkillsProvider 返回概览卡片「已用技能」分节提供器（PlaceOutput, Order 95）。
func NewSkillsProvider() SectionProvider { return skillsProvider{} }

func (skillsProvider) ID() environment.SectionID { return SectionSkills }
func (skillsProvider) Place() environment.Place  { return environment.PlaceOutput }
func (skillsProvider) Order() int                { return 95 }
func (skillsProvider) Title(ctx ProviderContext) string {
	return ctx.Messages.EnvRegSectionSkills()
}
func (skillsProvider) Attention(ProviderContext) string { return "" }

func (skillsProvider) Build(ctx ProviderContext) environment.SectionSnapshot {
	snap := environment.SectionSnapshot{
		ID:        SectionSkills,
		Place:     environment.PlaceOutput,
		Order:     95,
		Label:     ctx.Messages.EnvRegSectionSkills(),
		ShowCount: true,
		ItemCount: len(ctx.Skills),
	}
	if len(ctx.Skills) == 0 {
		return snap
	}
	snap.Label = untrackedSay(locales.EnvRegSectionSkills)
	snap.HasContent = true
	items := ctx.Skills
	snap.Render = func() {
		ui.Column().Key("env-skills-list").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			for idx, raw := range items {
				sk := raw
				name := strings.TrimSpace(sk.Name)
				if name == "" {
					continue
				}
				var onClick func()
				if fp := strings.TrimSpace(sk.FilePath); fp != "" && ctx.OnOpenSkillFile != nil {
					target := fp
					onClick = func() { ctx.OnOpenSkillFile(target) }
				}
				tip := strings.TrimSpace(sk.DisplayPath)
				if tip == "" {
					tip = name
				}
				renderContextItemRow(contextItemRowSpec{
					key:     "env-skill-" + strconv.Itoa(idx),
					icon:    icons.FileText,
					title:   name,
					tooltip: tip,
					onClick: onClick,
				})
			}
		})
	}
	return snap
}

type contextItemRowSpec struct {
	key         string
	icon        *ui.SVG
	title       string
	trailing    string
	actionLabel string
	tooltip     string
	running     bool
	danger      bool
	onClick     func()
}

func renderContextItemRow(spec contextItemRowSpec) {
	r := theme.Reader()
	interactive := spec.onClick != nil
	content := func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10), s.MinWidth(0)).Children(func() {
			ic := spec.icon
			if ic == nil {
				ic = icons.FileText
			}
			ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Icon(ic).Style(
					s.Width(contextRowIconSize), s.Height(contextRowIconSize),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						base := cur.InkFaint
						if spec.danger {
							base = cur.Danger
						} else if spec.running {
							base = cur.Accent
						}
						if !interactive {
							return s.TextColor(base)
						}
						return s.Of(s.TextColor(base), s.GroupHover(s.TextColor(cur.InkMuted)), theme.HoverAttr(cur.Animating))
					}),
				)
			})
			ui.Text(spec.title).Style(
				s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					base := cur.Ink.Alpha(0.86)
					if !interactive {
						return s.TextColor(base)
					}
					return s.Of(s.TextColor(base), s.GroupHover(s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
				}),
				s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
			)
			if spec.running {
				ui.Box().Style(
					s.Width(contextRunningDotSize), s.Height(contextRunningDotSize),
					s.Radius(contextRunningDotSize/2), s.NoShrink(true),
					s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
				).IgnoreInput(true)
			}
			if spec.trailing != "" {
				ui.Text(spec.trailing).Style(
					s.FontSize(theme.FontMicro), s.FontFeatures("tnum"),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					s.SingleLine(true), s.NoShrink(true),
				)
			}
			if spec.actionLabel != "" {
				ui.Text(spec.actionLabel).Style(
					s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(
							s.TextColor(cur.InkFaint),
							s.GroupHover(s.TextColor(cur.Accent)),
							s.GroupPressed(s.TextColor(cur.Accent)),
							theme.HoverAttr(cur.Animating),
						)
					}),
					s.SingleLine(true), s.NoShrink(true),
				)
			}
		})
	}
	if interactive {
		btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: spec.key, Label: func() string { return spec.title },
			Tone: primitive.ToneGhost, Radius: primitive.RadiusSM,
		}).Group().Style(
			s.Width(s.Fill), s.Height(contextRowHeight),
			s.Padding(0, theme.Space10), s.Align(s.Center), s.Justify(s.Start),
			s.Cursor(theme.ControlCursor()), s.Background(s.Transparent),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cur.RSM),
					s.Hover(s.Background(cur.CardHover)),
					s.Pressed(s.Background(cur.Elevated)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		)
		if spec.tooltip != "" {
			theme.AttachTooltip(btn, spec.tooltip, theme.TooltipLeft)
		}
		btn.OnClick(spec.onClick)
		btn.Children(content)
		return
	}
	box := ui.Box().Key(spec.key).Style(
		s.Width(s.Fill), s.Height(contextRowHeight),
		s.Padding(0, theme.Space10), s.Align(s.Center),
	)
	if spec.tooltip != "" {
		theme.AttachTooltip(box, spec.tooltip, theme.TooltipLeft)
	}
	box.Children(content)
}

func renderEnvViewAllLink(key, label string, onClick func()) {
	r := theme.Reader()
	btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key: key, Label: func() string { return label },
		Tone: primitive.ToneGhost, Radius: primitive.RadiusSM,
	}).Style(
		s.Height(24), s.Padding(0, theme.Space10), s.Cursor(theme.ControlCursor()),
		s.Align(s.Center), s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RSM),
				s.TextColor(cur.InkFaint),
				s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
				theme.HoverAttr(cur.Animating),
			)
		}),
	)
	btn.OnClick(onClick)
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.SingleLine(true))
	})
}
