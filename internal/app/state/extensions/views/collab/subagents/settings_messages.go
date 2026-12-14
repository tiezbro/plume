// settings_messages.go 提供子智能体角色设置页的双语文案读取、主题取色、工具策略与模型/思考展示格式化辅助。
package subagents

import (
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type settingsTextSet struct {
	en bool

	agentsTitle       string
	searchPlaceholder string
	groupInstalled    string
	groupBuiltin      string
	empty             string
	emptyDetail       string
	noDescription     string
	allTools          string
	builtinCustomised string
	projectTag        string
	workspaceTag      string

	duplicateFor      string
	deleteFor         string
	restoreFor        string
	removeOverrideFor string
	editNamed         string
	enableNamed       string
	refresh           string
	create            string
	retry             string
	savedForNext      string
	loading           string

	followMain              string
	followDef               string
	defaultThinking         string
	thinkingOff             string
	levelUnavailable        string
	configUnavailableDetail string
	engineLabel             string

	user            string
	builtinScope    string
	workspace       string
	currentWS       string
	projectScope    string
	removeConfirm   string
	removeDetail    string
	moveToTrash     string
	cancel          string
	deleteBtn       string
	save            string
	saving          string
	addTitle        string
	editTitle       string
	saveAsCustom    string
	editorIntro     string
	nameLabel       string
	purposeLabel    string
	scopeLabel      string
	scopeFixed      string
	instructionsLbl string
	allowedTools    string
	allToolsOption  string
	customTools     string
	toolsNote       string
	purposePH       string
	instructionsPH  string
	draftNote       string
	advancedTitle   string
	advancedNote    string
	unsaved         string
	keepEditing     string
	discard         string
	allProjects     string
	currentProject  string
	pickAvatar      string
	shuffleAvatar   string
	avatarShapes    string
	avatarColors    string
	avatarTaken     string
	errNameRequired string
	errBadName      string
	errPromptReq    string
	errSaveFailed   string
	errDeleteFailed string
	errLoadFailed   string
}

func settingsReadLocales(c *ui.Context) func() locales.Messages {
	return func() locales.Messages {
		if c != nil {
			if loc := strings.TrimSpace(c.Locale()); loc != "" {
				return locales.In(loc)
			}
		}
		return locales.In("zh-Hans")
	}
}

func settingsTextFor(m locales.Messages) settingsTextSet {
	binZH := "回收站"
	binEN := "the Trash"
	if runtime.GOOS == "darwin" {
		binZH = "废纸篓"
	} else if runtime.GOOS == "windows" {
		binEN = "the Recycle Bin"
	}
	if strings.HasPrefix(m.MenuAboutApp(), "About") {
		return settingsTextSet{
			en:                      true,
			agentsTitle:             "Subagents",
			searchPlaceholder:       "Search subagents...",
			groupInstalled:          "Installed",
			groupBuiltin:            "Built-in subagents",
			empty:                   "No subagents found",
			emptyDetail:             "Fill in the name, purpose and instructions, then save to return to the list.",
			noDescription:           "No description",
			allTools:                "All tools",
			builtinCustomised:       "Built-in · customised",
			projectTag:              "Project",
			workspaceTag:            "Workspace",
			duplicateFor:            "Duplicate %s as a new subagent",
			deleteFor:               "Delete %s",
			restoreFor:              "Restore built-in instructions for %s",
			removeOverrideFor:       "Remove the project override for %s",
			editNamed:               "Edit %s",
			enableNamed:             "Enable %s",
			refresh:                 "Refresh",
			create:                  "New",
			retry:                   "Retry",
			savedForNext:            "Saved — it takes effect on the next run",
			loading:                 "Loading subagents...",
			followMain:              "Follow main",
			followDef:               "As defined",
			defaultThinking:         "Default · %s",
			thinkingOff:             "Off",
			levelUnavailable:        "Level unavailable",
			configUnavailableDetail: "Pick another model or thinking level, or delegating will fail.",
			engineLabel:             "Engine",
			user:                    "User",
			builtinScope:            "Built-in",
			workspace:               "Workspace",
			currentWS:               "Current workspace",
			projectScope:            "Project shown",
			removeConfirm:           "Delete the subagent “%s”?",
			removeDetail:            "The custom role will be removed (or moved to " + binEN + " if file-backed).",
			moveToTrash:             "Delete",
			cancel:                  "Cancel",
			deleteBtn:               "Delete",
			save:                    "Save",
			saving:                  "Saving...",
			addTitle:                "New subagent",
			editTitle:               "Edit @%s",
			saveAsCustom:            "Saves as your own version; the built-in original can still be restored.",
			editorIntro:             "The instructions and tools decide how it works. Saved changes apply to the next run.",
			nameLabel:               "Name",
			purposeLabel:            "Purpose",
			scopeLabel:              "Scope",
			scopeFixed:              "Duplicate it to change scope",
			instructionsLbl:         "Instructions",
			allowedTools:            "Tools it may use",
			allToolsOption:          "All main session tools",
			customTools:             "Custom tools",
			toolsNote:               "Controls which tools this subagent can call.",
			purposePH:               "A short description shown to the model",
			instructionsPH:          "Describe this subagent's role, boundaries and rules...",
			draftNote:               "Leaving settings keeps the draft until this app closes. Running commands and writing files depend on the tools chosen; the session's approval rules still apply.",
			advancedTitle:           "Advanced definition · existing configuration kept",
			advancedNote:            "The default model and output shape written in the definition travel with the instructions. A model pinned on this machine wins.",
			unsaved:                 "There are unsaved changes",
			keepEditing:             "Keep editing",
			discard:                 "Discard changes",
			allProjects:             "All projects",
			currentProject:          "Current project",
			pickAvatar:              "Change the look",
			shuffleAvatar:           "Pick one at random",
			avatarShapes:            "Shape",
			avatarColors:            "Colour",
			avatarTaken:             "@%s already looks like this",
			errNameRequired:         "Role name is required",
			errBadName:              "Use lowercase letters, digits, hyphens or underscores for the name",
			errPromptReq:            "Fill in the instructions",
			errSaveFailed:           "Failed to save subagent",
			errDeleteFailed:         "Failed to remove subagent",
			errLoadFailed:           "Failed to load subagents",
		}
	}
	return settingsTextSet{
		agentsTitle:             "智能体",
		searchPlaceholder:       "搜索智能体...",
		groupInstalled:          "已安装",
		groupBuiltin:            "内置智能体",
		empty:                   "没有找到智能体",
		emptyDetail:             "填写调用名、用途和指令，保存后返回列表。",
		noDescription:           "暂无描述",
		allTools:                "全部工具",
		builtinCustomised:       "内置 · 已自定义",
		projectTag:              "项目",
		workspaceTag:            "工作区",
		duplicateFor:            "将 %s 复制为新智能体",
		deleteFor:               "删除 %s",
		restoreFor:              "恢复 %s 的内置指令",
		removeOverrideFor:       "移除 %s 的项目覆盖",
		editNamed:               "编辑 %s",
		enableNamed:             "启用 %s",
		refresh:                 "刷新",
		create:                  "新建",
		retry:                   "重试",
		savedForNext:            "已保存，下次派发时生效",
		loading:                 "正在加载子智能体...",
		followMain:              "跟随主会话",
		followDef:               "按定义默认",
		defaultThinking:         "默认 · %s",
		thinkingOff:             "关",
		levelUnavailable:        "等级不可用",
		configUnavailableDetail: "请重新选择模型或思考等级，避免派发失败。",
		engineLabel:             "引擎",
		user:                    "用户",
		builtinScope:            "内置",
		workspace:               "工作区",
		currentWS:               "当前工作区",
		projectScope:            "查看的项目",
		removeConfirm:           "删除子智能体「%s」？",
		removeDetail:            "自定义角色将被移除（若来自文件定义则会移入系统" + binZH + "）。",
		moveToTrash:             "移到" + binZH,
		cancel:                  "取消",
		deleteBtn:               "删除",
		save:                    "保存",
		saving:                  "正在保存...",
		addTitle:                "新建子智能体",
		editTitle:               "编辑 @%s",
		saveAsCustom:            "保存为你的自定义版本，内置原版仍可恢复。",
		editorIntro:             "指令和工具决定智能体如何完成任务，保存后用于下一次执行。",
		nameLabel:               "调用名",
		purposeLabel:            "用途",
		scopeLabel:              "生效范围",
		scopeFixed:              "复制后可更换作用域",
		instructionsLbl:         "指令",
		allowedTools:            "允许的工具",
		allToolsOption:          "全部工具",
		customTools:             "自定义工具",
		toolsNote:               "控制该智能体可以调用的工具范围。",
		purposePH:               "展示给模型的简短说明",
		instructionsPH:          "描述这个智能体的角色、边界和规则...",
		draftNote:               "离开设置时草稿会保留到本次应用关闭。命令执行和文件写入取决于所选工具；会话的审批规则仍然生效。",
		advancedTitle:           "高级定义 · 保留现有配置",
		advancedNote:            "定义里写的默认模型和输出结构随指令保留。本机单独指定的模型优先。",
		unsaved:                 "还有未保存的改动",
		keepEditing:             "继续编辑",
		discard:                 "放弃改动",
		allProjects:             "全部项目",
		currentProject:          "当前项目",
		pickAvatar:              "换个形象",
		shuffleAvatar:           "随机换一个",
		avatarShapes:            "形状",
		avatarColors:            "颜色",
		avatarTaken:             "@%s 正在使用",
		errNameRequired:         "请填写调用名",
		errBadName:              "调用名不可用：使用小写字母、数字、连字符或下划线",
		errPromptReq:            "请填写指令内容",
		errSaveFailed:           "保存子智能体失败",
		errDeleteFailed:         "删除子智能体失败",
		errLoadFailed:           "加载子智能体列表失败",
	}
}

var settingsAvatarColorNamesZH = map[display.AvatarColor]string{
	"blue": "蓝", "green": "绿", "pink": "粉", "teal": "青",
	"violet": "紫", "brown": "棕", "orange": "橙", "red": "红",
	"yellow": "黄", "indigo": "靛蓝", "lime": "青柠", "sky": "天蓝",
	"rose": "玫红", "mint": "薄荷", "coral": "珊瑚", "plum": "梅紫",
}

func settingsColorDisplayName(col display.AvatarColor, en bool) string {
	if en {
		return string(col)
	}
	if v, ok := settingsAvatarColorNamesZH[col]; ok {
		return v
	}
	return string(col)
}

func settingsHoverMascotMood(name string, hovered bool) display.AvatarMood {
	if !hovered {
		return display.AvatarMoodIdle
	}
	switch name {
	case "explore", "plan", "reason":
		return display.AvatarMoodThinking
	case "review", "verify":
		return display.AvatarMoodListening
	default:
		return display.AvatarMoodWriting
	}
}

func settingsInk(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
}

func settingsMuted(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
}

func settingsFaint(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
}

func settingsLine(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Line })
}

