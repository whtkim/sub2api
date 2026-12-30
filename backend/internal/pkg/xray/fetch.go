package xray

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && ip.Zone() == "" &&
		!netip.MustParsePrefix("100.64.0.0/10").Contains(ip) &&
		!netip.MustParsePrefix("198.18.0.0/15").Contains(ip) &&
		!netip.MustParsePrefix("64:ff9b::/96").Contains(ip)
}

func resolve(ctx context.Context, host string) (string, error) {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err == nil {
		for _, ip := range ips {
			if publicAddress(ip) {
				return ip.String(), nil
			}
		}
	}
	return "", errors.New("no public address")
}

// Pin the address while preserving the original TLS and HTTP hostnames.
func (n Node) Pin(ctx context.Context) error {
	ip, err := resolve(ctx, n.Host)
	if err != nil {
		return err
	}
	if n.anyTLS != nil {
		n.anyTLS.address = ip
		return nil
	}
	settings := n.outbound["settings"].(object)
	key := "servers"
	if n.Protocol == "vless" || n.Protocol == "vmess" {
		key = "vnext"
	}
	settings[key].([]object)[0]["address"] = ip
	return nil
}

const MaxBytes = 2 << 20

func Fetch(ctx context.Context, raw string) (string, error) {
	invalid := errors.New("cannot fetch public HTTPS subscription")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(raw) > 8192 {
		return "", invalid
	}
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ip, err := resolve(ctx, host)
		if err != nil {
			return nil, err
		}
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(ip, port))
	}}
	client := http.Client{Transport: tr, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", invalid
	}
	req.Header.Set("User-Agent", "Sub2API-Xray/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", invalid
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", invalid
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	if err != nil || len(data) > MaxBytes {
		return "", invalid
	}
	return string(data), nil
}
