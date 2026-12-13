// panel_preview_doc.go 实现办公文档与 SQLite 只读预览（磁盘路径与 MCP 内存源双通道、docgrid 网格与受限只读 WebView）。
package preview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/plugin/builtin/documents"
	"plume/internal/ui/molecules/docgrid"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type docPreviewRuntimeState struct {
	Preview   *documents.Preview
	GridData  []docgrid.TableData
	GridState docgrid.State
	SessionID string
}

func isPreviewDocumentExt(ext string) bool {
	return documents.IsSupportedExt(ext)
}

func buildDocRuntimeState(prev *documents.Preview, sessionID string) *docPreviewRuntimeState {
	rt := &docPreviewRuntimeState{
		Preview:   prev,
		SessionID: sessionID,
	}
	if prev != nil && prev.Kind == documents.KindGrid {
		rt.GridData = convertToDocGridTables(prev.Tables)
	}
	return rt
}

func convertToDocGridTables(src []documents.GridTable) []docgrid.TableData {
	if len(src) == 0 {
		return nil
	}
	out := make([]docgrid.TableData, len(src))
	for i, t := range src {
		rows := make([][]docgrid.Cell, len(t.Rows))
		for rIdx, r := range t.Rows {
			row := make([]docgrid.Cell, len(r))
			for cIdx, cell := range r {
				row[cIdx] = docgrid.Cell{Text: cell.Text, Numeric: cell.Numeric, Null: cell.Null}
			}
			rows[rIdx] = row
		}
		out[i] = docgrid.TableData{
			Name: t.Name, Kind: t.Kind, Headers: t.Headers,
			ShowRowNumbers: t.ShowRowNumbers, RowNumbers: t.RowNumbers, Rows: rows,
			TotalRows: t.TotalRows, TotalCols: t.TotalCols,
			TruncatedRows: t.TruncatedRows, TruncatedCols: t.TruncatedCols,
		}
	}
	return out
}

func docMemorySessionID(h *Host, tabID int) string {
	if rt := h.docStateFor(tabID); rt != nil {
		return strings.TrimSpace(rt.SessionID)
	}
	return ""
}

func (a *view) shouldRouteMemoryDocToSessionPanel(targetSID string) bool {
	if targetSID == "" || targetSID == a.currentID() {
		return false
	}
	if a.currentID() != "" {
		return true
	}
	if a.panels.SessionPanels != nil && a.panels.SessionPanels[targetSID] != nil {
		return true
	}
	_, exists := a.findSession(targetSID)
	return exists
}

func (a *view) openMemoryDocumentPreview(sessionID, docID, name string, data []byte) error {
	cleanID := strings.TrimSpace(docID)
	cleanName := filepath.Base(strings.TrimSpace(name))
	if cleanID == "" || cleanName == "" || cleanName == "." {
		return documents.WrapError(errors.New("缺少有效的内存文档标识或文件名"))
	}
	if !documents.IsSupportedExt(filepath.Ext(cleanName)) {
		return documents.ErrUnsupportedFormat
	}
	if len(data) > documents.MaxFileBytes {
		return documents.ErrFileTooLarge
	}

	targetSID := strings.TrimSpace(sessionID)
	effectiveSID := targetSID
	if effectiveSID == "" {
		effectiveSID = a.currentID()
	}
	cloned := bytes.Clone(data)

	// 后台非当前激活会话：写入 SessionPanels[targetSID]，绝不弹出覆盖当前激活会话面板。
	if a.shouldRouteMemoryDocToSessionPanel(targetSID) {
		sp := a.ensureSessionPanel(targetSID)
		sp.Open = true
		for _, tab := range sp.Tabs {
			if tab != nil && tab.Kind == state.PanelPreview && tab.Preview != nil &&
				tab.Preview.DocMemoryID == cleanID && docMemorySessionID(a.host, tab.Id) == targetSID {
				st := tab.Preview
				st.DocMemoryName, st.DocMemoryBytes = cleanName, cloned
				st.RelPath, st.SizeBytes = cleanName, int64(len(cloned))
				sp.ActiveTabID = tab.Id
				a.loadMemoryDocumentPreview(tab.Id, st, targetSID)
				return nil
			}
		}
		a.panels.NextPanelTabID++
		st := &state.PreviewPanelState{
			RelPath: cleanName, Mode: state.PreviewLoading, SizeBytes: int64(len(cloned)),
			DocMemoryID: cleanID, DocMemoryName: cleanName, DocMemoryBytes: cloned,
		}
		tab := &state.PanelTab{Id: a.panels.NextPanelTabID, Kind: state.PanelPreview, Preview: st}
		sp.Tabs = append(sp.Tabs, tab)
		sp.ActiveTabID = tab.Id
		a.loadMemoryDocumentPreview(tab.Id, st, targetSID)
		return nil
	}

	a.closePanelAddMenu()
	a.panels.PanelOpen = true
	for _, tab := range a.panels.PanelTabs {
		if tab.Kind == state.PanelPreview && tab.Preview != nil && tab.Preview.DocMemoryID == cleanID {
			owner := docMemorySessionID(a.host, tab.Id)
			if owner != "" && effectiveSID != "" && owner != effectiveSID {
				continue
			}
			st := tab.Preview
			st.DocMemoryName, st.DocMemoryBytes = cleanName, cloned
			st.RelPath, st.SizeBytes = cleanName, int64(len(cloned))
			a.dropActiveStartTab()
			a.panels.ActivePanelTabID = tab.Id
			a.panels.PanelHeader.RevealActiveTab = true
			a.loadMemoryDocumentPreview(tab.Id, st, effectiveSID)
			a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
			return nil
		}
	}

	a.panels.NextPanelTabID++
	st := &state.PreviewPanelState{
		RelPath: cleanName, Mode: state.PreviewLoading, SizeBytes: int64(len(cloned)),
		DocMemoryID: cleanID, DocMemoryName: cleanName, DocMemoryBytes: cloned,
	}
	tab := &state.PanelTab{Id: a.panels.NextPanelTabID, Kind: state.PanelPreview, Preview: st}
	a.insertPanelTab(tab)
	a.loadMemoryDocumentPreview(tab.Id, st, effectiveSID)
	a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
	return nil
}