func settingsLineSoft(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })
}

func settingsDanger(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
}

func settingsShell(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })
}

func settingsChooseStr(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}

func settingsChooseColor(cond bool, yes, no s.Color) s.Color {
	if cond {
		return yes
	}
	return no
}

func settingsRoleDesc(def settingsRoleSpec, en bool) string {
	if !en {
		if zh := strings.TrimSpace(def.DescriptionZH); zh != "" {
			return zh
		}
	}
	return strings.TrimSpace(def.Description)
}

func settingsToolCountText(def settingsRoleSpec, sm settingsTextSet) string {
	if def.AllTools && !def.isEffectiveReadOnly() {
		return sm.allTools
	}
	n := len(def.Tools)
	if sm.en {
		if n == 1 {
			return "1 tool"
		}
		return fmt.Sprintf("%d tools", n)
	}
	return fmt.Sprintf("%d 个工具", n)
}

func settingsThinkingOptionLabel(opt settingsThinkingOpt, m locales.Messages, sm settingsTextSet) string {
	if strings.TrimSpace(opt.Label) != "" {
		return opt.Label
	}
	switch strings.ToLower(strings.TrimSpace(opt.ID)) {
	case "off":
		return sm.thinkingOff
	case "minimal":
		return m.SettingsThinkingMinimal()
	case "low":
		return m.SettingsThinkingLow()
	case "medium":
		return m.SettingsThinkingMedium()
	case "high":
		return m.SettingsThinkingHigh()
	case "xhigh":
		return m.SettingsThinkingXHigh()
	case "max":
		return m.SettingsThinkingMax()
	case "ultra":
		return m.SettingsThinkingUltra()
	default:
		return opt.ID
	}
}

