//go:build !sharp_android

package main

import (
	"context"
	"errors"
	"net"
	"time"
)

func dialDeepSeek(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host != "api.deepseek.com" || port != "443" {
		return nil, errors.New("非预期模型服务地址")
	}
	dialer := net.Dialer{Timeout: 8 * time.Second}
	return dialer.DialContext(ctx, network, address)
}
