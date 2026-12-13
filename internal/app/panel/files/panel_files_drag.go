// panel_files_drag.go 管理文件树内指针拖拽状态、目录悬停自动展开与松手移动/复制结算。
package files

import (
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace"
)

func cancelDragHoverTimer(st *state.FilesPanelState) {
	if st == nil || st.DragHoverCancel == nil {
		return
	}
	cancel := st.DragHoverCancel
	st.DragHoverCancel = nil
	cancel()
}

func ResetFilesDragState(st *state.FilesPanelState) {
	cancelDragHoverTimer(st)
	st.DragActivePath = ""
	st.DragDeltaX = 0
	st.DragDeltaY = 0
	st.DragSourcePaths = nil
	st.DragHoverDir = ""
	st.DragHoverSince = time.Time{}
}

type FileTreeDragSample struct {
	ActiveRendered bool
	Held           bool
	Ended          bool
	Canceled       bool
	PtrX, PtrY     float32
	Mods           ui.Modifiers
}

// bindFileTreeRowDrag 在 MyGo 1.0 Retained 行元素上监听指针按压、拖动与释放，
// 累计位移达到 6px 后激活树内拖拽并在松手时统一委托 finalizeFileTreeDrag 执行移动/复制。
func (a *view) bindFileTreeRowDrag(
	st *state.FilesPanelState,
	rowsFn func() []FlatFileRow,
	rowEls map[string]ui.Element,
	nodePath string,
	rowIsRoot bool,
	row ui.Element,
	dragSuppressed *bool,
) {
	var startPt ui.Point
	collectRects := func() map[string]ui.Rect {
		rects := make(map[string]ui.Rect, len(rowEls))
		for p, el := range rowEls {
			if !el.Valid() {
				continue
			}
			if b := el.Bounds(); b.W > 0 && b.H > 0 {
				rects[p] = b
			}
		}
		return rects
	}

	row.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			*dragSuppressed = false
			if st.DragActivePath == "" && !rowIsRoot && !workspace.IsProtectedRoot(st.AllRoots(), nodePath) {
				startPt = ev.Window
				st.DragActivePath = nodePath
				st.DragDeltaX = 0
				st.DragDeltaY = 0
			}
		case ui.PointerMove:
			if st.DragActivePath != nodePath {
				return
			}
			st.DragDeltaX = ev.Window.X - startPt.X
			st.DragDeltaY = ev.Window.Y - startPt.Y
			if len(st.DragSourcePaths) == 0 && (st.DragDeltaX*st.DragDeltaX+st.DragDeltaY*st.DragDeltaY >= 36) {
				st.DragSourcePaths = a.filesEffectiveSelection(st, nodePath)
			}
			if len(st.DragSourcePaths) > 0 {
				a.finalizeFileTreeDrag(st, rowsFn(), collectRects(), FileTreeDragSample{
					ActiveRendered: true,
					Held:           true,
					PtrX:           ev.Window.X,
					PtrY:           ev.Window.Y,
					Mods:           ev.Mods,
				})
			}
		case ui.PointerRelease:
			if st.DragActivePath != nodePath {
				return
			}
			ended := len(st.DragSourcePaths) > 0
			if ended {
				*dragSuppressed = true
			}
			a.finalizeFileTreeDrag(st, rowsFn(), collectRects(), FileTreeDragSample{
				ActiveRendered: true,
				Held:           false,
				Ended:          ended,
				Mods:           ev.Mods,
			})
		case ui.PointerCancel:
			if st.DragActivePath == nodePath {
				a.finalizeFileTreeDrag(st, rowsFn(), nil, FileTreeDragSample{
					ActiveRendered: true,
					Canceled:       true,
				})
			}
		}
	})
}

// finalizeFileTreeDrag 根据全量行包围盒统一判定上下任意方向落点目录、悬停展开与松手移动/复制。
func (a *view) finalizeFileTreeDrag(st *state.FilesPanelState, rows []FlatFileRow, frameRects map[string]ui.Rect, sample FileTreeDragSample) {
	st.DragRowRects = frameRects
	if st.DragActivePath == "" {
		return
	}
	if !sample.ActiveRendered || sample.Canceled {
		ResetFilesDragState(st)
		a.signals.Notify(kit.DomainPanel)
		return
	}
	c := currentUIContext()
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	if sample.Held {
		if len(st.DragSourcePaths) == 0 {
			return
		}
		var hitNode *state.FileTreeNode
		for _, r := range rows {
			if r.Node == nil {
				continue
			}
			if b, ok := frameRects[r.Node.Path]; ok && b.W > 0 && b.H > 0 &&
				sample.PtrX >= b.X && sample.PtrX <= b.X+b.W && sample.PtrY >= b.Y && sample.PtrY <= b.Y+b.H {
				hitNode = r.Node
				break
			}
		}
		if hitNode != nil {
			dstDir := hitNode.Path
			if !hitNode.IsDir {
				dstDir = filepath.Dir(hitNode.Path)
			}
			if st.DragHoverDir != dstDir {
				cancelDragHoverTimer(st)
				st.DragHoverDir = dstDir
				st.DragHoverSince = now
				a.signals.Notify(kit.DomainPanel)
				if hitNode.IsDir && !hitNode.Open && c != nil {
					targetDir := dstDir
					st.DragHoverCancel = c.After(600*time.Millisecond, func() {
						st.DragHoverCancel = nil
						dirNode := findFileTreeNode(st.Roots, targetDir)
						if st.DragActivePath != "" && st.DragHoverDir == targetDir && dirNode != nil && dirNode.IsDir && !dirNode.Open {
							dirNode.Open = true
							if !dirNode.Loaded && !dirNode.Loading {
								a.loadFileTreeDir(st, dirNode, nil)
							}
							a.signals.Notify(kit.DomainPanel)
						}
					})
				}
			} else if hitNode.IsDir && !hitNode.Open && !st.DragHoverSince.IsZero() && now.Sub(st.DragHoverSince) >= 600*time.Millisecond {
				cancelDragHoverTimer(st)
				hitNode.Open = true
				if !hitNode.Loaded && !hitNode.Loading {
					a.loadFileTreeDir(st, hitNode, nil)
				}
				a.signals.Notify(kit.DomainPanel)
			}
		} else if st.DragHoverDir != "" {
			cancelDragHoverTimer(st)
			st.DragHoverDir = ""
			st.DragHoverSince = time.Time{}
			a.signals.Notify(kit.DomainPanel)
		}
		return
	}
	srcs := append([]string(nil), st.DragSourcePaths...)
	dstDir := st.DragHoverDir
	cut := sample.Mods&ui.Alt == 0
	ResetFilesDragState(st)
	a.signals.Notify(kit.DomainPanel)
	if sample.Ended && len(srcs) > 0 && dstDir != "" {
		a.moveOrCopyFilePaths(st, srcs, dstDir, cut, false)
	}
}
