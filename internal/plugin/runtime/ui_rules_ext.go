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

func attachManifestRules[T any](rt *Runtime, s *manifestRuleSyncer[T], fn func(string, []T), extract func([]pluginapi.UISlotDecl) []T) {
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
	for _, p := range cat.Plugins {
		if isUntrustedBuiltinNamespaceSpoof(p) {
			continue
		}
		seenIDs[p.ID] = struct{}{}
		active := p.Status == pluginhost.StatusEnabled && !p.UserDisabled
		syncManifestRules(rt, s, p.ID, active, p.UISlots, extract)
	}
	pruneManifestRuleOwners(rt, s, seenIDs)
}

func syncManifestRules[T any](rt *Runtime, s *manifestRuleSyncer[T], pluginID string, active bool, slots []pluginapi.UISlotDecl, extract func([]pluginapi.UISlotDecl) []T) {
	if rt == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}
	rt.mu.RLock()
	setter := s.setter
	rt.mu.RUnlock()
	if setter == nil {
		return
	}
	var items []T
	if active {
		items = extract(slots)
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
		return
	}
	setter(pid, items)
}

func pruneManifestRuleOwners[T any](rt *Runtime, s *manifestRuleSyncer[T], seenIDs map[string]struct{}) {
	if rt == nil {
		return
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
	if setter == nil {
		return
	}
	for _, id := range stale {
		setter(id, nil)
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

func (rt *Runtime) syncSkinManifests(pluginID string, active bool, slots []pluginapi.UISlotDecl) {
	syncManifestRules(rt, &rt.uiBridge.skins, pluginID, active, slots, rt.extractSkinManifests)
}

func (rt *Runtime) pruneRemovedSkinOwners(seenIDs map[string]struct{}) {
	pruneManifestRuleOwners(rt, &rt.uiBridge.skins, seenIDs)
}

func (rt *Runtime) syncReplyTransformRules(pluginID string, active bool, slots []pluginapi.UISlotDecl) {
	syncManifestRules(rt, &rt.uiBridge.replyTransforms, pluginID, active, slots, rt.extractReplyTransformRules)
}

func (rt *Runtime) pruneRemovedReplyTransformOwners(seenIDs map[string]struct{}) {
	pruneManifestRuleOwners(rt, &rt.uiBridge.replyTransforms, seenIDs)
}

func (rt *Runtime) extractSkinManifests(slots []pluginapi.UISlotDecl) []uischema.SkinManifest {
	var skins []uischema.SkinManifest
	for _, slot := range slots {
		if slot.Kind != pluginapi.UISlotSkin {
			continue
		}
		raw := bytes.TrimSpace(slot.Skin)
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var sm uischema.SkinManifest
		if err := json.Unmarshal(raw, &sm); err != nil {
			rt.reportError("skin decode", err)
			continue
		}
		if err := sm.Validate(); err != nil {
			rt.reportError("skin validate", err)
			continue
		}
		skins = append(skins, sm)
	}
	return skins
}

func (rt *Runtime) extractReplyTransformRules(slots []pluginapi.UISlotDecl) []uischema.ReplyTransformRule {
	var rules []uischema.ReplyTransformRule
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
			rt.reportError("reply_transform decode", err)
			continue
		}
		if err := rule.Validate(); err != nil {
			rt.reportError("reply_transform validate", err)
			continue
		}
		rules = append(rules, rule)
	}
	return rules
}
