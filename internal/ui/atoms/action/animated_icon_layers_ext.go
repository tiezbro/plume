// animated_icon_layers_ext.go 定义设置导航、菜单、数据统计、设备与工作区等扩展图标的 Lucide Animated 部件级分段图层。
// 每枚图标拆解后的全部子路径严格对齐 icons.go 的原版 24×24 路径，确保静息态像素级一致。
package action

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/icons"
)

var (
	// 调色板（外廓 + 四颗颜料点）
	animPaletteBoard = animSVG(`<path d="M12 2C6.5 2 2 6.5 2 12s4.5 10 10 10c.926 0 1.648-.746 1.648-1.688 0-.437-.18-.835-.437-1.125-.29-.289-.438-.652-.438-1.125a1.64 1.64 0 0 1 1.668-1.668h1.996c3.051 0 5.555-2.503 5.555-5.554C21.965 6.012 17.461 2 12 2z"/>`)
	animPaletteDots  = animSVG(`<circle cx="13.5" cy="6.5" r=".5" fill="currentColor"/><circle cx="17.5" cy="10.5" r=".5" fill="currentColor"/><circle cx="8.5" cy="7.5" r=".5" fill="currentColor"/><circle cx="6.5" cy="12.5" r=".5" fill="currentColor"/>`)

	// 三列滑杆（三条轨道 + 左/中/右滑块）
	animSlidersTrack = animSVG(`<line x1="4" x2="4" y1="21" y2="14"/><line x1="4" x2="4" y1="10" y2="3"/><line x1="12" x2="12" y1="21" y2="12"/><line x1="12" x2="12" y1="8" y2="3"/><line x1="20" x2="20" y1="21" y2="16"/><line x1="20" x2="20" y1="12" y2="3"/>`)
	animSlidersL     = animSVG(`<line x1="2" x2="6" y1="14" y2="14"/>`)
	animSlidersM     = animSVG(`<line x1="10" x2="14" y1="8" y2="8"/>`)
	animSlidersR     = animSVG(`<line x1="18" x2="22" y1="16" y2="16"/>`)

	// 智能体机器人（头框 + 天线 + 双耳 + 双眼）
	animBotHead = animSVG(`<rect width="16" height="12" x="4" y="8" rx="2"/>`)
	animBotAnt  = animSVG(`<path d="M12 8V4H8"/>`)
	animBotEars = animSVG(`<path d="M2 14h2"/><path d="M20 14h2"/>`)
	animBotEyes = animSVG(`<path d="M15 13v2"/><path d="M9 13v2"/>`)

	// 地球仪（外圈与赤道 + 经线弧）
	animGlobeRing = animSVG(`<circle cx="12" cy="12" r="10"/><path d="M2 12h20"/>`)
	animGlobeArc  = animSVG(`<path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/>`)

	// 代码索引 </>（左尖 + 中斜杠 + 右尖）
	animCode2L = animSVG(`<path d="m6 8-4 4 4 4"/>`)
	animCode2S = animSVG(`<path d="m14.5 4-5 16"/>`)
	animCode2R = animSVG(`<path d="m18 16 4-4-4-4"/>`)

	// 立方体插件盒（外廓 + 内部三棱）
	animBoxShell = animSVG(`<path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z"/>`)
	animBoxInner = animSVG(`<path d="m3.3 7 8.7 5 8.7-5"/><path d="M12 22V12"/>`)

	// 工作树分叉（底部主干 + 顶部双枝）
	animForkBase = animSVG(`<circle cx="12" cy="18" r="3"/><path d="M12 12v3"/>`)
	animForkTop  = animSVG(`<circle cx="6" cy="6" r="3"/><circle cx="18" cy="6" r="3"/><path d="M18 9v2c0 .6-.4 1-1 1H7c-.6 0-1-.4-1-1V9"/>`)

	// 柱状统计图（坐标轴 + 三根柱子）
	animBarAxis = animSVG(`<path d="M3 3v16a2 2 0 0 0 2 2h16"/>`)
	animBar1    = animSVG(`<path d="M8 17v-3"/>`)
	animBar2    = animSVG(`<path d="M13 17V5"/>`)
	animBar3    = animSVG(`<path d="M18 17V9"/>`)

	// 存储硬盘（机壳 + 指示灯）
	animDriveShell = animSVG(`<path d="M3.3 12.5 6.7 5.7A3 3 0 0 1 9.4 4h5.2a3 3 0 0 1 2.7 1.7l3.4 6.8"/><rect x="3" y="12" width="18" height="8" rx="2"/>`)
	animDriveLed   = animSVG(`<path d="M7 16h.01M11 16h.01"/>`)

	// 关于信息（外环 + i 标识）
	animInfoRing = animSVG(`<circle cx="12" cy="12" r="10"/>`)
	animInfoMark = animSVG(`<path d="M12 16v-4"/><path d="M12 8h.01"/>`)

	// 归档箱（箱体 + 顶盖）
	animArchiveLid  = animSVG(`<rect width="20" height="5" x="2" y="3" rx="1"/>`)
	animArchiveBody = animSVG(`<path d="M4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8"/><path d="M10 12h4"/>`)

	// 屏幕、用户、书本、目录加号/上传、链接、图片、列表、筛选、闹钟、日历、灯泡、工作流、公文包
	animMonitorScreen = animSVG(`<rect width="20" height="14" x="2" y="3" rx="2"/>`)
	animMonitorStand  = animSVG(`<line x1="8" x2="16" y1="21" y2="21"/><line x1="12" x2="12" y1="17" y2="21"/>`)
	animUserHead      = animSVG(`<circle cx="12" cy="7" r="4"/>`)
	animUserBody      = animSVG(`<path d="M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2"/>`)
	animUsersLead     = animSVG(`<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/>`)
	animUsersSide     = animSVG(`<path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/>`)
	animBookSpine     = animSVG(`<path d="M12 7v14"/>`)
	animBookPages     = animSVG(`<path d="M3 18a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h5a4 4 0 0 1 4 4 4 4 0 0 1 4-4h5a1 1 0 0 1 1 1v13a1 1 0 0 1-1 1h-6a3 3 0 0 0-3 3 3 3 0 0 0-3-3z"/>`)
	animFolderShell   = animSVG(`<path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/>`)
	animFolderPlus    = animSVG(`<path d="M12 10v6"/><path d="M9 13h6"/>`)
	animFolderUpArr   = animSVG(`<path d="M12 10v6"/><path d="m9 13 3-3 3 3"/>`)
	animLink2Left     = animSVG(`<path d="M9 17H7A5 5 0 0 1 7 7h2"/>`)
	animLink2Right    = animSVG(`<path d="M15 7h2a5 5 0 1 1 0 10h-2"/>`)
	animLink2Bar      = animSVG(`<line x1="8" x2="16" y1="12" y2="12"/>`)
	animImageFrame    = animSVG(`<rect width="18" height="18" x="3" y="3" rx="2" ry="2"/>`)
	animImageSun      = animSVG(`<circle cx="9" cy="9" r="2"/>`)
	animImageHill     = animSVG(`<path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21"/>`)
	animChecksLeft    = animSVG(`<path d="m3 17 2 2 4-4"/><path d="m3 7 2 2 4-4"/>`)
	animFilterTop     = animSVG(`<path d="M2 5h20"/>`)
	animFilterMid     = animSVG(`<path d="M6 12h12"/>`)
	animFilterBot     = animSVG(`<path d="M9 19h6"/>`)
	animAlarmBody     = animSVG(`<circle cx="12" cy="13" r="8"/><path d="M6.38 18.7 4 21"/><path d="M17.64 18.67 20 21"/>`)
	animAlarmEars     = animSVG(`<path d="M5 3 2 6"/><path d="m22 6-3-3"/>`)
	animAlarmHands    = animSVG(`<path d="M12 9v4l2 2"/>`)
	animCalFrame      = animSVG(`<path d="M8 2v4"/><path d="M16 2v4"/><path d="M21 13V6a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h8"/><path d="M3 10h18"/>`)
	animCalPlus       = animSVG(`<path d="M16 19h6"/><path d="M19 16v6"/>`)
	animBulbGlass     = animSVG(`<path d="M15 14c.2-1 .7-1.7 1.5-2.5 1-.9 1.5-2.2 1.5-3.5A6 6 0 0 0 6 8c0 1 .2 2.2 1.5 3.5.7.7 1.3 1.5 1.5 2.5"/>`)
	animBulbBase      = animSVG(`<path d="M9 18h6"/><path d="M10 22h4"/>`)
	animFlowTop       = animSVG(`<rect width="8" height="8" x="3" y="3" rx="2"/>`)
	animFlowLine      = animSVG(`<path d="M7 11v4a2 2 0 0 0 2 2h4"/>`)
	animFlowBot       = animSVG(`<rect width="8" height="8" x="13" y="13" rx="2"/>`)
	animCaseHandle    = animSVG(`<path d="M16 20V4a2 2 0 0 0-2-2h-4a2 2 0 0 0-2 2v16"/>`)
	animCaseBody      = animSVG(`<rect width="20" height="14" x="2" y="6" rx="2"/>`)
)

