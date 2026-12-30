package xray

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"

	_ "github.com/xtls/xray-core/app/log"
	_ "github.com/xtls/xray-core/app/proxyman/inbound"
	_ "github.com/xtls/xray-core/app/proxyman/outbound"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/infra/conf"
	_ "github.com/xtls/xray-core/proxy/shadowsocks"
	_ "github.com/xtls/xray-core/proxy/socks"
	_ "github.com/xtls/xray-core/proxy/trojan"
	_ "github.com/xtls/xray-core/proxy/vless/outbound"
	_ "github.com/xtls/xray-core/proxy/vmess/outbound"
	_ "github.com/xtls/xray-core/transport/internet/grpc"
	_ "github.com/xtls/xray-core/transport/internet/httpupgrade"
	_ "github.com/xtls/xray-core/transport/internet/reality"
	_ "github.com/xtls/xray-core/transport/internet/splithttp"
	_ "github.com/xtls/xray-core/transport/internet/tcp"
	_ "github.com/xtls/xray-core/transport/internet/websocket"
)

type Instance struct {
	io.Closer
	URL string
}

// Xray owns the listener. Retry if the ephemeral port is taken between selection and bind.
func (n Node) Start() (*Instance, error) {
	if n.anyTLS != nil {
		return n.startAnyTLS()
	}
	for range 3 {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		port := ln.Addr().(*net.TCPAddr).Port
		pass := rand.Text()
		cfg, err := n.config(port, pass)
		ln.Close()
		if err != nil {
			return nil, err
		}
		instance, err := core.New(cfg)
		if err != nil {
			return nil, err
		}
		if err = instance.Start(); err != nil {
			instance.Close()
			continue
		}
		return &Instance{instance, "socks5h://local:" + pass + "@127.0.0.1:" + strconv.Itoa(port)}, nil
	}
	return nil, errors.New("Xray listener unavailable")
}

func (n Node) config(port int, pass string) (*core.Config, error) {
	data, err := json.Marshal(object{
		"log": object{"loglevel": "none"},
		"inbounds": []object{{"listen": "127.0.0.1", "port": port, "protocol": "socks", "settings": object{
			"auth": "password", "accounts": []object{{"user": "local", "pass": pass}},
		}}},
		"outbounds": []object{n.outbound},
	})
	if err != nil {
		return nil, err
	}
	var cfg conf.Config
	if err = json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return cfg.Build()
}
