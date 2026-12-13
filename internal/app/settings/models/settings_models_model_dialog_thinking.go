// settings_models_model_dialog_thinking.go 管理模型编辑弹窗的响应式表单信号、输入校验与标准思考档位选择器。
package models

import (
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/providers"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

type modelEditorSignals struct {
	id          *ui.Signal[string]
	name        *ui.Signal[string]
	ctx         *ui.Signal[string]
	out         *ui.Signal[string]
	imageOut    *ui.Signal[bool]
	thinking    *ui.Signal[bool]
	images      *ui.Signal[bool]
	tools       *ui.Signal[bool]
	prices      [4]*ui.Signal[string]
	errText     *ui.Signal[string]
	thinkingRev *ui.Signal[uint64]
}

func syncModelIDDerivedFields(d *state.ModelEditorModalState) {
	if d.ModelID == d.LastModelID {
		return
	}
	if strings.TrimSpace(d.Name) == "" || d.Name == d.LastModelID {
		d.Name = d.ModelID
	}
	if !d.ImageTouched {
		d.ImageOutput = llm.IsImageModelID(d.ModelID)
	}
	d.LastModelID = d.ModelID
}

func newModelEditorSignals(d *state.ModelEditorModalState) *modelEditorSignals {
	syncModelIDDerivedFields(d)
	ms := &modelEditorSignals{
		id:          ui.NewSignal(d.ModelID),
		name:        ui.NewSignal(d.Name),
		ctx:         ui.NewSignal(d.ContextWindow),
		out:         ui.NewSignal(d.MaxOutputTokens),
		imageOut:    ui.NewSignal(d.ImageOutput),
		thinking:    ui.NewSignal(d.SupportsThinking),
		images:      ui.NewSignal(d.SupportsImages),
		tools:       ui.NewSignal(d.SupportsTools),
		errText:     ui.NewSignal(d.ErrText),
		thinkingRev: ui.NewSignal(uint64(0)),
	}
	for i := range ms.prices {
		ms.prices[i] = ui.NewSignal(d.Prices[i])
	}
	return ms
}

func (ms *modelEditorSignals) syncFrom(d *state.ModelEditorModalState) {
	syncModelIDDerivedFields(d)
	if ms.id.Peek() != d.ModelID {
		ms.id.Set(d.ModelID)
	}
	if ms.name.Peek() != d.Name {
		ms.name.Set(d.Name)
	}
	if ms.ctx.Peek() != d.ContextWindow {
		ms.ctx.Set(d.ContextWindow)
	}
	if ms.out.Peek() != d.MaxOutputTokens {
		ms.out.Set(d.MaxOutputTokens)
	}
	if ms.imageOut.Peek() != d.ImageOutput {
		ms.imageOut.Set(d.ImageOutput)
	}
	if ms.thinking.Peek() != d.SupportsThinking {
		ms.thinking.Set(d.SupportsThinking)
	}
	if ms.images.Peek() != d.SupportsImages {
		ms.images.Set(d.SupportsImages)
	}
	if ms.tools.Peek() != d.SupportsTools {
		ms.tools.Set(d.SupportsTools)
	}
	for i := range ms.prices {
		if ms.prices[i].Peek() != d.Prices[i] {
			ms.prices[i].Set(d.Prices[i])
		}
	}
	if ms.errText.Peek() != d.ErrText {
		ms.errText.Set(d.ErrText)
	}
	ms.thinkingRev.Set(ms.thinkingRev.Peek() + 1)
}

// parseModelPrice 解析一个价格框：空是「未设置」，否则要是有限且不为负的数。
func parseModelPrice(raw string) (value *float64, ok bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil, true
	}
	v, err := strconv.ParseFloat(text, 64)
	if err != nil || v < 0 || math.IsInf(v, 0) || math.IsNaN(v) {
		return nil, false
	}
	return &v, true
}

type modelEditorValidation struct {
	trimmedID       string
	ctxVal          int
	outVal          int
	ctxOK           bool
	outOK           bool
	parsed          [4]*float64
	priceValid      [4]bool
	pricesOK        bool
	pricingEmpty    bool
	pricingComplete bool
	ready           bool
	stored          *llm.ModelPricing
}

