// image.go 负责 Markdown 图片的安全源读取、异步去重缓存（LRU 淘汰 + 信号通知）与块级/行内图片渲染。
package markdown

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/ui/tokens/theme"
)

// ImageState 是图片源在异步缓存中的状态。
type ImageState uint8

const (
	ImageUnavailable ImageState = iota
	ImageLoading
	ImageReady
	ImageFailed
)

// ImageInfo 是图片渲染回调需要的只读信息（Source 仅在 ImageReady 时有效）。
type ImageInfo struct {
	URL, Alt, Title string
	Source          ui.ImageSource
	State           ImageState
	Err             error
}

type imageEntry struct {
	mu       sync.Mutex
	src      ui.ImageSource
	err      error
	done     bool
	bytes    atomic.Int64
	lastUsed atomic.Int64
}

type imageRef struct {
	dest, alt, title string
	pending          bool
}

const (
	maxMarkdownImageBytes       = 20 << 20
	maxMarkdownImageSide        = 1600
	maxMarkdownImageDim         = 16384
	maxMarkdownImagePixels      = 100_000_000
	maxCachedMarkdownImages     = 256
	maxCachedMarkdownImageBytes = 192 << 20
	markdownImageWorkers        = 4
)

var markdownImageSem = make(chan struct{}, markdownImageWorkers)

type imageCache struct {
	images        sync.Map // ImageScope + URL → *imageEntry
	imageCount    atomic.Int32
	imageBytes    atomic.Int64
	imageClock    atomic.Int64
	imageRevision atomic.Uint64
	imgSubsMu     sync.Mutex
	imgSubs       map[*viewState]func()
}

// ClearImages 清空已缓存的解码图片条目，释放内存并唤醒关联视图重新加载。
func (o *Options) ClearImages() {
	ic := o.imgCache()
	if ic == nil {
		return
	}
	ic.images.Clear()
	ic.imageCount.Store(0)
	ic.imageBytes.Store(0)
	ic.imageRevision.Add(1)
	ic.notifyImageChange()
}

func (o *Options) subscribeImageChange(st *viewState, fn func()) func() {
	ic := o.imgCache()
	if ic == nil {
		return func() {}
	}
	ic.imgSubsMu.Lock()
	if ic.imgSubs == nil {
		ic.imgSubs = map[*viewState]func(){}
	}
	ic.imgSubs[st] = fn
	ic.imgSubsMu.Unlock()
	return func() {
		ic.imgSubsMu.Lock()
		delete(ic.imgSubs, st)
		ic.imgSubsMu.Unlock()
	}
}

