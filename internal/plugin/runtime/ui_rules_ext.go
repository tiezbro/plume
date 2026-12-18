// ui_rules_ext.go 提供泛型零 IPC 清单规则同步器 manifestRuleSyncer，统一桥接 tool_line、skin 与 reply_transform 的热同步与卸载清理。
package pluginruntime

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	pluginhost "plume/internal/plugin/host"
)

type manifestRuleSyncer[T any] struct {
	setter func(owner string, items []T)
	owners map[string]struct{}
}

func attachManifestRules[T any](
	rt *Runtime,
	s *manifestRuleSyncer[T],
	fn func(string, []T),
	extract func([]pluginapi.UISlotDecl) ([]T, []syncDeferredError),
) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	s.setter = fn
	rt.mu.Unlock()
	if fn == nil || rt.host == nil {
		return
	}
	cat := rt.host.List()
	seenIDs := make(map[string]struct{}, len(cat.Plugins))
	var callbacks []func()
	var errs []syncDeferredError
	for _, p := range cat.Plugins {
		if isUntrustedBuiltinNamespaceSpoof(p) {
			continue
		}
		seenIDs[p.ID] = struct{}{}
		active := p.Status == pluginhost.StatusEnabled && !p.UserDisabled
		cb, itemErrs := collectManifestRuleSync(rt, s, p.ID, active, p.UISlots, extract)
		if cb != nil {
			callbacks = append(callbacks, cb)
		}
		errs = append(errs, itemErrs...)
	}
	if cb := collectManifestRulePrune(rt, s, seenIDs); cb != nil {
		callbacks = append(callbacks, cb)
	}
	for _, item := range errs {
		rt.reportError(item.op, item.err)
	}
	for _, cb := range callbacks {
		cb()
	}
}

func appendManifestRuleSync(deferred *syncDeferredWork, cb func(), errs []syncDeferredError) {
	if deferred == nil {
		return
	}
	if len(errs) > 0 {
		deferred.errors = append(deferred.errors, errs...)
	}
	if cb != nil {
		deferred.ruleCallbacks = append(deferred.ruleCallbacks, cb)
	}
}

// collectManifestRuleSync 仅更新规则归属表并返回延迟外部回调与解码错误，避免在持有 syncMu 时同步回调上层。
func collectManifestRuleSync[T any](
	rt *Runtime,
	s *manifestRuleSyncer[T],
	pluginID string,
	active bool,
	slots []pluginapi.UISlotDecl,
	extract func([]pluginapi.UISlotDecl) ([]T, []syncDeferredError),
) (func(), []syncDeferredError) {
	if rt == nil {
		return nil, nil
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return nil, nil
	}
	rt.mu.RLock()
	setter := s.setter
	rt.mu.RUnlock()
	if setter == nil {
		return nil, nil
	}
	var items []T
	var errs []syncDeferredError
	if active {
		items, errs = extract(slots)
	}
	rt.mu.Lock()
	_, hadOwner := s.owners[pid]
	if len(items) > 0 {
		if s.owners == nil {
			s.owners = make(map[string]struct{})
		}
		s.owners[pid] = struct{}{}
	} else {
		delete(s.owners, pid)
	}
	rt.mu.Unlock()
	// 因为先前未持有规则且本次仍为空，所以跳过空派发，避免热启停时为全部无规则插件刷出冗余 UI 通知。
	if !hadOwner && len(items) == 0 {
		return nil, errs
	}
	return func() {
		setter(pid, items)
	}, errs
}

func collectManifestRulePrune[T any](rt *Runtime, s *manifestRuleSyncer[T], seenIDs map[string]struct{}) func() {
	if rt == nil {
		return nil
	}
	rt.mu.Lock()
	setter := s.setter
	var stale []string
	for id := range s.owners {
		if _, ok := seenIDs[id]; !ok {
			stale = append(stale, id)
			delete(s.owners, id)
		}
	}
	rt.mu.Unlock()
	if setter == nil || len(stale) == 0 {
		return nil
	}
	return func() {
		for _, id := range stale {
			setter(id, nil)
		}
	}
}

