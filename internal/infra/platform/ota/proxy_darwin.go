//go:build darwin

// proxy_darwin.go 在 macOS 桌面环境下通过 scutil --proxy 读取系统全局 HTTP/HTTPS/SOCKS 代理配置。
package ota

import (
	"context"
	"os/exec"
	"time"
)

func probeOSProxySettings() systemProxySettings {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "scutil", "--proxy").Output()
	if err != nil {
		return systemProxySettings{}
	}
	return parseDarwinScutilProxy(string(out))
}
