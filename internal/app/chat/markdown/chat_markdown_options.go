// chat_markdown_options.go 按窗格或显式 (cwd, sessionID, msgID) 装配隔离的 Markdown 渲染选项，杜绝双分屏同帧回调串位。
package markdown

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/app/chat/filelink"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

// OptionKind 标识对话区 Markdown 渲染场景（助手正文、用户气泡、思考过程）。
type OptionKind uint8

const (
	// KindReply 表示顶层助手回复正文（允许渲染 ```choices 选择卡、启用 StripEmoji）。
	KindReply OptionKind = iota
	// KindBubble 表示用户消息气泡（不渲染 ```choices、不启用 StripEmoji）。
	KindBubble
	// KindThinking 表示模型思考过程块（不渲染 ```choices、启用 StripEmoji）。
	KindThinking
)

var mdLinkHoverTransition = ui.Transition{
	Animation: anim.HoverFadeAnimation(),
	Colors:    true,
}

func linkHoverTransitionFor(cur theme.Palette) *ui.Transition {
	if cur.Animating || cur.Reduced {
		return nil
	}
	return &mdLinkHoverTransition
}

func (a *view) resolveSessionView(sessionID string) *state.SessionView {
	if sessionID != "" {
		// 显式指定了 sessionID 时只查目标视图，缺失时不回落到 CurrentView，防止非激活分屏串读激活会话。
		return a.app.Views[sessionID]
	}
	return a.app.CurrentView()
}

func (a *view) themeForKind(p theme.Palette, kind OptionKind) *markdown.Theme {
	switch kind {
	case KindBubble:
		return a.bubbleMarkdownTheme(p)
	case KindThinking:
		return a.thinkingMarkdownTheme(p)
	default:
		return a.replyMarkdownTheme(p)
	}
}

func (a *view) sharedImageCacheFor(target *state.ChatPane, kind OptionKind) *markdown.Options {
	if target == nil {
		target = a.app.PrimaryPane()
	}
	if target == nil {
		switch kind {
		case KindBubble:
			return &a.app.Composer.BubbleMD
		case KindThinking:
			return &a.app.Composer.ThinkingMD
		default:
			return &a.app.Composer.Md
		}
	}
	comp := target.EnsureComposer()
	switch kind {
	case KindBubble:
		return &comp.BubbleMD
	case KindThinking:
		return &comp.ThinkingMD
	default:
		return &comp.Md
	}
}

// optionsForPane 为每条消息分配独立不可变的 *markdown.Options，按值捕获 (msgID, paneID, sessionID, cwd)，
// 并与所属窗格槽位共享解码图片缓存，既根除跨消息串号又避免虚拟列表滚动重复解码高清图。
func (a *view) optionsForPane(target *state.ChatPane, p theme.Palette, cwd string, msgID int, kind OptionKind) *markdown.Options {
	if target == nil {
		target = a.app.ActivePane()
	}
	if target == nil {
		return a.optionsForSession(p, cwd, a.app.ActiveSessionID(), msgID, kind)
	}
	initTheme := a.themeForKind(p, kind)
	opts := &markdown.Options{
		Theme:          func() *markdown.Theme { return initTheme },
		WrapCode:       a.resolvedMarkdownProfile().Params.CodeWrap,
		ShareSelection: true,
	}
	opts.ShareImageCache(a.sharedImageCacheFor(target, kind))
	a.bindMarkdownOptions(opts, cwd, target.SessionID, target.ID, target.IsChild(), msgID, kind)
	return opts
}

// optionsForSession 按显式 (cwd, sessionID, msgID, kind) 分配完全独立的 *markdown.Options 与回调绑定，
// 保证同帧交替渲染多会话时各回调目标 100% 隔离、永不串位。
func (a *view) optionsForSession(p theme.Palette, cwd, sessionID string, msgID int, kind OptionKind) *markdown.Options {
	initTheme := a.themeForKind(p, kind)
	opts := &markdown.Options{
		Theme:          func() *markdown.Theme { return initTheme },
		WrapCode:       a.resolvedMarkdownProfile().Params.CodeWrap,
		ShareSelection: true,
	}
	opts.ShareImageCache(a.sharedImageCacheFor(nil, kind))
	a.bindMarkdownOptions(opts, cwd, sessionID, "", false, msgID, kind)
	return opts
}

