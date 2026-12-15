// slider.go 将流式对话设置页的调参滑块与三段粒度选择器桥接至 L2 统一连续丝滑控件（form.TuningSliderRow / form.TuningSegmentRow）。
package streaming

import (
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/molecules/form"
)

type tuningSliderSpec struct {
	Key        string
	Label      string
	Min        float64
	Max        float64
	Step       float64
	DefaultVal float64
	ReadVal    func() float64
	ResetGen   ui.Reader[uint64]
	FormatVal  func(float64) string
	OnPreview  func(float64)
	OnCommit   func(float64)
}

type tuningSegmentItem = form.TuningSegmentItem

func buildTuningSliderRow(spec tuningSliderSpec) {
	form.TuningSliderRow(form.TuningSliderSpec{
		Key:          spec.Key,
		RowKey:       "stream-row-" + spec.Key,
		SliderKey:    "stream-slider-" + spec.Key,
		Label:        spec.Label,
		LabelWidth:   68,
		ValueWidth:   66,
		Min:          spec.Min,
		Max:          spec.Max,
		Step:         spec.Step,
		DefaultValue: spec.DefaultVal,
		ReadVal:      spec.ReadVal,
		ResetGen:     spec.ResetGen,
		FormatVal:    spec.FormatVal,
		OnPreview:    spec.OnPreview,
		OnCommit:     spec.OnCommit,
	})
}

func buildTuningSegmentRow(key, label string, items []tuningSegmentItem, activeIdx func() int, onSelect func(int)) {
	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key:        key,
		RowKey:     "stream-seg-row-" + key,
		ItemPrefix: "stream-seg-" + key + "-",
		Label:      label,
		LabelWidth: 68,
		Items:      items,
		ReadIndex:  activeIdx,
		OnSelect:   onSelect,
	})
}
