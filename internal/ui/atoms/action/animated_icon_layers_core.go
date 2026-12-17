// animated_icon_layers_core.go 定义导航箭头、编辑、复制、删除、播放控制与搜索等核心动作的 Lucide Animated 分段图层。
// 每枚图标拆解后的全部子路径严格对齐 icons.go 的原版 24×24 路径，确保静息态像素级一致。
package action

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/icons"
)

var (
	// 导航箭头部件（箭杆 + 箭头尖）
	animArrowLeftHead  = animSVG(`<path d="m12 19-7-7 7-7"/>`)
	animArrowLeftStem  = animSVG(`<path d="M19 12H5"/>`)
	animArrowRightHead = animSVG(`<path d="m12 5 7 7-7 7"/>`)
	animArrowRightStem = animSVG(`<path d="M5 12h14"/>`)
	animArrowDownHead  = animSVG(`<path d="m19 12-7 7-7-7"/>`)
	animArrowDownStem  = animSVG(`<path d="M12 5v14"/>`)
	animArrowURHead    = animSVG(`<path d="M7 7h10v10"/>`)
	animArrowURStem    = animSVG(`<path d="M7 17 17 7"/>`)
	animArrowDnLineBar = animSVG(`<path d="M19 21H5"/>`)
	animArrowDnLineArr = animSVG(`<path d="M12 17V3"/><path d="m6 11 6 6 6-6"/>`)
	animArrowUpLineBar = animSVG(`<path d="M5 21h14"/>`)
	animArrowUpLineArr = animSVG(`<path d="m18 9-6-6-6 6"/><path d="M12 3v14"/>`)
	animSendHead       = animSVG(`<path d="m5 12 7-7 7 7"/>`)
	animSendStem       = animSVG(`<path d="M12 19V5"/>`)

	// 双尖头展开/折叠部件
	animChevUDTop = animSVG(`<path d="m7 9 5-5 5 5"/>`)
	animChevUDBot = animSVG(`<path d="m7 15 5 5 5-5"/>`)
	animChevDUTop = animSVG(`<path d="m7 4 5 5 5-5"/>`)
	animChevDUBot = animSVG(`<path d="m7 20 5-5 5 5"/>`)

	// 关闭 X 对角双线
	animCloseSlashA = animSVG(`<path d="M18 6 6 18"/>`)
	animCloseSlashB = animSVG(`<path d="m6 6 12 12"/>`)

	// 搜索放大镜（镜圈 + 手柄）
	animSearchLens   = animSVG(`<circle cx="11" cy="11" r="8"/>`)
	animSearchHandle = animSVG(`<path d="m21 21-4.3-4.3"/>`)

	// 复制双纸页（后页 + 前页）
	animCopyBack  = animSVG(`<path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>`)
	animCopyFront = animSVG(`<rect width="14" height="14" x="8" y="8" rx="2" ry="2"/>`)

	// 圆圈对勾（外环 + 对勾）
	animCheckCircleRing = animSVG(`<circle cx="12" cy="12" r="10"/>`)
	animCheckCircleTick = animSVG(`<path d="m9 12 2 2 4-4"/>`)

	// 撤销（弧身 + 箭头尖）
	animUndoArc  = animSVG(`<path d="M4 9h10.5a5.5 5.5 0 0 1 5.5 5.5a5.5 5.5 0 0 1-5.5 5.5H11"/>`)
	animUndoHead = animSVG(`<path d="M9 14 4 9l5-5"/>`)

	// 方框编辑笔（外框 + 笔杆）
	animSquarePenBox = animSVG(`<path d="M12 3H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"/>`)
	animSquarePenTip = animSVG(`<path d="M18.375 2.625a1 1 0 0 1 3 3l-9.013 9.014a2 2 0 0 1-.853.505l-2.873.84a.5.5 0 0 1-.62-.62l.84-2.873a2 2 0 0 1 .506-.852z"/>`)

	// 垃圾桶（桶身与竖纹 + 桶盖）
	animTrashLid  = animSVG(`<path d="M3 6h18"/><path d="M8 6V4c0-1 1-2 2-2h4c1 0 2 1 2 2v2"/>`)
	animTrashBody = animSVG(`<path d="M19 6v14c0 1-1 2-2 2H7c-1 0-2-1-2-2V6"/><line x1="10" x2="10" y1="11" y2="17"/><line x1="14" x2="14" y1="11" y2="17"/>`)

	// 外部链接与弹出窗口（外框 + 右上斜箭）
	animExtBox   = animSVG(`<path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`)
	animExtArrow = animSVG(`<path d="M15 3h6v6"/><path d="M10 14 21 3"/>`)
	animOutBox   = animSVG(`<path d="M21 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h6"/>`)
	animOutArrow = animSVG(`<path d="m21 3-9 9"/><path d="M15 3h6v6"/>`)

	// 全屏与收起（右上斜箭 + 左下斜箭）
	animMaxTR = animSVG(`<polyline points="15 3 21 3 21 9"/><line x1="21" x2="14" y1="3" y2="10"/>`)
	animMaxBL = animSVG(`<polyline points="9 21 3 21 3 15"/><line x1="3" x2="10" y1="21" y2="14"/>`)
	animMinTR = animSVG(`<polyline points="20 10 14 10 14 4"/><line x1="14" x2="21" y1="10" y2="3"/>`)
	animMinBL = animSVG(`<polyline points="4 14 10 14 10 20"/><line x1="3" x2="10" y1="21" y2="14"/>`)

	// 更新下载（托盘 + 下降箭头）
	animDownloadTray  = animSVG(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/>`)
	animDownloadArrow = animSVG(`<polyline points="7 10 12 15 17 10"/><line x1="12" x2="12" y1="15" y2="3"/>`)

	// 更多三点波浪
	animMoreLeft = animSVG(`<circle cx="5" cy="12" r="1"/>`)
	animMoreMid  = animSVG(`<circle cx="12" cy="12" r="1"/>`)
	animMoreRgt  = animSVG(`<circle cx="19" cy="12" r="1"/>`)

	// 暂停双竖条（实心）
	animPauseLeft = animSVG(`<rect x="6" y="4" width="4" height="16" rx="1" fill="currentColor" stroke="none"/>`)
	animPauseRgt  = animSVG(`<rect x="14" y="4" width="4" height="16" rx="1" fill="currentColor" stroke="none"/>`)

	// 分叉双枝
	animSplitLeft = animSVG(`<path d="M8 3H3v5"/><path d="M12 22v-8.3a4 4 0 0 0-1.172-2.872L3 3"/>`)
	animSplitRgt  = animSVG(`<path d="M16 3h5v5"/><path d="m15 9 6-6"/>`)

	// 音量（扬声器 + 内声波 + 外声波）
	animVolSpeaker = animSVG(`<polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5"/>`)
	animVolWaveIn  = animSVG(`<path d="M15.54 8.46a5 5 0 0 1 0 7.07"/>`)
	animVolWaveOut = animSVG(`<path d="M19.07 4.93a10 10 0 0 1 0 14.14"/>`)
)

func animatedCoreIconLayers(icon *ui.SVG) []iconMotionLayer {
	switch icon {
	case icons.ArrowLeft:
		return []iconMotionLayer{
			{suffix: "stem", svg: animArrowLeftStem, hoverPos: s.Transform{X: -0.5}, anim: iconSpringSnappy},
			{suffix: "head", svg: animArrowLeftHead, hoverPos: s.Transform{X: -1.6}, anim: iconSpringBouncy},
		}
	case icons.ArrowRight:
		return []iconMotionLayer{
			{suffix: "stem", svg: animArrowRightStem, hoverPos: s.Transform{X: 0.5}, anim: iconSpringSnappy},
			{suffix: "head", svg: animArrowRightHead, hoverPos: s.Transform{X: 1.6}, anim: iconSpringBouncy},
		}
	case icons.ArrowDown:
		return []iconMotionLayer{
			{suffix: "stem", svg: animArrowDownStem, hoverPos: s.Transform{Y: 0.4}, anim: iconSpringSnappy},
			{suffix: "head", svg: animArrowDownHead, hoverPos: s.Transform{Y: 1.5}, anim: iconSpringBouncy},
		}
	case icons.ArrowUpRight:
		return []iconMotionLayer{
			{suffix: "stem", svg: animArrowURStem, hoverPos: s.Transform{X: 0.4, Y: -0.4}, anim: iconSpringSnappy},
			{suffix: "head", svg: animArrowURHead, hoverPos: s.Transform{X: 1.3, Y: -1.3}, anim: iconSpringBouncy},
		}
	case icons.ArrowDownToLine:
		return []iconMotionLayer{
			{suffix: "bar", svg: animArrowDnLineBar, hoverPos: s.Transform{Y: 0.35}, anim: iconSpringSnappy},
			{suffix: "arr", svg: animArrowDnLineArr, hoverPos: s.Transform{Y: 1.45}, anim: iconSpringBouncy},
		}
	case icons.ArrowUpFromLine:
		return []iconMotionLayer{
			{suffix: "bar", svg: animArrowUpLineBar, hoverPos: s.Transform{Y: 0.3}, anim: iconSpringSnappy},
			{suffix: "arr", svg: animArrowUpLineArr, hoverPos: s.Transform{Y: -1.45}, anim: iconSpringBouncy},
		}
	case icons.Send:
		return []iconMotionLayer{
			{suffix: "stem", svg: animSendStem, hoverPos: s.Transform{Y: -0.45}, anim: iconSpringSnappy},
			{suffix: "head", svg: animSendHead, hoverPos: s.Transform{Y: -1.6}, anim: iconSpringBouncy},
		}
	case icons.Chevron, icons.ChevronBold:
		return []iconMotionLayer{
			{suffix: "chev", svg: icon, hoverPos: s.Transform{X: 1.3}, anim: iconSpringSnappy},
		}
	case icons.ChevronLeft:
		return []iconMotionLayer{
			{suffix: "chev", svg: icons.ChevronLeft, hoverPos: s.Transform{X: -1.3}, anim: iconSpringSnappy},
		}
	case icons.ChevronDown:
		return []iconMotionLayer{
			{suffix: "chev", svg: icons.ChevronDown, hoverPos: s.Transform{Y: 1.2}, anim: iconSpringSnappy},
		}
	case icons.ChevronUp:
		return []iconMotionLayer{
			{suffix: "chev", svg: icons.ChevronUp, hoverPos: s.Transform{Y: -1.2}, anim: iconSpringSnappy},
		}
	case icons.ChevronsUpDown:
		return []iconMotionLayer{
			{suffix: "top", svg: animChevUDTop, hoverPos: s.Transform{Y: -1.1}, anim: iconSpringSnappy},
			{suffix: "bot", svg: animChevUDBot, hoverPos: s.Transform{Y: 1.1}, anim: iconSpringSnappy},
		}
	case icons.ChevronsDownUp:
		return []iconMotionLayer{
			{suffix: "top", svg: animChevDUTop, hoverPos: s.Transform{Y: 1.0}, anim: iconSpringSnappy},
			{suffix: "bot", svg: animChevDUBot, hoverPos: s.Transform{Y: -1.0}, anim: iconSpringSnappy},
		}
	case icons.Plus:
		return []iconMotionLayer{
			{suffix: "cross", svg: icons.Plus, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Rotate: 90, Scale: 1.08}, anim: iconSpringSnappy},
		}
	case icons.Close:
		return []iconMotionLayer{
			{suffix: "a", svg: animCloseSlashA, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Rotate: 12}, anim: iconSpringSnappy},
			{suffix: "b", svg: animCloseSlashB, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Rotate: -12}, anim: iconSpringSnappy},
		}
	case icons.Search:
		return []iconMotionLayer{
			{suffix: "lens", svg: animSearchLens, hoverPos: s.Transform{X: -0.4, Y: -0.5, Scale: 1.04}, anim: iconSpringSnappy},
			{suffix: "handle", svg: animSearchHandle, hoverPos: s.Transform{X: 0.5, Y: 0.5}, anim: iconSpringSnappy},
		}
	case icons.Copy:
		return []iconMotionLayer{
			{suffix: "back", svg: animCopyBack, hoverPos: s.Transform{X: -0.95, Y: -0.85}, anim: iconSpringSnappy},
			{suffix: "front", svg: animCopyFront, hoverPos: s.Transform{X: 0.85, Y: 0.85}, anim: iconSpringSnappy},
		}
	case icons.Check, icons.CheckBold:
		return []iconMotionLayer{
			{suffix: "tick", svg: icon, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Y: -0.45, Scale: 1.12}, anim: iconSpringBouncy},
		}
	case icons.CheckCircle:
		return []iconMotionLayer{
			{suffix: "ring", svg: animCheckCircleRing, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "tick", svg: animCheckCircleTick, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Scale: 1.14}, anim: iconSpringBouncy},
		}
	case icons.RotateCcw:
		return []iconMotionLayer{
			{suffix: "arc", svg: icons.RotateCcw, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Rotate: -48}, anim: iconSpringSmooth},
		}
	case icons.RefreshCw:
		return []iconMotionLayer{
			{suffix: "arc", svg: icons.RefreshCw, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Rotate: 54}, anim: iconSpringSmooth},
		}
	case icons.Undo:
		return []iconMotionLayer{
			{suffix: "arc", svg: animUndoArc, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "head", svg: animUndoHead, hoverPos: s.Transform{X: -1.45}, anim: iconSpringBouncy},
		}
	case icons.Pencil:
		return []iconMotionLayer{
			{suffix: "pen", svg: icons.Pencil, originX: 0.2, originY: 0.85, hasOrig: true, hoverPos: s.Transform{Y: -0.8, Rotate: -10}, anim: iconSpringBouncy},
		}
	case icons.SquarePen:
		return []iconMotionLayer{
			{suffix: "box", svg: animSquarePenBox, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "pen", svg: animSquarePenTip, originX: 0.35, originY: 0.65, hasOrig: true, hoverPos: s.Transform{X: 0.45, Y: -0.85, Rotate: -9}, anim: iconSpringBouncy},
		}
	case icons.Trash2:
		return []iconMotionLayer{
			{suffix: "body", svg: animTrashBody, hoverPos: s.Transform{Y: 0.45}, anim: iconSpringSnappy},
			{suffix: "lid", svg: animTrashLid, originX: 0.85, originY: 0.25, hasOrig: true, hoverPos: s.Transform{Y: -1.6, Rotate: 16}, anim: iconSpringBouncy},
		}
	case icons.ExternalLink:
		return []iconMotionLayer{
			{suffix: "box", svg: animExtBox, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "arrow", svg: animExtArrow, hoverPos: s.Transform{X: 1.35, Y: -1.35}, anim: iconSpringBouncy},
		}
	case icons.SquareArrowOutUpRight:
		return []iconMotionLayer{
			{suffix: "box", svg: animOutBox, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "arrow", svg: animOutArrow, hoverPos: s.Transform{X: 1.35, Y: -1.35}, anim: iconSpringBouncy},
		}
	case icons.Maximize2:
		return []iconMotionLayer{
			{suffix: "tr", svg: animMaxTR, hoverPos: s.Transform{X: 1.15, Y: -1.15}, anim: iconSpringBouncy},
			{suffix: "bl", svg: animMaxBL, hoverPos: s.Transform{X: -1.15, Y: 1.15}, anim: iconSpringBouncy},
		}
	case icons.Minimize2:
		return []iconMotionLayer{
			{suffix: "tr", svg: animMinTR, hoverPos: s.Transform{X: -1.0, Y: 1.0}, anim: iconSpringBouncy},
			{suffix: "bl", svg: animMinBL, hoverPos: s.Transform{X: 1.0, Y: -1.0}, anim: iconSpringBouncy},
		}
	case icons.Download:
		return []iconMotionLayer{
			{suffix: "tray", svg: animDownloadTray, hoverPos: s.Transform{Y: 0.35}, anim: iconSpringSnappy},
			{suffix: "arrow", svg: animDownloadArrow, hoverPos: s.Transform{Y: 1.55}, anim: iconSpringBouncy},
		}
	case icons.MoreHorizontal:
		return []iconMotionLayer{
			{suffix: "l", svg: animMoreLeft, hoverPos: s.Transform{X: -0.7}, anim: iconSpringSnappy},
			{suffix: "m", svg: animMoreMid, hoverPos: s.Transform{Y: -1.15}, anim: iconSpringBouncy},
			{suffix: "r", svg: animMoreRgt, hoverPos: s.Transform{X: 0.7}, anim: iconSpringSnappy},
		}
	case icons.Play:
		return []iconMotionLayer{
			{suffix: "tri", svg: icons.Play, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{X: 1.05, Scale: 1.08}, anim: iconSpringBouncy},
		}
	case icons.Stop:
		return []iconMotionLayer{
			{suffix: "sq", svg: icons.Stop, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Scale: 0.90}, anim: iconSpringSnappy},
		}
	case icons.Pause:
		return []iconMotionLayer{
			{suffix: "l", svg: animPauseLeft, hoverPos: s.Transform{X: -0.65}, anim: iconSpringSnappy},
			{suffix: "r", svg: animPauseRgt, hoverPos: s.Transform{X: 0.65}, anim: iconSpringSnappy},
		}
	case icons.Zap:
		return []iconMotionLayer{
			{suffix: "bolt", svg: icons.Zap, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Y: -0.6, Rotate: -7, Scale: 1.09}, anim: iconSpringBouncy},
		}
	case icons.Pin, icons.PinOff:
		return []iconMotionLayer{
			{suffix: "pin", svg: icon, originX: 0.5, originY: 0.85, hasOrig: true, hoverPos: s.Transform{Y: 0.75, Rotate: -8}, anim: iconSpringBouncy},
		}
	case icons.Split:
		return []iconMotionLayer{
			{suffix: "l", svg: animSplitLeft, hoverPos: s.Transform{X: -0.7, Y: -0.5}, anim: iconSpringSnappy},
			{suffix: "r", svg: animSplitRgt, hoverPos: s.Transform{X: 0.7, Y: -0.5}, anim: iconSpringSnappy},
		}
	case icons.Volume2:
		return []iconMotionLayer{
			{suffix: "spk", svg: animVolSpeaker, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "w1", svg: animVolWaveIn, hoverPos: s.Transform{X: 0.65}, anim: iconSpringSnappy},
			{suffix: "w2", svg: animVolWaveOut, hoverPos: s.Transform{X: 1.35}, anim: iconSpringBouncy},
		}
	default:
		return nil
	}
}
