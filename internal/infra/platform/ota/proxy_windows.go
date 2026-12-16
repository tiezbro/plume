//go:build windows

// proxy_windows.go 在 Windows 桌面环境下读取注册表 Internet Settings 系统全局代理配置。
package ota

import "golang.org/x/sys/windows/registry"

func probeOSProxySettings() systemProxySettings {
	k, err := registry.OpenKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.QUERY_VALUE,
	)
	if err != nil {
		return systemProxySettings{}
	}
	defer func() { _ = k.Close() }()

	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return systemProxySettings{}
	}
	server, _, err := k.GetStringValue("ProxyServer")
	if err != nil || server == "" {
		return systemProxySettings{}
	}
	bypass, _, _ := k.GetStringValue("ProxyOverride")
	return parseWindowsProxyServer(server, bypass)
}