func (a *view) loadDiskDocumentPreview(
	ctx context.Context,
	tabID int,
	st *state.PreviewPanelState,
	sessionID string,
	filePath string,
	size int64,
	modTime time.Time,
	commit func(onStale func(), apply func(resolvedTabID int)),
	commitError func(errText string, size int64, modTime time.Time),
) {
	prev, err := documents.ParseFile(ctx, filePath)
	if ctx.Err() != nil && !errors.Is(err, documents.ErrParseTimeout) {
		return
	}
	if err != nil {
		commitError(err.Error(), size, modTime)
		return
	}
	rt := buildDocRuntimeState(prev, sessionID)
	commit(nil, func(resolvedTabID int) {
		if resolvedTabID <= 0 {
			resolvedTabID = tabID
		}
		st.SizeBytes = size
		st.ModTime = modTime
		a.host.setDocState(resolvedTabID, rt)
		st.DocWebViewFailed = false
		st.Mode = state.PreviewDocument
	})
}

func (a *view) loadMemoryDocumentPreview(tabID int, st *state.PreviewPanelState, sessionID string) {
	if st == nil || st.DocMemoryID == "" {
		return
	}
	if tabID <= 0 {
		tabID = a.tabIDForPreviewState(st)
	}
	// 先取出已克隆的只读字节快照与原归属会话再重置媒体资源，避免重载时读到空切片或丢失会话隔离归属。
	raw := st.DocMemoryBytes
	size := int64(len(raw))
	name := st.DocMemoryName
	if name == "" {
		name = st.RelPath
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = docMemorySessionID(a.host, tabID)
	}
	if sid == "" {
		sid = a.currentID()
	}
	// 当 tabID <= 0（或 host == nil）时仅在局部栈上持有临时态，不写入 Host.docStates。
	localRT := &docPreviewRuntimeState{SessionID: sid}

	st.StopLoad()
	ctx, cancel := context.WithCancel(context.Background())
	st.LoadCtx, st.LoadCancel = ctx, cancel
	st.LoadGen++
	gen := st.LoadGen
	st.Loading = true
	st.ClearMediaResources()
	st.ErrText = ""
	st.DocWebViewFailed = false
	st.Mode = state.PreviewLoading
	st.ContentGen++
	a.host.setDocState(tabID, localRT)

	applyResult := func(targetTabID int, prev *documents.Preview, err error) {
		if st.LoadGen != gen {
			return
		}
		if targetTabID <= 0 {
			targetTabID = a.tabIDForPreviewState(st)
		}
		st.Loading = false
		st.ClearMediaResources()
		st.SizeBytes = size
		if err != nil {
			localRT = &docPreviewRuntimeState{SessionID: sid}
			a.host.setDocState(targetTabID, localRT)
			st.Mode = state.PreviewError
			st.ErrText = err.Error()
		} else {
			localRT = buildDocRuntimeState(prev, sid)
			a.host.setDocState(targetTabID, localRT)
			st.Mode = state.PreviewDocument
		}
		st.ContentGen++
		a.signals.Notify(kit.DomainPanel)
		if a.host != nil && a.host.WindowSyncer != nil {
			a.host.WindowSyncer.NotifyPopoutWindows()
		}
	}

	// 无头测试未注入 Dispatch 队列时同步解析，避免异步回调落空。
	update := a.rt.DispatchFn()
	if update == nil {
		prev, err := documents.ParseBytes(ctx, name, raw)
		applyResult(tabID, prev, err)
		return
	}

	go func() {
		prev, err := documents.ParseBytes(ctx, name, raw)
		if ctx.Err() != nil && !errors.Is(err, documents.ErrParseTimeout) {
			return
		}
		update(func() { applyResult(tabID, prev, err) })
	}()
}