func (ic *imageCache) notifyImageChange() {
	ic.imgSubsMu.Lock()
	if len(ic.imgSubs) == 0 {
		ic.imgSubsMu.Unlock()
		return
	}
	fns := make([]func(), 0, len(ic.imgSubs))
	for _, fn := range ic.imgSubs {
		fns = append(fns, fn)
	}
	ic.imgSubsMu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// SetAllowRemoteImages 控制是否在文档预览场景自动拉取 HTTPS 远程图片（默认关闭）。
func (o *Options) SetAllowRemoteImages(allow bool) {
	if o == nil || o.allowRemote.Swap(allow) == allow {
		return
	}
	ic := o.imgCache()
	ic.imageRevision.Add(1)
	ic.notifyImageChange()
}

// AllowsRemoteImages 报告是否允许在文档预览模式安全拉取 HTTPS 远程图片。
func (o *Options) AllowsRemoteImages() bool {
	return o != nil && o.allowRemote.Load()
}

// ImageRevision 返回当前 Options 的图片就绪缓存版本号。
func (o *Options) ImageRevision() uint64 {
	if ic := o.imgCache(); ic != nil {
		return ic.imageRevision.Load()
	}
	return 0
}

func imageLoaderFromPath(resolveFn func(string) (string, error)) func(string) (ui.ImageSource, error) {
	return func(rawURL string) (ui.ImageSource, error) {
		resolved, err := resolveFn(rawURL)
		if err != nil {
			return nil, err
		}
		return decodeLocalImageFile(resolved)
	}
}

// FileImages 返回仅允许读取 dir 内相对路径图片的 LoadImage 加载器。
func FileImages(dir string) func(url string) (ui.ImageSource, error) {
	return imageLoaderFromPath(func(rawURL string) (string, error) { return FileImagePath(dir, rawURL) })
}

// LocalFileImages 返回支持本机绝对路径与本机软链（受 validate 安全校验）的图片加载器。
func LocalFileImages(dir string, validate func(path string) error) func(url string) (ui.ImageSource, error) {
	return imageLoaderFromPath(func(rawURL string) (string, error) { return LocalFileImagePath(dir, rawURL, validate) })
}

func (st *viewState) syncImages(r *blockRow, j int) {
	in := st.doc.Inlines(j)
	var refs []imageRef
	for k := 0; k < len(in); k = in[k].Next {
		if n := &in[k]; n.Kind == parser.Image {
			refs = append(refs, imageRef{dest: n.Dest, alt: parser.PlainText(in[k+1 : n.Next]), title: n.Title, pending: n.Pending})
		}
	}
	if r.imgs == nil {
		r.imgs = ui.NewSignalFunc(refs, slices.Equal)
		return
	}
	r.imgs.Set(refs)
}

func (st *viewState) imageInfo(rawURL, alt, title string, pending bool) ImageInfo {
	info := ImageInfo{URL: rawURL, Alt: alt, Title: title}
	if pending || rawURL == "" || st.o.LoadImage == nil {
		return info
	}
	o := st.o
	ic := o.imgCache()
	cacheKey := o.ImageScope + "\x00" + rawURL
	value, loaded := ic.images.Load(cacheKey)
	if !loaded {
		if ic.imageCount.Load() >= maxCachedMarkdownImages || ic.imageBytes.Load() >= maxCachedMarkdownImageBytes {
			ic.evictOldestImages(maxCachedMarkdownImages / 4)
		}
		entry := &imageEntry{}
		entry.lastUsed.Store(ic.imageClock.Add(1))
		if value, loaded = ic.images.LoadOrStore(cacheKey, entry); !loaded {
			ic.imageCount.Add(1)
		}
	}
	entry := value.(*imageEntry)
	entry.lastUsed.Store(ic.imageClock.Add(1))
	if !loaded {
		load := o.LoadImage
		go func() {
			markdownImageSem <- struct{}{}
			src, err := load(rawURL)
			<-markdownImageSem
			sz := estimateImageSourceBytes(src)
			entry.mu.Lock()
			entry.src, entry.err, entry.done = src, err, true
			entry.bytes.Store(sz)
			entry.mu.Unlock()
			if sz > 0 && ic.imageBytes.Add(sz) > maxCachedMarkdownImageBytes {
				ic.evictOldestImages(maxCachedMarkdownImages / 4)
			}
			ic.imageRevision.Add(1)
			ic.notifyImageChange()
		}()
	}
	entry.mu.Lock()
	info.Source, info.Err = entry.src, entry.err
	done := entry.done
	entry.mu.Unlock()
	switch {
	case info.Source != nil:
		info.State = ImageReady
	case done:
		info.State = ImageFailed
	default:
		info.State = ImageLoading
	}
	return info
}

func (ic *imageCache) evictOldestImages(count int) {
	if count <= 0 {
		return
	}
	type agedKey struct {
		key  any
		used int64
	}
	items := make([]agedKey, 0, maxCachedMarkdownImages)
	ic.images.Range(func(k, v any) bool {
		if e, ok := v.(*imageEntry); ok {
			items = append(items, agedKey{key: k, used: e.lastUsed.Load()})
		}
		return true
	})
	if len(items) == 0 {
		return
	}
	slices.SortFunc(items, func(a, b agedKey) int { return cmp.Compare(a.used, b.used) })
	evicted, freed := int32(0), int64(0)
	for _, it := range items[:min(count, len(items))] {
		if raw, existed := ic.images.LoadAndDelete(it.key); existed {
			evicted++
			if e, ok := raw.(*imageEntry); ok {
				freed += e.bytes.Swap(0)
			}
		}
	}
	if evicted > 0 {
		if ic.imageCount.Add(-evicted) < 0 {
			ic.imageCount.Store(0)
		}
		if freed > 0 && ic.imageBytes.Add(-freed) < 0 {
			ic.imageBytes.Store(0)
		}
		ic.imageRevision.Add(1)
	}
}

func (st *viewState) inlineImage(n *parser.Inline, _ float32) (InlineObject, bool) {
	info := st.imageInfo(n.Dest, "", n.Title, n.Pending)
	if info.State != ImageReady {
		return InlineObject{}, false
	}
	width, height := ui.ImageSize(info.Source)
	if width <= 0 || height <= 0 {
		return InlineObject{}, false
	}
	src := info.Source
	return InlineObject{Width: width, Height: height, Draw: func(p *ui.Painter, r ui.Rect) { p.Image(src, r, ui.Contain) }}, true
}

func (st *viewState) imagePendingSkeleton(alt string) ui.Element {
	th := &st.th
	label := func() string {
		if alt != "" {
			return alt
		}
		return stringsForLocale(st.c.Locale()).Image()
	}
	return ui.Box().Style(
		style.Width(240),
		style.MaxWidth(style.Percent(100)),
		style.AspectRatio(4.0/3.0),
		style.Radius(th.ImageRadius),
		style.Overflow(style.Clip),
		style.Background(st.themeColor(func(t *Theme) style.Color { return t.Text.Alpha(0.05) })),
	).Role(ui.RoleImage).Label(label)
}

func (st *viewState) imageFallbackLink(dest, alt string) ui.Element {
	label := func() string {
		if alt != "" {
			return alt
		}
		if dest != "" {
			return dest
		}
		return stringsForLocale(st.c.Locale()).Image()
	}
	var onLink func()
	if st.o.OnLink != nil && dest != "" {
		target := dest
		onLink = func() { st.o.OnLink(target) }
	}
	btn := ui.ButtonBase().Style(style.Cursor(style.CursorPointer), style.Padding(0)).Label(label)
	if dest != "" {
		btn.Tooltip(dest)
	}
	if onLink != nil {
		btn.OnClick(onLink)
	}
	return btn.Children(func() {
		ui.Text(label).Style(
			style.TextColor(st.themeColor(func(t *Theme) style.Color { return t.Link })),
			style.Underline(true),
			style.DecorationThickness(1),
			style.UnderlineOffset(3),
			style.DecorationColor(st.themeColor(func(t *Theme) style.Color { return t.Link.Alpha(0.4) })),
		)
	})
}

func isRemoteImageURL(dest string) bool {
	lower := strings.ToLower(strings.TrimSpace(dest))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func isHTTPSImageURL(dest string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(dest)), "https://")
}