func animatedExtIconLayers(icon *ui.SVG) []iconMotionLayer {
	switch icon {
	case icons.Palette:
		return []iconMotionLayer{
			{suffix: "board", svg: animPaletteBoard, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Rotate: -10}, anim: iconSpringSmooth},
			{suffix: "dots", svg: animPaletteDots, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Y: -0.6, Rotate: -10, Scale: 1.08}, anim: iconSpringBouncy},
		}
	case icons.Sliders:
		return []iconMotionLayer{
			{suffix: "track", svg: animSlidersTrack, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "l", svg: animSlidersL, hoverPos: s.Transform{Y: -1.4}, anim: iconSpringBouncy},
			{suffix: "m", svg: animSlidersM, hoverPos: s.Transform{Y: 1.4}, anim: iconSpringBouncy},
			{suffix: "r", svg: animSlidersR, hoverPos: s.Transform{Y: -1.4}, anim: iconSpringBouncy},
		}
	case icons.Bot:
		return []iconMotionLayer{
			{suffix: "head", svg: animBotHead, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "ant", svg: animBotAnt, originX: 0.5, originY: 0.35, hasOrig: true, hoverPos: s.Transform{Rotate: -12}, anim: iconSpringBouncy},
			{suffix: "ears", svg: animBotEars, hoverPos: s.Transform{Y: -0.45}, anim: iconSpringSnappy},
			{suffix: "eyes", svg: animBotEyes, hoverPos: s.Transform{Y: -0.7, Scale: 1.08}, anim: iconSpringBouncy},
		}
	case icons.Globe:
		return []iconMotionLayer{
			{suffix: "ring", svg: animGlobeRing, hoverPos: s.Transform{}, anim: iconSpringSmooth},
			{suffix: "arc", svg: animGlobeArc, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Rotate: 16}, anim: iconSpringSmooth},
		}
	case icons.Code2:
		return []iconMotionLayer{
			{suffix: "l", svg: animCode2L, hoverPos: s.Transform{X: -1.1}, anim: iconSpringBouncy},
			{suffix: "s", svg: animCode2S, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Rotate: 6}, anim: iconSpringSnappy},
			{suffix: "r", svg: animCode2R, hoverPos: s.Transform{X: 1.1}, anim: iconSpringBouncy},
		}
	case icons.Box:
		return []iconMotionLayer{
			{suffix: "shell", svg: animBoxShell, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Y: -0.85, Scale: 1.05}, anim: iconSpringBouncy},
			{suffix: "inner", svg: animBoxInner, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Y: -0.4, Scale: 1.05}, anim: iconSpringSnappy},
		}
	case icons.PlayOutline:
		return []iconMotionLayer{
			{suffix: "tri", svg: icons.PlayOutline, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{X: 1.15, Scale: 1.07}, anim: iconSpringBouncy},
		}
	case icons.GitFork:
		return []iconMotionLayer{
			{suffix: "base", svg: animForkBase, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "top", svg: animForkTop, hoverPos: s.Transform{Y: -0.95}, anim: iconSpringBouncy},
		}
	case icons.BarChart3:
		return []iconMotionLayer{
			{suffix: "axis", svg: animBarAxis, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "b1", svg: animBar1, hoverPos: s.Transform{Y: -0.5}, anim: iconSpringSnappy},
			{suffix: "b2", svg: animBar2, hoverPos: s.Transform{Y: -1.2}, anim: iconSpringBouncy},
			{suffix: "b3", svg: animBar3, hoverPos: s.Transform{Y: -0.85}, anim: iconSpringBouncy},
		}
	case icons.HardDrive:
		return []iconMotionLayer{
			{suffix: "shell", svg: animDriveShell, hoverPos: s.Transform{Y: -0.45}, anim: iconSpringSnappy},
			{suffix: "led", svg: animDriveLed, hoverPos: s.Transform{X: 0.85, Y: -0.45}, anim: iconSpringBouncy},
		}
	case icons.Info:
		return []iconMotionLayer{
			{suffix: "ring", svg: animInfoRing, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "mark", svg: animInfoMark, hoverPos: s.Transform{Y: -0.9}, anim: iconSpringBouncy},
		}
	case icons.Archive:
		return []iconMotionLayer{
			{suffix: "body", svg: animArchiveBody, hoverPos: s.Transform{Y: 0.35}, anim: iconSpringSnappy},
			{suffix: "lid", svg: animArchiveLid, hoverPos: s.Transform{Y: -1.3}, anim: iconSpringBouncy},
		}
	case icons.Monitor:
		return []iconMotionLayer{
			{suffix: "stand", svg: animMonitorStand, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "screen", svg: animMonitorScreen, hoverPos: s.Transform{Y: -0.9}, anim: iconSpringBouncy},
		}
	case icons.User:
		return []iconMotionLayer{
			{suffix: "body", svg: animUserBody, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "head", svg: animUserHead, hoverPos: s.Transform{Y: -0.95}, anim: iconSpringBouncy},
		}
	case icons.Users:
		return []iconMotionLayer{
			{suffix: "lead", svg: animUsersLead, hoverPos: s.Transform{X: -0.5}, anim: iconSpringSnappy},
			{suffix: "side", svg: animUsersSide, hoverPos: s.Transform{X: 0.85, Y: -0.4}, anim: iconSpringBouncy},
		}
	case icons.BookOpen:
		return []iconMotionLayer{
			{suffix: "spine", svg: animBookSpine, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "pages", svg: animBookPages, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Y: -0.6, Scale: 1.06}, anim: iconSpringBouncy},
		}
	case icons.FolderPlus:
		return []iconMotionLayer{
			{suffix: "dir", svg: animFolderShell, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "plus", svg: animFolderPlus, originX: 0.5, originY: 0.54, hasOrig: true, hoverPos: s.Transform{Rotate: 90}, anim: iconSpringBouncy},
		}
	case icons.FolderUp:
		return []iconMotionLayer{
			{suffix: "dir", svg: animFolderShell, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "up", svg: animFolderUpArr, hoverPos: s.Transform{Y: -1.15}, anim: iconSpringBouncy},
		}
	case icons.Link2:
		return []iconMotionLayer{
			{suffix: "l", svg: animLink2Left, hoverPos: s.Transform{X: -0.85}, anim: iconSpringSnappy},
			{suffix: "r", svg: animLink2Right, hoverPos: s.Transform{X: 0.85}, anim: iconSpringSnappy},
			{suffix: "bar", svg: animLink2Bar, hoverPos: s.Transform{}, anim: iconSpringSnappy},
		}
	case icons.Image:
		return []iconMotionLayer{
			{suffix: "frame", svg: animImageFrame, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "hill", svg: animImageHill, hoverPos: s.Transform{Y: -0.45}, anim: iconSpringSnappy},
			{suffix: "sun", svg: animImageSun, hoverPos: s.Transform{Y: -1.0, Scale: 1.1}, anim: iconSpringBouncy},
		}
	case icons.Wrench:
		return []iconMotionLayer{
			{suffix: "wrench", svg: icons.Wrench, originX: 0.25, originY: 0.78, hasOrig: true, hoverPos: s.Transform{Rotate: -16}, anim: iconSpringBouncy},
		}
	case icons.Star, icons.StarFilled:
		return []iconMotionLayer{
			{suffix: "star", svg: icon, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Rotate: 15, Scale: 1.12}, anim: iconSpringBouncy},
		}
	case icons.MessageSquare:
		return []iconMotionLayer{
			{suffix: "msg", svg: icons.MessageSquare, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Y: -0.85, Rotate: -5}, anim: iconSpringBouncy},
		}
	case icons.ListChecks:
		return []iconMotionLayer{
			{suffix: "left", svg: animChecksLeft, hoverPos: s.Transform{Y: -0.5, Scale: 1.05}, anim: iconSpringBouncy},
			{suffix: "lines", svg: animTodoLines, hoverPos: s.Transform{X: 0.9}, anim: iconSpringSnappy},
		}
	case icons.ListFilter:
		return []iconMotionLayer{
			{suffix: "top", svg: animFilterTop, hoverPos: s.Transform{Y: -0.5}, anim: iconSpringSnappy},
			{suffix: "mid", svg: animFilterMid, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "bot", svg: animFilterBot, hoverPos: s.Transform{Y: 0.5}, anim: iconSpringSnappy},
		}
	case icons.AlarmClock:
		return []iconMotionLayer{
			{suffix: "body", svg: animAlarmBody, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "ears", svg: animAlarmEars, hoverPos: s.Transform{Y: -0.95}, anim: iconSpringBouncy},
			{suffix: "hands", svg: animAlarmHands, originX: 0.5, originY: 0.54, hasOrig: true, hoverPos: s.Transform{Rotate: 25}, anim: iconSpringSmooth},
		}
	case icons.CalendarPlus:
		return []iconMotionLayer{
			{suffix: "cal", svg: animCalFrame, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "plus", svg: animCalPlus, originX: 0.79, originY: 0.79, hasOrig: true, hoverPos: s.Transform{Rotate: 90}, anim: iconSpringBouncy},
		}
	case icons.Lightbulb:
		return []iconMotionLayer{
			{suffix: "base", svg: animBulbBase, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "glass", svg: animBulbGlass, originX: 0.5, originY: 0.45, hasOrig: true, hoverPos: s.Transform{Y: -0.95, Scale: 1.07}, anim: iconSpringBouncy},
		}
	case icons.Workflow:
		return []iconMotionLayer{
			{suffix: "line", svg: animFlowLine, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "top", svg: animFlowTop, hoverPos: s.Transform{X: -0.65, Y: -0.65}, anim: iconSpringBouncy},
			{suffix: "bot", svg: animFlowBot, hoverPos: s.Transform{X: 0.65, Y: 0.65}, anim: iconSpringBouncy},
		}
	case icons.Cloud:
		return []iconMotionLayer{
			{suffix: "cloud", svg: icons.Cloud, hoverPos: s.Transform{Y: -0.95, Scale: 1.05}, anim: iconSpringSmooth},
		}
	case icons.FlaskConical:
		return []iconMotionLayer{
			{suffix: "flask", svg: icons.FlaskConical, originX: 0.5, originY: 0.85, hasOrig: true, hoverPos: s.Transform{Rotate: -10}, anim: iconSpringBouncy},
		}
	case icons.Briefcase:
		return []iconMotionLayer{
			{suffix: "body", svg: animCaseBody, hoverPos: s.Transform{}, anim: iconSpringSnappy},
			{suffix: "handle", svg: animCaseHandle, hoverPos: s.Transform{Y: -0.85}, anim: iconSpringBouncy},
		}
	case icons.ZoomIn, icons.ZoomOut:
		return []iconMotionLayer{
			{suffix: "zoom", svg: icon, originX: 0.46, originY: 0.46, hasOrig: true, hoverPos: s.Transform{Y: -0.5, Scale: 1.08}, anim: iconSpringBouncy},
		}
	case icons.Activity:
		return []iconMotionLayer{
			{suffix: "pulse", svg: icons.Activity, originX: 0.5, originY: 0.5, hasOrig: true, hoverPos: s.Transform{Y: -0.65, Scale: 1.09}, anim: iconSpringBouncy},
		}
	default:
		return nil
	}
}
