package xray

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/xtls/xray-core/infra/conf"
)

type object = map[string]any

type Node struct {
	Name, Protocol, Host string
	Port                 int
	outbound             object
	anyTLS               *anyTLSConfig
}

var errInvalid = errors.New("invalid or unsupported Xray link")

func decode(s string) (string, error) {
	s = strings.NewReplacer("-", "+", "_", "/", "\r", "", "\n", "").Replace(s)
	b, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
	return string(b), err
}

func Lines(raw string) ([]string, error) {
	raw = strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if !strings.Contains(raw, "://") {
		var err error
		raw, err = decode(raw)
		if err != nil {
			return nil, errInvalid
		}
	}
	var lines []string
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(lines) >= 500 {
			return nil, errors.New("maximum 500 nodes per import")
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return nil, errInvalid
	}
	return lines, nil
}

func vmessURL(body string) (*url.URL, error) {
	raw, err := decode(body)
	if err != nil {
		return nil, errInvalid
	}
	var v struct {
		Add, ID, PS, Net, Host, Path, TLS, SNI, ALPN, FP, Scy, Type string
		Port, Aid                                                   json.Number
	}
	if json.Unmarshal([]byte(raw), &v) != nil || (v.Aid != "" && v.Aid != "0") || (v.Type != "" && v.Type != "none" && v.Net == "tcp") {
		return nil, errInvalid
	}
	q := url.Values{"type": {v.Net}, "host": {v.Host}, "path": {v.Path}, "security": {v.TLS}, "sni": {v.SNI}, "alpn": {v.ALPN}, "fp": {v.FP}, "scy": {v.Scy}, "serviceName": {v.Path}}
	return &url.URL{Scheme: "vmess", User: url.User(v.ID), Host: net.JoinHostPort(v.Add, v.Port.String()), Fragment: v.PS, RawQuery: q.Encode()}, nil
}

func parseURL(link string) (*url.URL, error) {
	if body, ok := strings.CutPrefix(link, "vmess://"); ok {
		return vmessURL(body)
	}
	if body, ok := strings.CutPrefix(link, "ss://"); ok {
		encoded, fragment, _ := strings.Cut(body, "#")
		if !strings.Contains(encoded, "@") {
			raw, err := decode(encoded)
			if err != nil {
				return nil, errInvalid
			}
			i := strings.LastIndexByte(raw, '@')
			if i <= 0 {
				return nil, errInvalid
			}
			link = "ss://" + base64.RawURLEncoding.EncodeToString([]byte(raw[:i])) + raw[i:] + "#" + fragment
		}
	}
	return url.Parse(link)
}

var ErrUnverifiedTLS = errors.New("unverified AnyTLS requires opt-in")
var ErrUnsupported = errors.New("unsupported node protocol")

func Parse(link string) (Node, error) { return ParseWithOptions(link, false) }