// AttachSkinManifests 绑定外部插件零 IPC 主题皮肤清单的同步目标（通常接入 skinstudio.Store.SetExternalSkins）。
// 传入非 nil 回调时立即同步一次当前已验证目录的全部 skin 声明。
func (rt *Runtime) AttachSkinManifests(fn func(owner string, skins []uischema.SkinManifest)) {
	attachManifestRules(rt, &rt.uiBridge.skins, fn, rt.extractSkinManifests)
}

// AttachReplyTransformRules 绑定外部插件零 IPC 回复文本改写规则的同步目标（通常接入 pluginsurface.State.SetReplyTransformRules）。
// 传入非 nil 回调时立即同步一次当前已验证目录的全部 reply_transform 规则。
func (rt *Runtime) AttachReplyTransformRules(fn func(owner string, rules []uischema.ReplyTransformRule)) {
	attachManifestRules(rt, &rt.uiBridge.replyTransforms, fn, rt.extractReplyTransformRules)
}

func (rt *Runtime) syncSkinManifests(pluginID string, active bool, slots []pluginapi.UISlotDecl, deferred *syncDeferredWork) {
	cb, errs := collectManifestRuleSync(rt, &rt.uiBridge.skins, pluginID, active, slots, rt.extractSkinManifests)
	appendManifestRuleSync(deferred, cb, errs)
}

func (rt *Runtime) pruneRemovedSkinOwners(seenIDs map[string]struct{}, deferred *syncDeferredWork) {
	appendManifestRuleSync(deferred, collectManifestRulePrune(rt, &rt.uiBridge.skins, seenIDs), nil)
}

func (rt *Runtime) syncReplyTransformRules(pluginID string, active bool, slots []pluginapi.UISlotDecl, deferred *syncDeferredWork) {
	cb, errs := collectManifestRuleSync(rt, &rt.uiBridge.replyTransforms, pluginID, active, slots, rt.extractReplyTransformRules)
	appendManifestRuleSync(deferred, cb, errs)
}

func (rt *Runtime) pruneRemovedReplyTransformOwners(seenIDs map[string]struct{}, deferred *syncDeferredWork) {
	appendManifestRuleSync(deferred, collectManifestRulePrune(rt, &rt.uiBridge.replyTransforms, seenIDs), nil)
}

func (rt *Runtime) extractSkinManifests(slots []pluginapi.UISlotDecl) ([]uischema.SkinManifest, []syncDeferredError) {
	var skins []uischema.SkinManifest
	var errs []syncDeferredError
	for _, slot := range slots {
		if slot.Kind != pluginapi.UISlotSkin {
			continue
		}
		raw := bytes.TrimSpace(slot.Skin)
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		sm, err := uischema.DecodeSkinManifest(raw)
		if err != nil {
			errs = append(errs, syncDeferredError{op: "skin decode/validate", err: err})
			continue
		}
		skins = append(skins, sm)
	}
	return skins, errs
}

func (rt *Runtime) extractReplyTransformRules(slots []pluginapi.UISlotDecl) ([]uischema.ReplyTransformRule, []syncDeferredError) {
	var rules []uischema.ReplyTransformRule
	var errs []syncDeferredError
	for _, slot := range slots {
		if slot.Kind != pluginapi.UISlotReplyTransform {
			continue
		}
		raw := bytes.TrimSpace(slot.ReplyTransform)
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var rule uischema.ReplyTransformRule
		if err := json.Unmarshal(raw, &rule); err != nil {
			errs = append(errs, syncDeferredError{op: "reply_transform decode", err: err})
			continue
		}
		if err := rule.Validate(); err != nil {
			errs = append(errs, syncDeferredError{op: "reply_transform validate", err: err})
			continue
		}
		rules = append(rules, rule)
	}
	return rules, errs
}
