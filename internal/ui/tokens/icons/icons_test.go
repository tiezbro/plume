package icons

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAllIconsParsedAndValid(t *testing.T) {
	all := map[string]*ui.SVG{
		"ArrowLeft": ArrowLeft, "ArrowRight": ArrowRight, "ArrowDown": ArrowDown,
		"Chevron": Chevron, "ChevronLeft": ChevronLeft, "ChevronDown": ChevronDown, "ChevronUp": ChevronUp,
		"Plus": Plus, "Minus": Minus, "Close": Close, "Check": Check, "CheckBold": CheckBold, "Search": Search,
		"Copy": Copy, "Send": Send, "Stop": Stop, "Play": Play, "PlayOutline": PlayOutline,
		"Pause": Pause, "PauseOutline": PauseOutline, "RotateCw": RotateCw, "CircleDashed": CircleDashed,
		"ListTodo": ListTodo, "Settings": Settings, "Calendar": Calendar,
		"Sun": Sun, "Moon": Moon, "Globe": Globe, "Folder": Folder, "File": File,
		"Files": Files, "FileDiff": FileDiff,
		"GitBranch": GitBranch, "Terminal": Terminal, "ShieldCheck": ShieldCheck, "Eraser": Eraser,
		"SquareMenu": SquareMenu, "CloudUpload": CloudUpload, "CloudDownload": CloudDownload,
		"SquareArrowOutUpRight": SquareArrowOutUpRight,
		"CornerRightDown":       CornerRightDown, "CornerLeftUp": CornerLeftUp, "UserX": UserX,
		"Cloud": Cloud, "Workflow": Workflow, "Lightbulb": Lightbulb, "Briefcase": Briefcase,
		"Users": Users, "Gamepad2": Gamepad2, "Cable": Cable, "Shapes": Shapes,
		"Eye": Eye, "EyeOff": EyeOff,
		"BellOff": BellOff, "MessageSquarePlus": MessageSquarePlus, "Inbox": Inbox, "Forward": Forward,
		"Monitor": Monitor, "Tablet": Tablet, "Smartphone": Smartphone, "Sliders": Sliders, "ZoomIn": ZoomIn, "Maximize2": Maximize2, "Minimize2": Minimize2, "Volume1": Volume1,
	}
	for name, svg := range all {
		if svg == nil {
			t.Fatalf("图标 %s 未成功解析", name)
		}
	}
}
