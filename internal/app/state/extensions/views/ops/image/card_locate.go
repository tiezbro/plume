// card_locate.go 维护 UI 主线程独占的短 TTL（5 秒）待定位生图卡片槽位，
// 保障从画廊「在对话中查看」切入目标会话时，即使目标工具卡延迟挂载也能消费一次 image.locate 滚动与 2200ms 闪烁。
package image

import (
	"strings"
	"time"
)

const pendingCardLocateTTL = 5 * time.Second

type pendingCardLocate struct {
	sessionID string
	callID    string
	mediaRef  string
	expiresAt time.Time
}

// pendingCardLocates 仅在 UI 主线程读写（零互斥锁），按 sessionID 保留最近一次待定位请求。
var pendingCardLocates = map[string]pendingCardLocate{}

// SetPendingCardLocate 登记一次短 TTL 待定位目标，供延迟挂载的内联生图工具卡在首帧后自动消费。
func SetPendingCardLocate(sessionID, callID, mediaRef string, now time.Time) {
	sid := strings.TrimSpace(sessionID)
	cid := strings.TrimSpace(callID)
	ref := strings.TrimSpace(mediaRef)
	if sid == "" || (cid == "" && ref == "") {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	pruneExpiredCardLocates(now)
	pendingCardLocates[sid] = pendingCardLocate{
		sessionID: sid,
		callID:    cid,
		mediaRef:  ref,
		expiresAt: now.Add(pendingCardLocateTTL),
	}
}

func pruneExpiredCardLocates(now time.Time) {
	for sid, ent := range pendingCardLocates {
		if now.After(ent.expiresAt) {
			delete(pendingCardLocates, sid)
		}
	}
}

func consumePendingCardLocate(st cardState, now time.Time) bool {
	sid := strings.TrimSpace(st.sessionID)
	if sid == "" || len(pendingCardLocates) == 0 {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	pruneExpiredCardLocates(now)
	ent, ok := pendingCardLocates[sid]
	if !ok {
		return false
	}
	if !st.matchesFlash(ent.callID, ent.mediaRef) {
		return false
	}
	delete(pendingCardLocates, sid)
	return true
}
