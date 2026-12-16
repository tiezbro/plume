//go:build !darwin && !windows

// proxy_other.go 为 Linux 及其他类 Unix 平台提供空系统代理钩子（由标准环境代理变量接管）。
package ota

func probeOSProxySettings() systemProxySettings {
	return systemProxySettings{}
}
