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
	statewf "plume/internal/app/state/workflow"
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

func docMemorySessionID(st *TabState) string {
	if st == nil {
		return ""
	}
	if st.Doc != nil && strings.TrimSpace(st.Doc.SessionID) != "" {
		return strings.TrimSpace(st.Doc.SessionID)
	}
	return strings.TrimSpace(st.Owner.SessionID)
}

func (a *view) isBackgroundMemoryDocSession(targetSID string) bool {
	if targetSID == "" || targetSID == a.app.CurrentID {
		return false
	}
	if a.app.CurrentID != "" {
		return true
	}
	_, exists := a.app.FindSession(targetSID)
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
		effectiveSID = a.app.CurrentID
	}
	cloned := bytes.Clone(data)

	var ref statewf.PanelTabRef
	var active bool
	if a.host.EnsureMemoryDocTab != nil {
		ref, active = a.host.EnsureMemoryDocTab(effectiveSID, cleanID)
		if !ref.Valid() {
			return documents.WrapError(errors.New("无法为内存文档分配预览标签"))
		}
	} else {
		active = !a.isBackgroundMemoryDocSession(targetSID)
		for _, id := range a.host.sortedTabIDs() {
			st := a.host.tabs[id]
			if st == nil || st.DocMemoryID != cleanID {
				continue
			}
			owner := docMemorySessionID(st)
			if owner != effectiveSID {
				continue
			}
			ref = statewf.PanelTabRef{ID: id, Kind: string(state.PanelPreview), Owner: st.Owner}
			break
		}
		if ref.ID <= 0 {
			ref = statewf.PanelTabRef{
				ID:    a.host.allocLocalTabID(),
				Kind:  string(state.PanelPreview),
				Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: effectiveSID},
			}
		}
	}

	if active {
		a.closePanelAddMenu()
	}

	st := a.host.tabState(ref.ID)
	if st != nil {
		if norm := ref.Owner.Normalized(); norm != (statewf.PanelOwnerKey{}) {
			st.Owner = norm
		}
		if st.Owner.SessionID == "" && effectiveSID != "" {
			st.Owner.SessionID = effectiveSID
		}
		st.Visible = active
		st.DocMemoryID = cleanID
		st.DocMemoryName, st.DocMemoryBytes = cleanName, cloned
		st.RelPath, st.SizeBytes = cleanName, int64(len(cloned))
	} else {
		owner := ref.Owner.Normalized()
		if owner.SessionID == "" && effectiveSID != "" {
			owner.SessionID = effectiveSID
		}
		st = &TabState{
			Owner: owner, Visible: active, TreeKey: previewTreeKey(ref.ID),
			RelPath: cleanName, Mode: ModeLoading, SizeBytes: int64(len(cloned)),
			DocMemoryID: cleanID, DocMemoryName: cleanName, DocMemoryBytes: cloned,
		}
		a.host.setTabState(ref.ID, st)
	}

	a.loadMemoryDocumentPreview(ref.ID, st, effectiveSID)
	if active {
		a.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	}
	return nil
}

func (a *view) loadDiskDocumentPreview(
	ctx context.Context,
	st *TabState,
	sessionID string,
	filePath string,
	size int64,
	modTime time.Time,
	commit func(onStale func(), apply func()),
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
	commit(nil, func() {
		st.SizeBytes = size
		st.ModTime = modTime
		st.Doc = rt
		st.DocWebViewFailed = false
		st.Mode = ModeDocument
	})
}

func (a *view) loadMemoryDocumentPreview(tabID int, st *TabState, sessionID string) {
	if st == nil || st.DocMemoryID == "" {
		return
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
		sid = docMemorySessionID(st)
	}
	if sid == "" {
		sid = a.app.CurrentID
	}

	st.StopLoad()
	ctx, cancel := context.WithCancel(context.Background())
	st.LoadCtx, st.LoadCancel = ctx, cancel
	st.LoadGen++
	gen := st.LoadGen
	st.Loading = true
	st.ClearMediaResources()
	st.ErrText = ""
	st.DocWebViewFailed = false
	st.Mode = ModeLoading
	st.ContentGen++
	st.Doc = &docPreviewRuntimeState{SessionID: sid}

	applyResult := func(prev *documents.Preview, err error) {
		if st.LoadGen != gen {
			return
		}
		st.Loading = false
		st.ClearMediaResources()
		st.SizeBytes = size
		if err != nil {
			st.Doc = &docPreviewRuntimeState{SessionID: sid}
			st.Mode = ModeError
			st.ErrText = err.Error()
		} else {
			st.Doc = buildDocRuntimeState(prev, sid)
			st.Mode = ModeDocument
		}
		st.ContentGen++
		a.app.Signals.Notify(kit.DomainPanel)
		a.notifyPopoutWindows()
	}

	// 无头测试未注入 Dispatch 队列时同步解析，避免异步回调落空。
	update := a.app.RT.DispatchFn()
	if update == nil {
		prev, err := documents.ParseBytes(ctx, name, raw)
		applyResult(prev, err)
		return
	}

	go func() {
		prev, err := documents.ParseBytes(ctx, name, raw)
		if ctx.Err() != nil && !errors.Is(err, documents.ErrParseTimeout) {
			return
		}
		update(func() { applyResult(prev, err) })
	}()
}

func (a *view) buildDocumentPreviewPane(tabID int, st *TabState) {
	c, pal := ui.Current(), theme.Reader()
	rt := st.Doc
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
				Key:             fmt.Sprintf("prev-doc-grid-%d-%d", tabID, st.ContentGen),
				Tables:          rt.GridData,
				TotalTables:     rt.Preview.TotalTables,
				TruncatedTables: rt.Preview.TruncatedTables,
				Reduced:         a.app.ReduceMotion(),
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
		ui.WebView(st.DocWebView).Key(fmt.Sprintf("prev-doc-wv-%d-%d", tabID, st.ContentGen)).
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
			Key:      fmt.Sprintf("prev-doc-fb-%d", tabID),
			Icon:     icons.FileText,
			Title:    func() string { return title },
			Subtitle: func() string { return fallbackSub },
			Actions: func() {
				if st.Path == "" {
					return
				}
				a.buildPreviewOpenRevealActions(fmt.Sprintf("prev-doc-%d", tabID), st.Path, true, st)
			},
		})
	})
}