func settingsRowModelTriggerLabel(ch settingsChoice, mt settingsModelThinking, sm settingsTextSet) string {
	if ch.Model != "" {
		if mt.selectedModel != nil && strings.TrimSpace(mt.selectedModel.Name) != "" {
			return mt.selectedModel.Name
		}
		if mt.engineDisplayName != "" {
			if _, suffix, ok := strings.Cut(ch.Model, "/"); ok && suffix != "" {
				return mt.engineDisplayName + " · " + suffix
			}
		}
		return ch.Model
	}
	label := sm.followMain
	if mt.definedModel != nil || strings.TrimSpace(mt.definedModelID) != "" {
		label = sm.followDef
	}
	if mt.inheritedModel != nil && strings.TrimSpace(mt.inheritedModel.Name) != "" {
		return label + " · " + mt.inheritedModel.Name
	}
	if mt.definedModelID != "" {
		return label + " · " + mt.definedModelID
	}
	return label
}

func settingsRowThinkingTriggerLabel(
	ch settingsChoice,
	mt settingsModelThinking,
	m locales.Messages,
	sm settingsTextSet,
) string {
	if ch.Thinking == "" {
		return fmt.Sprintf(sm.defaultThinking, mt.fallbackThinkingLabel)
	}
	if mt.invalidThinking {
		return sm.levelUnavailable
	}
	for _, lv := range mt.thinkingLevels {
		if lv.ID == ch.Thinking {
			return settingsThinkingOptionLabel(lv, m, sm)
		}
	}
	return ch.Thinking
}