// newMarkdownImageActionButton 统一封装 Markdown 图片块内交互按钮（被拦截外链按钮与灯箱预览触发区）。
// 按需求 #015 D7 列入 U1 独立排版引擎白名单；外链交互传入固定手型，图片预览传入宿主指针偏好。
func newMarkdownImageActionButton(role ui.AccessRole, label, tip string, cursorAttr style.Attr, onClick func(), children func(), attrs ...style.Attr) ui.Element {
	styleAttrs := make([]style.Attr, 0, len(attrs)+1)
	styleAttrs = append(styleAttrs, cursorAttr)
	styleAttrs = append(styleAttrs, attrs...)
	btn := ui.ButtonBase().Style(styleAttrs...).Label(label)
	if role != 0 {
		btn.Role(role)
	}
	if tip != "" {
		btn.Tooltip(tip)
	}
	if onClick != nil {
		btn.OnClick(onClick)
	}
	if children != nil {
		btn.Children(children)
	}
	return btn
}

func (st *viewState) images(r *blockRow) {
	th := &st.th
	ui.Row().Style(style.Wrap(true), style.Gap(th.Em(0.5)), style.Margin(6, 0), style.AlignSelf(style.Stretch)).Children(func() {
		ui.For(r.imgs, func(ref imageRef) imageRef { return ref }, func(ref imageRef) {
			isBlockedRemote := func() bool {
				_ = st.imgTick.Get()
				return !ref.pending && isRemoteImageURL(ref.dest) && !(st.o.AllowsRemoteImages() && isHTTPSImageURL(ref.dest))
			}
			ui.Show(isBlockedRemote, func() {
				st.imageFallbackLink(ref.dest, ref.alt)
			}, func() {
				ui.DynamicOn(func() ImageState {
					if state := st.imageInfo(ref.dest, ref.alt, ref.title, ref.pending).State; state == ImageReady {
						return ImageReady
					}
					_ = st.imgTick.Get()
					return st.imageInfo(ref.dest, ref.alt, ref.title, ref.pending).State
				}, func(state ImageState) {
					info := st.imageInfo(ref.dest, ref.alt, ref.title, ref.pending)
					if state != ImageReady || info.Source == nil {
						if ref.pending || state == ImageLoading || state == ImageUnavailable {
							st.imagePendingSkeleton(ref.alt)
						} else {
							st.imageFallbackLink(ref.dest, ref.alt)
						}
						return
					}
					w, h := ui.ImageSize(info.Source)
					renderImg := func() ui.Element {
						is := style.Of(style.MaxWidth(style.Percent(100)), style.Radius(th.ImageRadius))
						if w > 0 && h > 0 {
							is = style.Of(is, style.Height(style.Auto), style.AspectRatio(w/h))
						}
						im := ui.Image(func() ui.ImageSource { return info.Source }).Fit(ui.Contain).Style(is)
						if ref.title != "" {
							im.Tooltip(ref.title)
						}
						return im
					}
					if st.o.OpenImage != nil {
						newMarkdownImageActionButton(
							ui.RoleImage,
							ref.alt,
							"",
							style.Cursor(theme.ControlCursor()),
							func() { st.o.OpenImage(info) },
							func() { renderImg() },
							style.Padding(0),
							style.MaxWidth(style.Percent(100)),
						)
						return
					}
					img := renderImg().Label(ref.alt)
					if st.o.OnImageClick != nil {
						img.Style(style.Cursor(theme.ControlCursor())).OnClick(func() { st.o.OnImageClick(ref.dest, ref.alt) })
					}
				})
			})
		})
	})
}
