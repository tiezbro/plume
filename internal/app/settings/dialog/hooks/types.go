// types.go 定义「设置 › 钩子」页的作用域枚举、项目选项、可注入图标槽位、宿主契约与事件本地化描述辅助。
package hooks

import (
	"github.com/egoist/mygo/ui"

	corehooks "plume/internal/core/agent/runtime/hooks"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

// Scope 标识钩子设置页当前编辑的作用域（全局用户钩子或指定项目工作区钩子）。
type Scope uint8

const (
	ScopeGlobal Scope = iota
	ScopeProject
)

// ProjectChoice 描述可供钩子设置页切换的已打开项目工作区。
type ProjectChoice struct {
	ID       string
	Name     string
	RootPath string
}

// Icons 允许总装层覆写钩子管理页使用的图标；未指定时自动回退至 internal/ui/tokens/icons。
type Icons struct {
	Hook    *ui.SVG
	Global  *ui.SVG
	Project *ui.SVG
	Add     *ui.SVG
	Edit    *ui.SVG
	Delete  *ui.SVG
	Approve *ui.SVG
	Reject  *ui.SVG
	Alert   *ui.SVG
	Shield  *ui.SVG
	Refresh *ui.SVG
}

// Resolve 补齐默认图标，确保调用方传零值 Icons{} 即可安全渲染。
func (ic Icons) Resolve() Icons {
	pick := func(cur, fallback *ui.SVG) *ui.SVG {
		if cur != nil {
			return cur
		}
		return fallback
	}
	return Icons{
		Hook:    pick(ic.Hook, icons.Webhook),
		Global:  pick(ic.Global, icons.Monitor),
		Project: pick(ic.Project, icons.Folder),
		Add:     pick(ic.Add, icons.Plus),
		Edit:    pick(ic.Edit, icons.Pencil),
		Delete:  pick(ic.Delete, icons.Trash2),
		Approve: pick(ic.Approve, icons.CheckCircle),
		Reject:  pick(ic.Reject, icons.XCircle),
		Alert:   pick(ic.Alert, icons.CircleAlert),
		Shield:  pick(ic.Shield, icons.ShieldAlert),
		Refresh: pick(ic.Refresh, icons.RefreshCw),
	}
}

// Host 由设置壳层注入的钩子存储、项目列表与外部动作回调（零 *state.App 耦合）。
type Host struct {
	Store     *corehooks.Store
	Projects  []ProjectChoice
	Reduced   bool
	Icons     Icons
	OnChanged func()
}

func eventDescriptionText(ev corehooks.Event) string {
	switch ev {
	case corehooks.EventSessionStart:
		return locales.HooksEventSessionStart()
	case corehooks.EventUserPromptSubmit:
		return locales.HooksEventUserPromptSubmit()
	case corehooks.EventPreToolUse:
		return locales.HooksEventPreToolUse()
	case corehooks.EventPermissionRequest:
		return locales.HooksEventPermissionRequest()
	case corehooks.EventPostToolUse:
		return locales.HooksEventPostToolUse()
	case corehooks.EventPostToolUseFailure:
		return locales.HooksEventPostToolUseFailure()
	case corehooks.EventStop:
		return locales.HooksEventStop()
	case corehooks.EventStopFailure:
		return locales.HooksEventStopFailure()
	case corehooks.EventSessionEnd:
		return locales.HooksEventSessionEnd()
	default:
		return ""
	}
}
