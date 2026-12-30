package xray

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"encoding/json"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/infra/conf"
	_ "github.com/xtls/xray-core/proxy/freedom"
	_ "github.com/xtls/xray-core/proxy/vless/inbound"
)

const id = "4ebc6817-0eb3-423c-b30a-d69e50a700aa"

func TestLinks(t *testing.T) {
	vm := base64.StdEncoding.EncodeToString([]byte(`{"v":"2","ps":"US","add":"example.com","id":"` + id + `","port":"443","aid":"0","net":"ws","tls":"tls"}`))
	for _, link := range []string{
		"vmess://" + vm,
		"vless://" + id + "@example.com:443?type=grpc&security=tls",
		"vless://" + id + "@example.com:443?type=tcp&security=reality&pbk=63PJCUpKa7xrb3hRx56mTEQ1fFp6Rnt2PaKUSvE9qDY&sni=example.com&flow=xtls-rprx-vision",
		"trojan://abc@example.com:443?type=ws&path=%2Ftest#Test",
		"ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:pass")) + "@example.com:8888#SS",
	} {
		node, err := Parse(link)
		if err != nil {
			t.Errorf("%s: %v", link, err)
			continue
		}
		if _, err = node.config(1234, "abc"); err != nil {
			t.Error(err)
		}
	}
	for _, s := range []string{"vless://bad@a:1", "vmess://bad", "ss://invalid", "trojan://password@a:0", "https://example.com", "trojan://abc@example.com:443?type=unsupported"} {
		if _, err := Parse(s); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}

func TestVLESSLoopback(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer target.Close()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	server := fmt.Sprintf(`{"log":{"loglevel":"none"},"inbounds":[{"listen":"127.0.0.1","port":%d,"protocol":"vless","settings":{"clients":[{"id":"%s"}],"decryption":"none"}}],"outbounds":[{"protocol":"freedom"}]}`, port, id)
	var c conf.Config
	if err = json.Unmarshal([]byte(server), &c); err != nil {
		t.Fatal(err)
	}
	config, err := c.Build()
	if err != nil {
		t.Fatal(err)
	}
	remote, err := core.New(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = remote.Start(); err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	node, err := Parse(fmt.Sprintf("vless://%s@127.0.0.1:%d#local", id, port))
	if err != nil {
		t.Fatal(err)
	}
	local, err := node.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	proxy, err := url.Parse(local.URL)
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
	client := http.Client{Transport: tr, Timeout: 3 * time.Second}
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatal(resp.StatusCode)
	}
	proxy.User = nil
	if resp, err = client.Get(target.URL); err == nil {
		resp.Body.Close()
		t.Fatal("unauthenticated SOCKS connection succeeded")
	}
}
