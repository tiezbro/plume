// mygo_page_media.go 实现内置浏览器标签页的硬静音停媒清场、非阻塞停止/刷新、加载失败状态与自动重定向循环熔断。
package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	domain "plume/internal/plugin/builtin/web/browser"
)

const pausePageMediaJS = `(function(){
  try {
    var pauseDoc = function(doc) {
      if (!doc || !doc.querySelectorAll) return;
      doc.querySelectorAll('video,audio').forEach(function(m) {
        try { m.pause(); } catch (_) {}
      });
      doc.querySelectorAll('iframe').forEach(function(f) {
        try { if (f.contentDocument) pauseDoc(f.contentDocument); } catch (_) {}
      });
    };
    pauseDoc(document);
  } catch (_) {}
})();`

// PauseAndMuteMedia 在面板隐藏、切走标签页或切换会话时立即硬件级静音，并异步暂停页面音视频解码。
func (p *mygoPage) PauseAndMuteMedia() {
	if p == nil || p.closed.Load() {
		return
	}
	p.hiddenMuted.Store(true)
	if p.wv == nil || p.wv.IsDestroyed() {
		return
	}
	if pg := p.wv.Page(); pg != nil {
		pg.SetAudioMuted(true)
		p.evalAsyncWithTimeout(pausePageMediaJS, 250*time.Millisecond)
	}
}

// RestoreHiddenMute 在浏览器面板重新回到可见状态时恢复非用户手动静音的音频输出。
func (p *mygoPage) RestoreHiddenMute() {
	if p == nil || p.closed.Load() {
		return
	}
	if !p.hiddenMuted.Swap(false) {
		return
	}
	if p.userMuted.Load() || p.wv == nil || p.wv.IsDestroyed() {
		return
	}
	if pg := p.wv.Page(); pg != nil {
		pg.SetAudioMuted(false)
	}
}

// SetUserMuted 设置用户主动切换的标签页静音状态（跨页面导航持久保持）。
func (p *mygoPage) SetUserMuted(muted bool) {
	if p == nil || p.closed.Load() {
		return
	}
	p.userMuted.Store(muted)
	if p.wv == nil || p.wv.IsDestroyed() {
		return
	}
	if pg := p.wv.Page(); pg != nil {
		pg.SetAudioMuted(muted || p.hiddenMuted.Load())
	}
	p.notifyUI()
}

// IsAudible 报告页面当前是否正在发声（来自原生 WebKit/WebView2 音频状态回调）。
func (p *mygoPage) IsAudible() bool {
	if p == nil || p.closed.Load() {
		return false
	}
	return p.audible.Load()
}

// IsAudioMuted 报告页面当前是否处于用户静音态。
func (p *mygoPage) IsAudioMuted() bool {
	if p == nil || p.closed.Load() {
		return false
	}
	return p.userMuted.Load()
}

// silenceBeforeDestroy 在销毁 WebView 前零延迟切断声音并导航至 about:blank 彻底卸载音视频管线，
// 防止 macOS WKWebView 异步释放窗口内继续后台发声。
func (p *mygoPage) silenceBeforeDestroy() {
	if p == nil || p.wv == nil || p.wv.IsDestroyed() {
		return
	}
	p.audible.Store(false)
	if pg := p.wv.Page(); pg != nil {
		pg.SetAudioMuted(true)
		_ = pg.LoadURL("about:blank")
	}
}

// ReloadNonBlocking 供 UI 工具栏主线程安全触发刷新（不调 pg.Eval 避免 await 重入），同时复位循环熔断与错误态。
func (p *mygoPage) ReloadNonBlocking() {
	if pg := p.wv.Page(); pg != nil {
		p.updateState(func(s *mygoPageState) {
			s.loading = true
			s.loadError = ""
			s.loadErrorURL = ""
			s.redirectLoopBlocked = false
			s.redirectLoopURL = ""
			s.autoNavTimes = nil
		})
		pg.Reload()
		p.notifyUI()
	}
}

// StopLoadingNonBlocking 供工具栏加载态「✕ 停止」按钮零阻塞中止当前加载与自动刷新。
func (p *mygoPage) StopLoadingNonBlocking() {
	if p == nil {
		return
	}
	if p.wv != nil && !p.wv.IsDestroyed() {
		if pg := p.wv.Page(); pg != nil {
			pg.Stop()
		}
	}
	p.updateState(func(s *mygoPageState) { s.loading = false })
	p.notifyUI()
}

const (
	redirectLoopWindow    = 2 * time.Second
	redirectLoopThreshold = 8
)

