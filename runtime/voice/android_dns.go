package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

const providerHost = "api.deepseek.com"

func dialProvider(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host != providerHost || port != "443" {
		return nil, errors.New("unexpected provider address")
	}
	dialer := net.Dialer{Timeout: 8 * time.Second}
	if !strings.HasPrefix(network, "tcp") {
		return nil, errors.New("unexpected provider network")
	}
	addresses, err := androidIPv4(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("Android DNS: %w", err)
	}
	for _, ip := range addresses {
		var conn net.Conn
		conn, err = dialer.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, fmt.Errorf("DeepSeek connection: %w", err)
}

// Android 4.2's Bionic delegates getaddrinfo to this local Unix socket.
// The Linux ARM build has no Bionic, so it uses the same DNS protocol.
func androidIPv4(ctx context.Context, host string) ([]net.IP, error) {
	if host != providerHost {
		return nil, errors.New("unexpected DNS name")
	}
	dialer := net.Dialer{Timeout: 4 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", "/dev/socket/dnsproxyd")
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	closeOnCancel := context.AfterFunc(ctx, func() { conn.Close() })
	defer closeOnCancel()
	if err := conn.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
		return nil, err
	}
	if _, err := io.WriteString(conn, "getaddrinfo "+host+" ^ 0 2 1 6\x00"); err != nil {
		return nil, err
	}

	var code [4]byte
	if _, err := io.ReadFull(conn, code[:]); err != nil {
		return nil, err
	}
	if string(code[:3]) != "222" {
		return nil, fmt.Errorf("Android resolver status %q", code[:3])
	}

	var result []net.IP
	for i := 0; i < 32; i++ {
		info, err := readDNSField(conn, 128)
		if err != nil {
			return nil, err
		}
		if len(info) == 0 {
			break
		}
		address, err := readDNSField(conn, 128)
		if err != nil {
			return nil, err
		}
		if _, err = readDNSField(conn, 1024); err != nil {
			return nil, err
		}
		if len(address) >= 8 && binary.LittleEndian.Uint16(address) == 2 {
			result = append(result, net.IPv4(address[4], address[5], address[6], address[7]))
		}
	}
	if len(result) == 0 {
		return nil, errors.New("no IPv4 for DeepSeek")
	}
	return result, nil
}

func readDNSField(reader io.Reader, limit uint32) ([]byte, error) {
	var size uint32
	if err := binary.Read(reader, binary.BigEndian, &size); err != nil {
		return nil, err
	}
	if size > limit {
		return nil, errors.New("oversized Android DNS response")
	}
	field := make([]byte, size)
	_, err := io.ReadFull(reader, field)
	return field, err
}
