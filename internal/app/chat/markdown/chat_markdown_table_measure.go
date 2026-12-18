// chat_markdown_table_measure.go 维护 Markdown 表格单元格自然宽度测量、多维版本失效缓存与跨块重建运行时槽位。
package markdown

import (
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/app/chat/filelink"
	"plume/internal/ui/engines/markdown"
)

type tableRowData struct {
	header     bool
	cellsStart int
}

type TableMeasureCache struct {
	valid       bool
	tableIdx    int
	nextIdx     int
	cols        int
	fontSize    float32
	codeSize    float32
	padX        float32
	font        string
	codeFont    string
	Cwd         string
	resolveRev  uint64
	linkIconRev uint64
	ImageRev    uint64
	src         string
	ColWidths   []float32
	rows        []tableRowData
	cellsFlat   []int
}

type tableRuntimeKey struct {
	tableKey string
	docOpts  *markdown.Options
}

type tableRuntimeState struct {
	measure TableMeasureCache
	grow    tableGrowState
	scroll  *ui.ScrollState
}

const tableRuntimeCap = 256

var (
	tableRuntimeMap   sync.Map
	tableRuntimeCount atomic.Int32
)

// lookupTableRuntime 按 (paneID, sessionID, msgID, start) 严格隔离表格测量与横向滚动状态，
// 杜绝同窗格多条消息共享 *ui.ScrollState 互相劫持横向滚动；文档预览（msgID<=0）附加 opts 指针隔离。
func lookupTableRuntime(tableKey string, msgID int, opts *markdown.Options) *tableRuntimeState {
	var docOpts *markdown.Options
	if msgID <= 0 {
		docOpts = opts
	}
	if tableKey == "" && docOpts == nil {
		return &tableRuntimeState{scroll: ui.NewScrollState()}
	}
	key := tableRuntimeKey{tableKey: tableKey, docOpts: docOpts}
	if raw, ok := tableRuntimeMap.Load(key); ok {
		return raw.(*tableRuntimeState)
	}
	if tableRuntimeCount.Load() >= tableRuntimeCap {
		tableRuntimeMap.Clear()
		tableRuntimeCount.Store(0)
	}
	fresh := &tableRuntimeState{scroll: ui.NewScrollState()}
	actual, loaded := tableRuntimeMap.LoadOrStore(key, fresh)
	if !loaded {
		tableRuntimeCount.Add(1)
	}
	return actual.(*tableRuntimeState)
}

func (a *view) measureMarkdownTable(
	cache *TableMeasureCache,
	d *parser.Document,
	tableIdx int,
	th *markdown.Theme,
	padX, minCellW float32,
	cwd string,
	imageRev uint64,
) *TableMeasureCache {
	return a.measureMarkdownTableFor(cache, d, tableIdx, th, padX, minCellW, cwd, a.app.ActiveSessionID(), imageRev)
}

func (a *view) measureMarkdownTableFor(
	mc *TableMeasureCache,
	d *parser.Document,
	tableIdx int,
	th *markdown.Theme,
	padX, minCellW float32,
	cwd, sessionID string,
	imageRev uint64,
) *TableMeasureCache {
	if mc == nil {
		mc = &TableMeasureCache{}
	}
	b := d.Block(tableIdx)
	cols := len(b.Align)
	src := d.Source()[b.Start:b.End]
	resolveRev := filelink.WorkspaceResolveRevisionFor(a.app, sessionID)
	linkIconRev := filelink.MarkdownWorkspaceIndexes.Revision.Load()
	if mc.valid &&
		mc.tableIdx == tableIdx &&
		mc.nextIdx == b.Next &&
		mc.cols == cols &&
		mc.fontSize == th.FontSize &&
		mc.codeSize == th.CodeSize &&
		mc.padX == padX &&
		mc.font == th.Font &&
		mc.codeFont == th.CodeFont &&
		mc.Cwd == cwd &&
		mc.resolveRev == resolveRev &&
		mc.linkIconRev == linkIconRev &&
		mc.ImageRev == imageRev &&
		mc.src == src {
		return mc
	}
	if cap(mc.ColWidths) < cols {
		mc.ColWidths = make([]float32, cols)
	} else {
		mc.ColWidths = mc.ColWidths[:cols]
		clear(mc.ColWidths)
	}
	mc.rows = mc.rows[:0]
	mc.cellsFlat = mc.cellsFlat[:0]
	for r := tableIdx + 1; r < b.Next; r = d.Block(r).Next {
		rb := d.Block(r)
		base := len(mc.cellsFlat)
		for range cols {
			mc.cellsFlat = append(mc.cellsFlat, -1)
		}
		k := 0
		for cell := r + 1; cell < rb.Next && k < cols; cell = d.Block(cell).Next {
			w := ui.Untrack(func() float32 { return markdown.MeasureCell(cell, rb.Header) })
			mc.cellsFlat[base+k] = cell
			mc.ColWidths[k] = max(mc.ColWidths[k], w+2*padX+2)
			k++
		}
		mc.rows = append(mc.rows, tableRowData{header: rb.Header, cellsStart: base})
	}
	for k := range mc.ColWidths {
		if mc.ColWidths[k] < minCellW {
			mc.ColWidths[k] = minCellW
		}
	}
	mc.valid = true
	mc.tableIdx = tableIdx
	mc.nextIdx = b.Next
	mc.cols = cols
	mc.fontSize = th.FontSize
	mc.codeSize = th.CodeSize
	mc.padX = padX
	mc.font = th.Font
	mc.codeFont = th.CodeFont
	mc.Cwd = cwd
	mc.resolveRev = resolveRev
	mc.linkIconRev = linkIconRev
	mc.ImageRev = imageRev
	mc.src = src
	return mc
}
