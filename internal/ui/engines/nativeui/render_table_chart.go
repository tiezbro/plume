// render_table_chart.go 实现 Table（复用 molecules/table）与 Chart 入口编排（数据归一化、卡片壳与图例）。
package nativeui

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/theme"
)

type tableColDef struct {
	Key     string
	Title   string
	Align   table.ColumnAlign
	Numeric bool
}

func extractTableColumns(raw any) []tableColDef {
	items := toSlice(raw)
	if len(items) == 0 {
		return nil
	}
	cols := make([]tableColDef, 0, len(items))
	for _, it := range items {
		switch v := it.(type) {
		case string:
			cols = append(cols, tableColDef{Key: v, Title: v})
		case map[string]any:
			key := propString(v, "key", "field", "name", "label", "title")
			title := propString(v, "label", "title", "header", "key", "field")
			if key == "" && title == "" {
				continue
			}
			if key == "" {
				key = title
			}
			if title == "" {
				title = key
			}
			align := table.AlignLeft
			switch strings.ToLower(propString(v, "align")) {
			case "center":
				align = table.AlignCenter
			case "right":
				align = table.AlignRight
			}
			num := propBool(v, "numeric", "number")
			if num && propString(v, "align") == "" {
				align = table.AlignRight
			}
			cols = append(cols, tableColDef{Key: key, Title: title, Align: align, Numeric: num})
		}
	}
	return cols
}

func inferColumnsFromRows(rows []any) []tableColDef {
	if len(rows) == 0 {
		return nil
	}
	if m, ok := rows[0].(map[string]any); ok {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]tableColDef, 0, len(keys))
		for _, k := range keys {
			out = append(out, tableColDef{Key: k, Title: k})
		}
		return out
	}
	if arr, ok := rows[0].([]any); ok {
		out := make([]tableColDef, 0, len(arr))
		for i := range arr {
			k := fmt.Sprintf("Col %d", i+1)
			out = append(out, tableColDef{Key: k, Title: k})
		}
		return out
	}
	return nil
}

func extractCellText(row any, key string, colIdx int) string {
	switch r := row.(type) {
	case map[string]any:
		return formatAny(r[key])
	case []any:
		if colIdx >= 0 && colIdx < len(r) {
			return formatAny(r[colIdx])
		}
	}
	return ""
}

func (r *renderCtx) renderTable(n *ResolvedNode) {
	pal := r.reader()
	inkCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	rows := toSlice(n.Props["rows"])
	cols := extractTableColumns(n.Props["columns"])
	if len(cols) == 0 {
		cols = inferColumnsFromRows(rows)
	}
	if len(cols) == 0 {
		return
	}
	specCols := make([]table.TableColumn, len(cols))
	for i, col := range cols {
		isNum := col.Numeric
		if !isNum && len(rows) > 0 {
			if _, err := strconv.ParseFloat(strings.TrimSpace(extractCellText(rows[0], col.Key, i)), 64); err == nil {
				isNum = true
			}
		}
		align := col.Align
		if isNum && align == table.AlignLeft {
			align = table.AlignRight
		}
		specCols[i] = table.TableColumn{Title: col.Title, Align: align, Numeric: isNum, Grow: 1}
	}
	key := r.nextKey("table")
	table.Table(table.TableSpec{
		Key:       key,
		Label:     propString(n.Props, "title", "label"),
		Columns:   specCols,
		RowCount:  func() int { return len(rows) },
		EmptyText: r.labels.EmptyTable,
		Compact:   propBool(n.Props, "compact"),
		Reduced:   r.opts.ReducedMotion,
		RenderCell: func(rowIdx, colIdx int) {
			txt := extractCellText(rows[rowIdx], cols[colIdx].Key, colIdx)
			ui.Text(txt).Style(s.FontSize(theme.FontSmall), s.TextColor(inkCol), s.SingleLine(true)).Selectable()
		},
	})
}