func computeModelValidation(d *state.ModelEditorModalState, id, ctxRaw, outRaw string, imageOut bool, prices [4]string) modelEditorValidation {
	v := modelEditorValidation{
		trimmedID:    strings.TrimSpace(id),
		pricesOK:     true,
		pricingEmpty: true,
	}
	ctxVal, ctxErr := strconv.Atoi(strings.TrimSpace(ctxRaw))
	outVal, outErr := strconv.Atoi(strings.TrimSpace(outRaw))
	v.ctxVal, v.outVal = ctxVal, outVal
	v.ctxOK = ctxErr == nil && ctxVal > 0 && ctxVal <= 100_000_000
	v.outOK = outErr == nil && outVal > 0 && outVal <= ctxVal
	for i, raw := range prices {
		v.parsed[i], v.priceValid[i] = parseModelPrice(raw)
		v.pricesOK = v.pricesOK && v.priceValid[i]
		v.pricingEmpty = v.pricingEmpty && strings.TrimSpace(raw) == ""
	}
	isChatGPT := d.ProviderID == providers.ChatGPTProviderID
	v.pricingComplete = v.parsed[0] != nil && v.parsed[1] != nil
	pricingOK := isChatGPT || (v.pricesOK && (v.pricingComplete || v.pricingEmpty))
	limitsOK := imageOut || (v.ctxOK && v.outOK)
	v.ready = v.trimmedID != "" && limitsOK && pricingOK
	v.stored = d.StoredPricing
	if prices != d.PricesAtStore {
		v.stored = nil
	}
	return v
}

func buildModelThinkingLevels(d *state.ModelEditorModalState, rev *ui.Signal[uint64], m locales.Messages) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	isSelected := func(level llm.ThinkingEffort) bool {
		_ = rev.Get()
		for _, option := range llm.ModelThinkingOptions(true, llm.EncodeThinkingOptions(d.ThinkingOptions)) {
			if option.ID == level {
				return true
			}
		}
		return false
	}

	ui.Column().Key("medit-thinking-levels").Style(s.Width(s.Fill), s.Gap(theme.Space6), s.Padding(theme.Space4, theme.Space12)).Children(func() {
		ui.Text(m.ModelEditorThinkingLevels()).Style(s.FontSize(theme.FontLabel), s.TextColor(ink))
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.GapX(theme.Space4), s.GapY(theme.Space4)).Children(func() {
			for _, rawLevel := range llm.StandardThinkingLevels {
				level := rawLevel
				label := kit.ThinkingEffortOption(level).Label(m)
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:      "medit-thinking-level-" + string(level),
					Label:    func() string { return label },
					Tone:     primitive.ToneBare,
					Radius:   primitive.RadiusBtn,
					Padding:  s.Padding(theme.Space4, theme.Space8),
					Selected: func() bool { return isSelected(level) },
					ExtraStyle: []s.Attr{
						s.BorderWidth(1),
						s.Dynamic(func() s.Attr {
							cur := r.Get()
							bg := cur.Input
							if isSelected(level) {
								bg = cur.Elevated
							}
							return s.Of(
								s.Background(bg), s.BorderColor(cur.Line),
								s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating),
							)
						}),
					},
					OnClick: func() {
						current := llm.ModelThinkingOptions(true, llm.EncodeThinkingOptions(d.ThinkingOptions))
						selected := make(map[llm.ThinkingEffort]bool, len(current))
						for _, option := range current {
							selected[option.ID] = true
						}
						selected[level] = !selected[level]
						levels := make([]llm.ThinkingEffort, 0, len(selected))
						for _, candidate := range llm.StandardThinkingLevels {
							if selected[candidate] {
								levels = append(levels, candidate)
							}
						}
						d.ThinkingOptions = llm.ThinkingOptionsWithLevels(current, levels)
						rev.Set(rev.Peek() + 1)
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Text(label).Style(s.FontSize(theme.FontLabel), s.TextColor(ink), s.SingleLine(true))
					},
				})
			}
		})
		ui.Text(m.ModelEditorThinkingLevelsDetail()).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(inkFaint))
	})
}