func (a *view) buildDocumentPreviewPane(tab *state.PanelTab, st *state.PreviewPanelState) {
	c, pal := ui.Current(), theme.Reader()
	var tabID int
	if tab != nil {
		tabID = tab.Id
	}
	rt := a.host.docStateFor(tabID)
	if rt == nil || rt.Preview == nil {
		// 文档预览各占位/表格的文案经组件转进子体，无法被认领：以语言为键只重建对应这块。
		ui.DynamicOn(c.Locale, func(loc string) {
			kit.PanelPlaceholder(kit.PlaceholderSpec{
				Key:       fmt.Sprintf("prev-doc-empty-%d", tabID),
				Icon:      icons.FileText,
				IconSize:  24,
				IconColor: pal.Peek().InkFaint,
				Title:     func() string { return locales.In(loc).PreviewOpenFailedTitle() },
				Subtitle:  func() string { return st.ErrText },
			})
		})
		return
	}

	if rt.Preview.Kind == documents.KindGrid {
		ui.DynamicOn(c.Locale, func(loc string) {
			m := locales.In(loc)
			badge := m.DocPrevReadOnlyBadge()
			if st.DocMemoryID != "" {
				badge = m.DocPrevMemoryBadge()
			}
			docgrid.Build(&rt.GridState, docgrid.Spec{
				Key:             fmt.Sprintf("prev-doc-grid-%d-%d", tab.Id, st.ContentGen),
				Tables:          rt.GridData,
				TotalTables:     rt.Preview.TotalTables,
				TruncatedTables: rt.Preview.TruncatedTables,
				Reduced:         a.reduceMotion(),
				Labels: docgrid.Labels{
					EmptyNoTables:  m.DocPrevNoTables(),
					EmptyTable:     m.DocPrevEmptyTable(),
					RowCountText:   m.DocPrevRowCount,
					RowPartialText: m.DocPrevRowCountPartial,
					ColTruncText:   m.DocPrevColTruncated,
					TableTruncText: m.DocPrevTableTruncated,
					ReadOnlyBadge:  badge,
				},
			})
		})
		return
	}

	// Word / PPT 静态安全 HTML 渲染：单只读 Untrusted WebView，严格 CSP 与导航拦截。
	a.ensureDocWebView(st, rt)
	if st.DocWebView != nil && !st.DocWebView.IsDestroyed() {
		ui.WebView(st.DocWebView).Key(fmt.Sprintf("prev-doc-wv-%d-%d", tab.Id, st.ContentGen)).
			Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		return
	}

	ui.DynamicOn(c.Locale, func(loc string) {
		m := locales.In(loc)
		fallbackSub := m.DocPrevWebViewFallback()
		if st.Path == "" {
			fallbackSub = m.DocPrevMemoryFallback()
		}
		title := st.RelPath
		if st.Path != "" {
			title = filepath.Base(st.Path)
		}
		kit.PanelPlaceholder(kit.PlaceholderSpec{
			Key:      fmt.Sprintf("prev-doc-fb-%d", tab.Id),
			Icon:     icons.FileText,
			Title:    func() string { return title },
			Subtitle: func() string { return fallbackSub },
			Actions: func() {
				if st.Path == "" {
					return
				}
				a.buildPreviewOpenRevealActions(fmt.Sprintf("prev-doc-%d", tab.Id), st.Path, true, st)
			},
		})
	})
}