func extractSeriesKeys(raw any) []string {
	if raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case string:
		var out []string
		for _, part := range strings.Split(v, ",") {
			if t := strings.TrimSpace(part); t != "" {
				out = append(out, t)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, it := range v {
			if txt := strings.TrimSpace(formatAny(it)); txt != "" {
				out = append(out, txt)
			}
		}
		return out
	}
	return nil
}

func chartSeriesColors(p theme.Palette) [8]s.Color {
	return theme.ChartColors(p)
}

func chartSeriesColorOf(pal ui.Reader[theme.Palette], idx int) func() s.Color {
	return theme.ColorOf(pal, func(cur theme.Palette) s.Color {
		cols := chartSeriesColors(cur)
		return cols[idx%len(cols)]
	})
}

func (r *renderCtx) renderChart(n *ResolvedNode) {
	pal := r.reader()
	kind := strings.ToLower(propString(n.Props, "kind", "type"))
	if kind == "" {
		kind = "bar"
	}
	data := toSlice(n.Props["data"])
	if len(data) == 0 {
		return
	}
	xKey := propString(n.Props, "x")
	if xKey == "" {
		xKey = "x"
	}
	yKeys := extractSeriesKeys(n.Props["y"])
	if len(yKeys) == 0 {
		yKeys = []string{"y"}
	}
	unit := propString(n.Props, "unit")
	title := propString(n.Props, "title")
	height := float32(propFloat(n.Props, 196, "height"))
	if !(height >= 120 && height <= 420) {
		height = 196
	}

	xLabels := make([]string, len(data))
	seriesVals := make([][]float64, len(yKeys))
	for si := range yKeys {
		seriesVals[si] = make([]float64, len(data))
	}
	minVal, maxVal := 0.0, 0.0
	for i, item := range data {
		xLabels[i] = extractCellText(item, xKey, 0)
		for si, yk := range yKeys {
			v := toFloat(extractCellRaw(item, yk, si+1))
			if math.IsNaN(v) || math.IsInf(v, 0) {
				v = 0
			}
			seriesVals[si][i] = v
			minVal = min(minVal, v)
			maxVal = max(maxVal, v)
		}
	}
	if maxVal == minVal || math.IsNaN(minVal) || math.IsInf(minVal, 0) || math.IsNaN(maxVal) || math.IsInf(maxVal, 0) {
		minVal, maxVal = 0, 1
	}

	palReduced := theme.ReducedOf(pal)
	isReduced := func() bool {
		return r.opts.ReducedMotion || palReduced()
	}

	key := r.nextKey("chart")
	hoverReadout := ui.NewSignal("")
	card := ui.Column().Key(key).Style(
		s.Width(s.Fill), s.Padding(theme.Space12, theme.Space16), s.Gap(theme.Space12),
		s.BorderWidth(1),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	)
	card.Children(func() {
		mutedCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })
		inkCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, theme.Space4, 0), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true), s.Gap(theme.Space8)).Children(func() {
			if title != "" {
				ui.Text(title).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(inkCol))
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space10), s.Wrap(true)).Children(func() {
				if kind != "pie" && len(yKeys) > 1 {
					for si, yk := range yKeys {
						ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
							ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(chartSeriesColorOf(pal, si)))
							ui.Text(yk).Style(s.FontSize(theme.FontCaption), s.TextColor(mutedCol), s.SingleLine(true))
						})
					}
				}
				// 固定单行高度承接悬停动态数据提示，悬停/移出时零布局跳动。
				ui.Text(hoverReadout.Get).Style(
					s.FontSize(theme.FontCaption), s.FontFeatures("tnum"),
					s.TextColor(mutedCol), s.SingleLine(true),
				)
			})
		})
		if kind == "pie" {
			renderPieChartNative(pal, key, xLabels, seriesVals[0], unit, height, isReduced, hoverReadout)
			return
		}
		renderCartesianChartNative(pal, key, kind, title, xLabels, yKeys, seriesVals, minVal, maxVal, unit, height, isReduced, hoverReadout)
	})
}

func extractCellRaw(row any, key string, colIdx int) any {
	switch r := row.(type) {
	case map[string]any:
		return r[key]
	case []any:
		if colIdx >= 0 && colIdx < len(r) {
			return r[colIdx]
		}
	}
	return nil
}
