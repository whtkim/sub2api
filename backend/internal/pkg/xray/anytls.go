package xray

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"io"
	"net"
	"slices"
	"strconv"
	"time"

	anytls "github.com/anytls/sing-anytls"
	"github.com/sagernet/sing/common/logger"
	"github.com/sagernet/sing/protocol/socks/socks5"
)

type anyTLSConfig struct {
	address, password, serverName string
	alpn                          []string
	unverified                    bool
}

type anyTLSListener struct {
	net.Listener
	client *anytls.Client
	cancel context.CancelFunc
}

func (n Node) startAnyTLS() (*Instance, error) {
	cfg := n.anyTLS
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: 15 * time.Second}, Config: &tls.Config{
		ServerName: cfg.serverName, NextProtos: cfg.alpn, MinVersion: tls.VersionTLS12,
		// Only explicit manual imports may honor an unverified link.
		InsecureSkipVerify: cfg.unverified,
	}}
	addr := net.JoinHostPort(cfg.address, strconv.Itoa(n.Port))
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	client, err := anytls.NewClient(ctx, anytls.ClientConfig{
		Password: cfg.password, Logger: logger.NOP(),
		IdleSessionCheckInterval: 30 * time.Second, IdleSessionTimeout: 2 * time.Minute,
		DialOut: func(ctx context.Context) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp", addr)
		},
	})
	if err != nil {
		ln.Close()
		cancel()
		return nil, err
	}
	listener := &anyTLSListener{Listener: ln, client: client, cancel: cancel}
	pass := rand.Text()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go listener.handle(ctx, conn, pass)
		}
	}()
	return &Instance{listener, "socks5h://local:" + pass + "@" + ln.Addr().String()}, nil
}

func (l *anyTLSListener) Close() error {
	l.cancel()
	l.Listener.Close()
	return l.client.Close()
}

func (l *anyTLSListener) handle(ctx context.Context, conn net.Conn, pass string) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	reader := bufio.NewReader(conn)
	auth, err := socks5.ReadAuthRequest(reader)
	if err != nil || !slices.Contains(auth.Methods, socks5.AuthTypeUsernamePassword) {
		return
	}
	if socks5.WriteAuthResponse(conn, socks5.AuthResponse{Method: socks5.AuthTypeUsernamePassword}) != nil {
		return
	}
	credentials, err := socks5.ReadUsernamePasswordAuthRequest(reader)
	if err != nil {
		return
	}
	if credentials.Username != "local" || credentials.Password != pass {
		_ = socks5.WriteUsernamePasswordAuthResponse(conn, socks5.UsernamePasswordAuthResponse{Status: socks5.UsernamePasswordStatusFailure})
		return
	}
	if socks5.WriteUsernamePasswordAuthResponse(conn, socks5.UsernamePasswordAuthResponse{Status: socks5.UsernamePasswordStatusSuccess}) != nil {
		return
	}
	req, err := socks5.ReadRequest(reader)
	if err != nil || req.Command != socks5.CommandConnect {
		return
	}
	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	remote, err := l.client.CreateProxy(dialCtx, req.Destination)
	cancel()
	if err != nil {
		_ = socks5.WriteResponse(conn, socks5.Response{ReplyCode: socks5.ReplyCodeFailure})
		return
	}
	defer remote.Close()
	if socks5.WriteResponse(conn, socks5.Response{ReplyCode: socks5.ReplyCodeSuccess}) != nil {
		return
	}
	conn.SetDeadline(time.Time{})
	go func() {
		_, _ = io.Copy(remote, reader)
		remote.Close()
	}()
	_, _ = io.Copy(conn, remote)
}
