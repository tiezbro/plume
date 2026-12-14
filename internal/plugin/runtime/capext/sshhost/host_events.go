// host_events.go 封装特权 SSH 宿主面向主壳的实时事件载荷编排、租约汇总与批量本地路径手势授权辅助。
package sshhost

import (
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// HostEventSink 描述主壳接收 SSH 实时事件、待审角标计数与断连终端中继释放的受控回调集合。
type HostEventSink struct {
	DefaultPluginID string
	Emit            func(lease Lease, event string, payload any)
	OnBadgeChange   func(pending int)
	OnReleaseRelay  func(pluginID, connectionID string)
}

// NewServiceWithHostEvents 初始化特权 SSH 宿主服务，并将审批、指标、传输与远端断连事件统一编排为标准宿主推送载荷。
func NewServiceWithHostEvents(dataDir string, sink HostEventSink) (*Service, error) {
	var svc *Service
	var err error
	defaultPID := strings.TrimSpace(sink.DefaultPluginID)
	emit := func(lease Lease, event string, payload any) {
		if sink.Emit != nil {
			sink.Emit(lease, event, payload)
		}
	}

	svc, err = NewService(ServiceOptions{
		DataDir: dataDir,
		OnApprovalChange: func() {
			if svc == nil {
				return
			}
			if sink.OnBadgeChange != nil && svc.Gate() != nil {
				sink.OnBadgeChange(svc.Gate().PendingCount())
			}
			leases := svc.ApprovalEventLeases()
			if len(leases) == 0 {
				// 最后一个待批命令消解且当前无活跃连接时，仍须向已挂载页面下发清空事件以消除残留审批横幅。
				emit(Lease{PluginID: defaultPID}, "approvals", map[string]any{
					"approvals": []pluginapi.SSHApprovalView{},
					"refresh":   true,
				})
				return
			}
			for _, lease := range leases {
				emit(lease, "approvals", map[string]any{"refresh": true})
			}
		},
		OnMetricsUpdate: func(connectionID string, snap MetricsSnapshot) {
			if svc == nil {
				return
			}
			ls, ok := svc.Pool().Get(connectionID)
			if !ok || ls == nil {
				return
			}
			emit(ls.Lease, "metrics", map[string]any{
				"connectionId": connectionID,
				"metrics":      snap.ToPluginAPI(),
			})
		},
		OnTransferUpdate: func(snap TransferSnapshot) {
			payload := map[string]any{"transfer": snap.ToPluginAPI()}
			if snap.State == TransferCompleted && snap.Direction == TransferUpload {
				payload["connectionId"] = snap.ConnectionID
				payload["sftpRefresh"] = true
			}
			emit(snap.Lease, "transfer", payload)
		},
		OnSessionDisconnect: func(connectionID string, lease Lease, exitCode int) {
			if sink.OnReleaseRelay != nil {
				sink.OnReleaseRelay(lease.Normalized().PluginID, connectionID)
			}
			emit(lease, "disconnected", map[string]any{
				"disconnectedConnectionId": connectionID,
				"exitCode":                 exitCode,
				"refresh":                  true,
			})
		},
	})
	if err != nil {
		return nil, err
	}
	return svc, nil
}

// AuthorizeLocalFiles 逐项校验并登记用户通过多选或拖拽手势授权的本地文件路径；
// 合法文件全部入表并返回，若存在非法或目录项则同时返回首个错误供界面提示。
func (s *Service) AuthorizeLocalFiles(pluginID string, absPaths []string) ([]string, error) {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return nil, ErrInvalidLease
	}
	authorized := make([]string, 0, len(absPaths))
	var firstErr error
	for _, raw := range absPaths {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if err := s.AuthorizeLocalFile(pid, trimmed); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		authorized = append(authorized, trimmed)
	}
	return authorized, firstErr
}

// AuthorizeLocalPaths 按文件或目录模式统一校验并登记系统选择器返回的本地路径列表。
func (s *Service) AuthorizeLocalPaths(pluginID string, directory bool, absPaths []string) ([]string, error) {
	if len(absPaths) == 0 {
		return nil, nil
	}
	if !directory {
		return s.AuthorizeLocalFiles(pluginID, absPaths)
	}
	picked := strings.TrimSpace(absPaths[0])
	if picked == "" {
		return nil, nil
	}
	if err := s.AuthorizeLocalDir(pluginID, picked); err != nil {
		return nil, err
	}
	return []string{picked}, nil
}

// ApprovalEventLeases 汇总当前存在滞留审批或活跃连接的去重租约列表，供宿主定向推送审批变更事件。
func (s *Service) ApprovalEventLeases() []Lease {
	if s == nil {
		return nil
	}
	seen := make(map[Lease]struct{})
	var leases []Lease
	add := func(lease Lease) {
		norm := lease.Normalized()
		if !norm.Valid() {
			return
		}
		if _, dup := seen[norm]; dup {
			return
		}
		seen[norm] = struct{}{}
		leases = append(leases, norm)
	}
	if s.gate != nil {
		for _, req := range s.gate.Pending() {
			add(req.Lease)
		}
	}
	if s.pool != nil {
		for _, snap := range s.pool.ListSnapshots() {
			add(snap.Lease)
		}
	}
	return leases
}

// InstanceTag 返回与宿主 Surface 实例世代匹配的标签（"inst:<pluginID>:<gen>"），无世代号时返回空串。
func (l Lease) InstanceTag() string {
	norm := l.Normalized()
	if norm.PluginID == "" || norm.InstanceGen == 0 {
		return ""
	}
	return fmt.Sprintf("inst:%s:%d", norm.PluginID, norm.InstanceGen)
}

// IsSessionDisconnected 报告指定连接是否仍在连接池中且已被标记为断开状态。
func (s *Service) IsSessionDisconnected(connectionID string) bool {
	if s == nil || s.pool == nil {
		return false
	}
	ls, ok := s.pool.Get(connectionID)
	return ok && ls != nil && !ls.Snapshot().Connected
}