func ParseWithOptions(link string, allowUnverified bool) (node Node, err error) {
	// Some core config builders panic on malformed input. Never expose raw credentials in errors.
	defer func() {
		if recover() != nil {
			node = Node{}
			err = errInvalid
		}
	}()
	if len(link) > 16384 || !utf8.ValidString(link) {
		return Node{}, errInvalid
	}
	u, e := parseURL(link)
	if e == nil && u.Scheme != "" {
		switch u.Scheme {
		case "anytls", "vless", "vmess", "ss", "trojan":
		default:
			return Node{}, ErrUnsupported
		}
	}
	if e != nil || u.User == nil || u.User.Username() == "" || u.Hostname() == "" || len(u.Hostname()) > 255 || strings.ContainsAny(u.Hostname(), " /\\%\t\r\n") {
		return Node{}, errInvalid
	}
	port, e := strconv.Atoi(u.Port())
	if e != nil || port < 1 || port > 65535 {
		return Node{}, errInvalid
	}
	q, e := url.ParseQuery(u.RawQuery)
	if e != nil || q.Get("plugin") != "" {
		return Node{}, errInvalid
	}
	unverified := false
	for _, key := range []string{"allowInsecure", "insecure", "skip-cert-verify"} {
		for _, value := range q[key] {
			switch strings.ToLower(value) {
			case "1", "true":
				unverified = true
			case "0", "false", "":
			default:
				return Node{}, errInvalid
			}
		}
	}
	if unverified && u.Scheme != "anytls" {
		return Node{}, errInvalid
	}
	name := strings.TrimSpace(u.Fragment)
	if name == "" {
		name = u.Scheme + " " + u.Host
	}
	if len(name) > 100 || strings.IndexFunc(name, unicode.IsControl) >= 0 || !utf8.ValidString(name) {
		return Node{}, errInvalid
	}
	server := object{"address": u.Hostname(), "port": port}
	protocol := u.Scheme
	settings := object{"servers": []object{server}}
	user := u.User.Username()
	password, hasPassword := u.User.Password()
	if hasPassword && protocol != "ss" {
		return Node{}, errInvalid
	}
	switch protocol {
	case "anytls":
		if unverified && !allowUnverified {
			return Node{}, ErrUnverifiedTLS
		}
		if first(q.Get("security"), "tls") != "tls" || first(q.Get("type"), "tcp") != "tcp" {
			return Node{}, errInvalid
		}
		cfg := &anyTLSConfig{address: u.Hostname(), password: user, serverName: first(q.Get("sni"), q.Get("serverName"), u.Hostname()), unverified: unverified}
		if alpn := q.Get("alpn"); alpn != "" {
			cfg.alpn = strings.Split(alpn, ",")
		}
		return Node{Name: name, Protocol: protocol, Host: u.Hostname(), Port: port, anyTLS: cfg}, nil
	case "vless", "vmess":
		if _, e := uuid.Parse(user); e != nil {
			return Node{}, errInvalid
		}
		account := object{"id": user}
		if protocol == "vless" {
			account["encryption"] = first(q.Get("encryption"), "none")
			account["flow"] = q.Get("flow")
		} else {
			account["security"] = first(q.Get("scy"), "auto")
		}
		server["users"] = []object{account}
		settings = object{"vnext": []object{server}}
	case "trojan":
		server["password"] = user
		if q.Get("security") == "" {
			q.Set("security", "tls")
		}
	case "ss":
		protocol = "shadowsocks"
		if !hasPassword {
			plain, e := decode(user)
			if e != nil {
				return Node{}, errInvalid
			}
			user, password, _ = strings.Cut(plain, ":")
		}
		if password == "" || user == "" {
			return Node{}, errInvalid
		}
		server["method"], server["password"] = user, password
	default:
		return Node{}, errInvalid
	}
	stream, e := transport(q, u.Hostname())
	if e != nil {
		return Node{}, errInvalid
	}
	out := object{"protocol": protocol, "settings": settings, "streamSettings": stream}
	b, e := json.Marshal(out)
	var cfg conf.OutboundDetourConfig
	if e != nil || json.Unmarshal(b, &cfg) != nil {
		return Node{}, errInvalid
	}
	if _, e = cfg.Build(); e != nil {
		return Node{}, errInvalid
	}
	return Node{Name: name, Protocol: u.Scheme, Host: u.Hostname(), Port: port, outbound: out}, nil
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func transport(q url.Values, host string) (object, error) {
	network := first(q.Get("type"), "tcp")
	security := first(q.Get("security"), "none")
	s := object{"network": network, "security": security}
	switch network {
	case "tcp", "raw":
		if h := q.Get("headerType"); h != "" && h != "none" {
			return nil, errInvalid
		}
	case "ws", "httpupgrade", "xhttp":
		opt := object{"host": first(q.Get("host"), host), "path": first(q.Get("path"), "/")}
		if network == "xhttp" {
			opt["mode"] = first(q.Get("mode"), "auto")
		}
		s[network+"Settings"] = opt
	case "grpc":
		s["grpcSettings"] = object{"serviceName": q.Get("serviceName"), "authority": q.Get("authority"), "multiMode": q.Get("mode") == "multi"}
	default:
		return nil, errInvalid
	}
	switch security {
	case "none":
	case "tls":
		tls := object{"serverName": first(q.Get("sni"), q.Get("host"), host), "fingerprint": q.Get("fp")}
		if v := q.Get("alpn"); v != "" {
			tls["alpn"] = strings.Split(v, ",")
		}
		s["tlsSettings"] = tls
	case "reality":
		if q.Get("pbk") == "" || q.Get("sni") == "" {
			return nil, errInvalid
		}
		s["realitySettings"] = object{"serverName": q.Get("sni"), "publicKey": q.Get("pbk"), "shortId": q.Get("sid"), "fingerprint": first(q.Get("fp"), "chrome"), "spiderX": q.Get("spx")}
	default:
		return nil, errInvalid
	}
	return s, nil
}

func (n Node) Key() string {
	return fmt.Sprintf("%s/%s", n.Protocol, n.Name)
}
