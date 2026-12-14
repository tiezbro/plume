// offer_coordinator.go 在主 UI 线程维护 V06（BuildOffer）与 V08（BuildComposer）之间的活动认领与排他决策表，
// 零互斥锁、零 UI 指针外挂 map，并通过有界 FIFO 与 OnCleanup 回收杜绝重复决策与内存增长。
package spawnsession

import "strings"

const maxSettledOfferRecords = 64

type offerDecisionKey struct {
	sessionID string
	offerID   string
}

type offerHostClaim struct {
	windowID  string
	paneID    string
	sessionID string
	offerID   string
}

type offerCoordinator struct {
	nextID       uint64
	activeClaims map[uint64]offerHostClaim
	inFlight     map[offerDecisionKey]bool
	settledSet   map[offerDecisionKey]struct{}
	settledOrder []offerDecisionKey
	listeners    map[uint64]func()
}

var offerCoord = offerCoordinator{
	activeClaims: make(map[uint64]offerHostClaim),
	inFlight:     make(map[offerDecisionKey]bool),
	settledSet:   make(map[offerDecisionKey]struct{}),
	listeners:    make(map[uint64]func()),
}

func makeOfferDecisionKey(sessionID, offerID string) offerDecisionKey {
	return offerDecisionKey{
		sessionID: strings.TrimSpace(sessionID),
		offerID:   strings.TrimSpace(offerID),
	}
}

func (c *offerCoordinator) registerClaim(windowID, paneID, sessionID, offerID string) uint64 {
	oid := strings.TrimSpace(offerID)
	if oid == "" {
		return 0
	}
	c.nextID++
	id := c.nextID
	c.activeClaims[id] = offerHostClaim{
		windowID:  strings.TrimSpace(windowID),
		paneID:    strings.TrimSpace(paneID),
		sessionID: strings.TrimSpace(sessionID),
		offerID:   oid,
	}
	return id
}

func (c *offerCoordinator) releaseClaim(id uint64) {
	if id == 0 {
		return
	}
	if _, ok := c.activeClaims[id]; !ok {
		return
	}
	delete(c.activeClaims, id)
	c.scheduleNotify()
}

func (c *offerCoordinator) isHostedByOfferView(windowID, paneID, sessionID, offerID string) bool {
	oid := strings.TrimSpace(offerID)
	if oid == "" {
		return false
	}
	wid := strings.TrimSpace(windowID)
	pid := strings.TrimSpace(paneID)
	sid := strings.TrimSpace(sessionID)
	for _, claim := range c.activeClaims {
		if claim.offerID != oid {
			continue
		}
		if sid != "" && claim.sessionID != "" && claim.sessionID != sid {
			continue
		}
		if wid != "" && claim.windowID != "" && claim.windowID != wid {
			continue
		}
		if pid != "" && claim.paneID != "" && claim.paneID != pid {
			continue
		}
		return true
	}
	return false
}

func (c *offerCoordinator) isOfferSettled(sessionID, offerID string) bool {
	k := makeOfferDecisionKey(sessionID, offerID)
	if k.offerID == "" {
		return false
	}
	if _, ok := c.settledSet[k]; ok {
		return true
	}
	if k.sessionID == "" {
		for sk := range c.settledSet {
			if sk.offerID == k.offerID {
				return true
			}
		}
		return false
	}
	_, ok := c.settledSet[offerDecisionKey{offerID: k.offerID}]
	return ok
}

func (c *offerCoordinator) isOfferBusyOrSettled(sessionID, offerID string) bool {
	if c.isOfferSettled(sessionID, offerID) {
		return true
	}
	k := makeOfferDecisionKey(sessionID, offerID)
	if k.offerID == "" {
		return false
	}
	if c.inFlight[k] {
		return true
	}
	// 当任一侧未携带 sessionID 时按 offerID 兜底拦截重复决策。
	if k.sessionID == "" {
		for fk := range c.inFlight {
			if fk.offerID == k.offerID {
				return true
			}
		}
		return false
	}
	return c.inFlight[offerDecisionKey{offerID: k.offerID}]
}

func (c *offerCoordinator) beginDecision(sessionID, offerID string) bool {
	k := makeOfferDecisionKey(sessionID, offerID)
	if k.offerID == "" {
		return false
	}
	if c.isOfferBusyOrSettled(k.sessionID, k.offerID) {
		return false
	}
	c.inFlight[k] = true
	c.notifyListeners()
	return true
}

func (c *offerCoordinator) finishDecision(sessionID, offerID string, settled bool) {
	k := makeOfferDecisionKey(sessionID, offerID)
	if k.offerID == "" {
		return
	}
	delete(c.inFlight, k)
	if settled {
		c.markSettledLocked(k)
	}
	c.notifyListeners()
}

func (c *offerCoordinator) markSettled(sessionID, offerID string) {
	k := makeOfferDecisionKey(sessionID, offerID)
	if k.offerID == "" {
		return
	}
	delete(c.inFlight, k)
	if _, exists := c.settledSet[k]; exists {
		return
	}
	c.markSettledLocked(k)
	c.notifyListeners()
}

func (c *offerCoordinator) markSettledLocked(k offerDecisionKey) {
	if _, exists := c.settledSet[k]; exists {
		return
	}
	c.settledSet[k] = struct{}{}
	c.settledOrder = append(c.settledOrder, k)
	if len(c.settledOrder) > maxSettledOfferRecords {
		drop := len(c.settledOrder) - maxSettledOfferRecords
		for _, old := range c.settledOrder[:drop] {
			delete(c.settledSet, old)
		}
		c.settledOrder = append([]offerDecisionKey(nil), c.settledOrder[drop:]...)
	}
}

func (c *offerCoordinator) subscribe(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	c.nextID++
	id := c.nextID
	c.listeners[id] = fn
	return func() {
		delete(c.listeners, id)
	}
}

func (c *offerCoordinator) notifyListeners() {
	if len(c.listeners) == 0 {
		return
	}
	fns := make([]func(), 0, len(c.listeners))
	for _, fn := range c.listeners {
		fns = append(fns, fn)
	}
	for _, fn := range fns {
		fn()
	}
}

func (c *offerCoordinator) scheduleNotify() {
	if len(c.listeners) == 0 {
		return
	}
	// 因为视图构建体内严禁同步写其他视图的 Signal（触发 OwnedWrites），所以挂载期通过 c.Post 延后到帧外通知。
	if ctx := currentUIContext(); ctx != nil {
		ctx.Post(func() {
			c.notifyListeners()
		})
	}
}

func resetOfferCoordinator() {
	clear(offerCoord.activeClaims)
	clear(offerCoord.inFlight)
	clear(offerCoord.settledSet)
	offerCoord.settledOrder = nil
	clear(offerCoord.listeners)
}