func (a *view) bindMarkdownOptions(opts *markdown.Options, cwd, sessionID, paneID string, childMode bool, msgID int, kind OptionKind) {
	c := ui.Current()
	pal := theme.Reader()
	curP := pal.Peek()
	readMsgs := func() locales.Messages {
		if c != nil {
			return locales.In(c.Locale())
		}
		return locales.In("")
	}
	msgs := ui.Untrack(readMsgs)

	opts.StripEmoji = kind == KindReply || kind == KindThinking
	opts.HardBreaks = true
	if theme.IsBound() || markdownstyle.IsBound() {
		opts.Theme = func() *markdown.Theme {
			_ = a.app.Signals.Watch(kit.DomainSettings)
			_ = a.watchMarkdownProfile()
			return a.themeForKind(pal.Get(), kind)
		}
	}
	opts.LinkTransition = linkHoverTransitionFor(curP)
	opts.BlockKinds = markdown.BlockKindMask(parser.Table, parser.HTMLBlock)

	a.bindRichMarkdownOptions(opts, pal, cwd, sessionID, paneID, childMode, msgID, kind, true)
	opts.LinkIconRevision = func() uint64 {
		return filelink.MarkdownWorkspaceIndexes.RevisionFor(c)
	}
	opts.ResolveRevision = func() uint64 {
		return filelink.WorkspaceResolveRevisionForCtx(a.app, sessionID, c)
	}
	opts.ResolveScope = func() string {
		if sessionID != "" {
			return cwd + "\x00" + sessionID
		}
		return cwd
	}
	opts.FileActionBar = func(link ui.Element, actions []markdown.FileLinkAction, start int, lineH float32) markdown.FileActionPlacement {
		return filelink.MarkdownFileActionBar(link, actions, start, lineH, a.app.ReduceMotion())
	}
	isReplyBody := kind == KindReply
	opts.CodeBlock = func(cb *markdown.CodeBlockView) {
		// 仅顶层助手主正文允许渲染 ```choices 交互选择卡，气泡、思考过程块与子会话窗格按普通代码块展示。
		blockMsgID := 0
		if isReplyBody && !childMode {
			blockMsgID = msgID
		}
		a.buildCodeBlock(cb, blockMsgID, sessionID, paneID)
	}
	opts.CodeLink = func(code string) (string, bool) {
		if !markdown.IsPlausibleFileCode(code) {
			return "", false
		}
		if ref := filelink.ResolveWorkspaceFileRefFor(a.app, cwd, sessionID, code, c); ref.Ok {
			return filelink.EncodeWorkspaceFileQuery(code), true
		}
		// 工作区外本机绝对路径（含 ~/）按绑定会话的 (cwd, sessionID, touched) 维度走多槽缓存，避免跨分屏互相驱逐。
		pathPart, line, endLine := markdown.SplitFilePathAndLine(strings.TrimSpace(code))
		if filepath.IsAbs(pathPart) || strings.HasPrefix(pathPart, "~/") || strings.HasPrefix(pathPart, `~\`) {
			cacheKey := "ext:" + code
			rev := filelink.MarkdownWorkspaceIndexes.Revision.Load()
			touched := 0
			if view := a.resolveSessionView(sessionID); view != nil {
				touched = len(view.TouchedFiles)
			}
			if cached, ok := a.app.Composer.FileRefCache.Lookup(cwd, rev, sessionID, touched, cacheKey); ok {
				if cached.Ok {
					return filelink.EncodeLocalFileLinkDest(cached), true
				}
				return "", false
			}
			extRef := filelink.ResolveAbsoluteLocalFileRef(a.app, pathPart, line, endLine)
			a.app.Composer.FileRefCache.Store(cwd, rev, sessionID, touched, cacheKey, extRef)
			if extRef.Ok {
				return filelink.EncodeLocalFileLinkDest(extRef), true
			}
		}
		return "", false
	}
	opts.LinkIcon = func(dest string, size float32) (markdown.InlineObject, bool) {
		var ic *ui.SVG
		var ext string
		var isDir bool
		if _, _, cands, ok := filelink.DecodeCandidatesLinkDest(dest); ok && len(cands) > 0 {
			ext = filepath.Ext(cands[0])
			ic, _ = filelink.FileKindSVGAndColor(ext, pal.Peek())
		} else {
			ref := filelink.ResolveWorkspaceFileRefFor(a.app, cwd, sessionID, dest, c)
			if !ref.Ok {
				return markdown.InlineObject{}, false
			}
			iconPath := ref.AbsPath
			if iconPath == "" {
				iconPath, _, _ = markdown.SplitFilePathAndLine(ref.Written)
			}
			ext = filepath.Ext(iconPath)
			isDir = ref.IsDir
			if isDir {
				ic = icons.Folder
			} else {
				ic, _ = filelink.FileKindSVGAndColor(ext, pal.Peek())
			}
		}
		iconDim := max(float32(10.5), size*0.84)
		const leftGap float32 = 2
		const rightGap float32 = 3.5
		// 正文大写字母与汉字视觉中线位于基线上方约 0.35*size；按此拆解 Height/Depth 使图标中心与文字中线重合，
		// 避免旧 0.84/0.16 固定比例导致图标下沉并掉出英文基线。
		capMid := size * 0.35
		objHeight := min(iconDim, iconDim/2+capMid)
		objDepth := max(float32(0), iconDim-objHeight)
		return markdown.InlineObject{
			Width:  leftGap + iconDim + rightGap,
			Height: objHeight,
			Depth:  objDepth,
			Draw: func(painter *ui.Painter, r ui.Rect) {
				cur := pal.Peek()
				var col s.Color
				if isDir {
					col = theme.FolderIconColor(cur.DarkMix)
				} else {
					_, col = filelink.FileKindSVGAndColor(ext, cur)
				}
				box := ui.Rect{X: r.X + leftGap, Y: r.Y + (r.H-iconDim)/2, W: iconDim, H: iconDim}
				painter.Icon(ic, box, col)
			},
		}, true
	}
	opts.FileLink = func(dest, label string) (markdown.FileLink, bool) {
		ref := filelink.ResolveWorkspaceFileRefFor(a.app, cwd, sessionID, dest, c)
		if !ref.Ok {
			return markdown.FileLink{}, false
		}
		caption, line := filelink.MarkdownFileLinkCaption(ref, label)
		file := markdown.FileLink{Label: caption, Line: line, Tooltip: filelink.MarkdownFileRefTooltip(ref)}
		popoutPaneID := ""
		if a.app.IsPopoutPaneID(paneID) {
			popoutPaneID = paneID
		} else {
			popoutPaneID = a.app.WindowPopoutPaneID()
		}
		fromPopout := popoutPaneID != ""
		if len(ref.Choices) > 1 {
			file.Choices = make([]markdown.FileLinkChoice, 0, len(ref.Choices))
			for _, choice := range ref.Choices {
				choice := choice
				file.Choices = append(file.Choices, markdown.FileLinkChoice{
					Label:   markdownChoiceLabel(ref, choice),
					OnClick: func() { a.openMarkdownFileFor(ref.WithChoice(choice), fromPopout) },
				})
			}
			return file, true
		}
		curMsgs := ui.Untrack(readMsgs)
		file.OnClick = func() { a.openMarkdownFileFor(ref, fromPopout) }
		if filelink.IsAppBundlePath(ref.AbsPath) {
			file.Actions = []markdown.FileLinkAction{
				{Label: curMsgs.SettingsRevealInFinder(), Icon: icons.CornerUpRight, OnClick: func() { mygo.Shell.ShowItemInFolder(ref.AbsPath) }},
			}
		} else {
			file.Actions = []markdown.FileLinkAction{
				{Label: curMsgs.MdContextOpenDefault(), Icon: icons.ExternalLink, OnClick: func() { a.app.OpenLocalPath(ref.AbsPath) }},
				{Label: curMsgs.SettingsRevealInFinder(), Icon: icons.CornerUpRight, OnClick: func() { mygo.Shell.ShowItemInFolder(ref.AbsPath) }},
			}
		}
		return file, true
	}
	opts.Preview = func(dest string) func(tip ui.Element) {
		return filelink.BuildFileRefPreviewTooltipFor(a.app, dest, cwd, sessionID)
	}
	opts.OpenImage = func(info markdown.ImageInfo) {
		title := info.Alt
		if title == "" {
			title = info.Title
		}
		if a.host.OpenMarkdownImageLightbox != nil {
			a.host.OpenMarkdownImageLightbox(sessionID, paneID, cwd, msgID, info.URL, title)
		}
	}
	opts.Block = func(d *parser.Document, i int) bool {
		switch d.Block(i).Kind {
		case parser.Table:
			a.buildMarkdownTable(d, i, opts, msgID, cwd, sessionID, paneID, pal, isReplyBody)
			return true
		case parser.HTMLBlock:
			if a.buildMarkdownDetails(d, i, opts, msgID, sessionID, paneID) {
				return true
			}
			return a.buildMarkdownHTMLContainer(d, i, opts)
		default:
			return false
		}
	}

	a.bindMarkdownLinkHandlers(opts, cwd, sessionID, paneID, msgs, c)

	opts.SetAllowRemoteImages(false)
	opts.ImageScope = "local"
	if cwd != "" {
		opts.ImageScope = filepath.Clean(cwd)
	}
	// 对话回复支持相对路径、本机绝对路径与本机软链（统一受 workspace.IsSafeLocalPreviewPath 校验），远程图维持链接胶囊。
	if a.app.Composer.MdBind.LoadImageFn == nil || a.app.Composer.MdBind.LoadImageDir != cwd {
		a.app.Composer.MdBind.LoadImageDir = cwd
		a.app.Composer.MdBind.LoadImageFn = a.replyImageLoader(cwd)
	}
	opts.LoadImage = a.app.Composer.MdBind.LoadImageFn
	opts.OnImageClick = nil
}