func settingsMatchesQuery(def settingsRoleSpec, needle string) bool {
	if needle == "" {
		return true
	}
	if strings.Contains(strings.ToLower(def.Name), needle) ||
		strings.Contains(strings.ToLower(def.Label), needle) ||
		strings.Contains(strings.ToLower(def.LabelZH), needle) ||
		strings.Contains(strings.ToLower(def.Description), needle) ||
		strings.Contains(strings.ToLower(def.DescriptionZH), needle) ||
		strings.Contains(strings.ToLower(def.Source), needle) {
		return true
	}
	if !def.AllTools {
		return slices.ContainsFunc(def.Tools, func(t string) bool {
			return strings.Contains(strings.ToLower(t), needle)
		})
	}
	return false
}

func settingsEngineIcon(name string) *ui.SVG {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "terminal", "square-terminal", "codex":
		return icons.Terminal
	case "sparkles", "gemini":
		return icons.Sparkles
	case "code", "code2":
		return icons.Code
	case "brain":
		return icons.Brain
	case "zap":
		return icons.Zap
	case "globe":
		return icons.Globe
	case "server":
		return icons.Server
	default:
		return icons.Bot
	}
}

func settingsHasAdvancedDef(def settingsRoleSpec) bool {
	return strings.TrimSpace(def.Model) != "" ||
		def.hasOutputSchema() ||
		def.YieldMode == "strict" ||
		len(def.DisallowedTools) > 0
}

func settingsFormatAdvancedJSON(def settingsRoleSpec) string {
	b, err := json.MarshalIndent(struct {
		Model           string          `json:"model,omitempty"`
		Output          json.RawMessage `json:"output,omitempty"`
		SchemaMode      string          `json:"schemaMode,omitempty"`
		DisallowedTools []string        `json:"disallowedTools,omitempty"`
	}{
		Model:           def.Model,
		Output:          def.OutputSchema,
		SchemaMode:      def.YieldMode,
		DisallowedTools: def.DisallowedTools,
	}, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(b)
}

func settingsAvatarMapFromRoles(roles []settingsRoleSpec) map[string]display.Avatar {
	seeds := make([]display.AvatarSeed, len(roles))
	for i, r := range roles {
		seeds[i] = display.AvatarSeed{Name: r.Name, Avatar: r.Avatar}
	}
	return display.AssignAvatars(seeds, nil)
}

func settingsAvatarFor(avatars map[string]display.Avatar, name string) display.Avatar {
	if av, ok := avatars[name]; ok {
		return av
	}
	return display.HashedAvatar(name, nil)
}

func settingsRPCErrorText(err error, fallback string) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		return fallback
	}
	return msg
}