// shouldTripRedirectLoop 在滑动时间窗内统计非用户主动发起的连续导航/重载次数，达到阈值即触发熔断。
func shouldTripRedirectLoop(prev []time.Time, now time.Time) ([]time.Time, bool) {
	cutoff := now.Add(-redirectLoopWindow)
	kept := make([]time.Time, 0, len(prev)+1)
	for _, ts := range prev {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	return kept, len(kept) >= redirectLoopThreshold
}

// evaluateWillNavigate 统一执行安全策略与自动重定向死循环熔断判定（纯状态操作，便于无头单测直测）。
func (p *mygoPage) evaluateWillNavigate(targetURL string, userInitiated bool, now time.Time) (allow bool, loopTripped bool, blockedReason string) {
	if !userInitiated {
		var tripped bool
		p.updateState(func(s *mygoPageState) {
			var next []time.Time
			next, tripped = shouldTripRedirectLoop(s.autoNavTimes, now)
			s.autoNavTimes = next
			if tripped {
				s.redirectLoopBlocked = true
				s.redirectLoopURL = targetURL
				s.loading = false
			}
		})
		if tripped {
			return false, true, ""
		}
	} else {
		p.updateState(func(s *mygoPageState) {
			s.redirectLoopBlocked = false
			s.redirectLoopURL = ""
			s.autoNavTimes = nil
			s.loadError = ""
			s.loadErrorURL = ""
		})
	}
	allowed, reason := p.shouldAllowNavigation(targetURL)
	if !allowed {
		if reason != "" {
			p.updateState(func(s *mygoPageState) { s.lastBlockedNav = reason })
		}
		return false, false, reason
	}
	p.updateState(func(s *mygoPageState) {
		s.loading = true
		s.loadError = ""
		s.loadErrorURL = ""
	})
	return true, false, ""
}

// recordLoadFailure 记录非取消类的页面加载失败，供浏览器面板呈现可重试错误恢复态。
func (p *mygoPage) recordLoadFailure(err *mygo.LoadError) {
	if err == nil || err.Code == -999 || strings.Contains(strings.ToLower(err.Description), "cancel") {
		p.updateState(func(s *mygoPageState) { s.loading = false })
		return
	}
	msg := strings.TrimSpace(err.Description)
	if msg == "" {
		msg = "ERR"
	}
	p.updateState(func(s *mygoPageState) {
		s.loading = false
		s.loadError = msg
		s.loadErrorURL = strings.TrimSpace(err.URL)
	})
}

func (p *mygoPage) LoadErrorState() (msg, failedURL string) {
	st := p.loadState()
	return st.loadError, st.loadErrorURL
}

func (p *mygoPage) RedirectLoopState() (blocked bool, targetURL string) {
	st := p.loadState()
	return st.redirectLoopBlocked, st.redirectLoopURL
}

// Favicon 返回当前站点已解码缓存的原生图标位图（无图标、跨域受限或换源清空时返回 nil，由上层回退站点首字母徽章）。
func (p *mygoPage) Favicon() *ui.Bitmap {
	if p == nil {
		return nil
	}
	return p.loadState().favicon
}

// pageOriginKey 提取 http/https 页面源标识（scheme://host），供换站清空旧 Favicon 防串图。
func pageOriginKey(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.HasPrefix(trimmed, domain.LocalScheme+"://") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

const (
	faviconMaxBase64Bytes = 48 * 1024
	faviconMaxDimension   = 128
)

// decodeFaviconDataURL 安全校验并解码页面内 canvas 导出的小尺寸 PNG Favicon，防止畸形或超大载荷。
func decodeFaviconDataURL(raw string) *ui.Bitmap {
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(raw, prefix) {
		return nil
	}
	b64 := strings.TrimSpace(raw[len(prefix):])
	if b64 == "" || len(b64) > faviconMaxBase64Bytes {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(data) == 0 {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 || b.Dx() > faviconMaxDimension || b.Dy() > faviconMaxDimension {
		return nil
	}
	return ui.NewBitmap(img)
}

// kickPageMetaAndFaviconJS 在页面自身上下文内零 SSRF 采集 document.title 并异步绘制 32×32 PNG Favicon。
const kickPageMetaAndFaviconJS = `(function(){
  try {
    var origin = location.origin || '';
    var title = (document.title || '').trim();
    var st = window.__plumeFavState;
    if (st && st.origin === origin && st.done) {
      return JSON.stringify({title: title, favicon: st.data || '', done: true});
    }
    if (!st || st.origin !== origin) {
      st = {origin: origin, done: false, data: ''};
      window.__plumeFavState = st;
      var href = '';
      var links = document.querySelectorAll('link[rel]');
      for (var i = 0; i < links.length; i++) {
        var rel = (links[i].getAttribute('rel') || '').toLowerCase();
        if (rel.indexOf('icon') !== -1 && links[i].href) {
          href = links[i].href;
          if (rel.indexOf('shortcut') === -1 && rel.indexOf('apple') === -1) break;
        }
      }
      if (!href && (location.protocol === 'http:' || location.protocol === 'https:')) {
        href = location.origin + '/favicon.ico';
      }
      if (!href) {
        st.done = true;
      } else {
        var img = new Image();
        img.crossOrigin = 'anonymous';
        img.onload = function() {
          try {
            var c = document.createElement('canvas');
            c.width = 32; c.height = 32;
            var ctx = c.getContext('2d');
            if (ctx) {
              ctx.drawImage(img, 0, 0, 32, 32);
              st.data = c.toDataURL('image/png');
            }
          } catch (_) { st.data = ''; }
          st.done = true;
        };
        img.onerror = function() { st.data = ''; st.done = true; };
        img.src = href;
      }
    }
    return JSON.stringify({title: title, favicon: st.data || '', done: !!st.done});
  } catch (_) {
    return JSON.stringify({title: '', favicon: '', done: true});
  }
})();`

type pageMetaFaviconPayload struct {
	Title   string `json:"title"`
	Favicon string `json:"favicon"`
	Done    bool   `json:"done"`
}

// schedulePageMetaAndFaviconSync 在页面加载完成后异步兜底同步 document.title 与原生 Favicon：
// 使用 metaSyncGen 原子世代去重防旧导航回写，使用 context.WithTimeout + time.NewTicker 零裸 Sleep。
func (p *mygoPage) schedulePageMetaAndFaviconSync() {
	if p == nil || p.closed.Load() || p.wv == nil || p.wv.IsDestroyed() {
		return
	}
	curURL := strings.TrimSpace(p.URL())
	if curURL == "" || curURL == "about:blank" || strings.HasPrefix(curURL, domain.LocalScheme+"://") {
		return
	}
	origin := pageOriginKey(curURL)
	gen := p.metaSyncGen.Add(1)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		tryOnce := func() bool {
			if p.closed.Load() || p.metaSyncGen.Load() != gen || p.wv == nil || p.wv.IsDestroyed() {
				return true
			}
			pg := p.wv.Page()
			if pg == nil {
				return true
			}
			evalCtx, evalCancel := context.WithTimeout(ctx, 800*time.Millisecond)
			val, err := pg.EvalContext(evalCtx, kickPageMetaAndFaviconJS)
			evalCancel()
			if err != nil {
				return true
			}
			raw, _ := val.(string)
			if strings.TrimSpace(raw) == "" {
				return true
			}
			var out pageMetaFaviconPayload
			if json.Unmarshal([]byte(raw), &out) != nil {
				return true
			}
			if p.closed.Load() || p.metaSyncGen.Load() != gen {
				return true
			}
			if title := strings.TrimSpace(out.Title); title != "" {
				p.applyTitleUpdate(title)
			}
			if out.Done {
				if bmp := decodeFaviconDataURL(out.Favicon); bmp != nil && origin != "" {
					p.applyFaviconUpdate(origin, bmp, gen)
				}
				return true
			}
			return false
		}

		if tryOnce() {
			return
		}
		ticker := time.NewTicker(220 * time.Millisecond)
		defer ticker.Stop()
		for range 10 {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if tryOnce() {
					return
				}
			}
		}
	}()
}

// applyFaviconUpdate 在世代号与当前页面源匹配时写入解码好的原生 Favicon 位图并局部刷新顶栏。
func (p *mygoPage) applyFaviconUpdate(origin string, bmp *ui.Bitmap, gen uint64) bool {
	if p == nil || bmp == nil || origin == "" || p.closed.Load() {
		return false
	}
	if gen > 0 && p.metaSyncGen.Load() != gen {
		return false
	}
	applied := false
	p.updateState(func(s *mygoPageState) {
		curOrigin := pageOriginKey(s.lastURL)
		if curOrigin != "" && curOrigin != origin {
			return
		}
		s.favicon = bmp
		s.faviconOrigin = origin
		applied = true
	})
	if applied {
		p.notifyMetaUI()
	}
	return applied
}
