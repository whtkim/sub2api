package xray

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	anytls "github.com/anytls/sing-anytls"
	"github.com/anytls/sing-anytls/padding"
	"github.com/sagernet/sing/common/logger"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/stretchr/testify/require"
)

type testAnyTLSHandler struct{}

func (testAnyTLSHandler) NewConnectionEx(_ context.Context, conn net.Conn, _, dest M.Socksaddr, _ N.CloseHandlerFunc) {
	defer conn.Close()
	req, err := http.ReadRequest(bufio.NewReader(conn))
	if err == nil && req.Host == "example.invalid" && dest.String() == "example.invalid:80" {
		io.WriteString(conn, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
	}
}

func TestAnyTLSLoopback(t *testing.T) {
	server, err := anytls.NewService(anytls.ServiceConfig{
		Users: []anytls.User{{Name: "test", Password: "test@pass"}}, Handler: testAnyTLSHandler{}, Logger: logger.NOP(), PaddingScheme: padding.DefaultPaddingScheme,
	})
	require.NoError(t, err)
	temp := httptest.NewTLSServer(nil)
	cfg := temp.TLS.Clone()
	temp.Close()
	ln, err := tls.Listen("tcp4", "127.0.0.1:0", cfg)
	require.NoError(t, err)
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _ = server.NewConnection(ctx, c, M.Socksaddr{}, nil) }()
		}
	}()
	link := "anytls://test%40pass@" + ln.Addr().String() + "?insecure=1&security=tls&sni=example.invalid#US%201"
	lines, err := Lines(base64.StdEncoding.EncodeToString([]byte(link)))
	require.NoError(t, err)
	require.Equal(t, []string{link}, lines)
	_, err = Parse(lines[0])
	require.ErrorIs(t, err, ErrUnverifiedTLS)
	node, err := ParseWithOptions(lines[0], true)
	require.NoError(t, err)
	require.Equal(t, "US 1", node.Name)
	require.Equal(t, "example.invalid", node.anyTLS.serverName)
	local, err := node.Start()
	require.NoError(t, err)
	defer local.Close()
	proxy, err := url.Parse(local.URL)
	require.NoError(t, err)
	client := http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}, Timeout: 4 * time.Second}
	res, err := client.Get("http://example.invalid/")
	require.NoError(t, err)
	res.Body.Close()
	require.Equal(t, 204, res.StatusCode)
	proxy.User = nil
	_, err = client.Get("http://example.invalid/")
	require.Error(t, err)
}

func TestAnyTLSVerifiedDefault(t *testing.T) {
	node, err := Parse("anytls://pass@1.1.1.1:443?sni=example.com&alpn=h2,http%2F1.1")
	require.NoError(t, err)
	require.NoError(t, node.Pin(context.Background()))
	require.False(t, node.anyTLS.unverified)
	require.Equal(t, "example.com", node.anyTLS.serverName)
	require.Equal(t, []string{"h2", "http/1.1"}, node.anyTLS.alpn)
}
