package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// Profile 是匯入的 WireGuard 設定（只留用得到的欄位）
type Profile struct {
	Name       string       `json:"name"`
	PrivateKey string       `json:"privateKey"`
	Address    []netip.Addr `json:"address"`
	DNS        []netip.Addr `json:"dns"`
	MTU        int          `json:"mtu"`
	PublicKey  string       `json:"publicKey"`
	PSK        string       `json:"psk"`
	Host       string       `json:"host"`
	Port       int          `json:"port"`
}

func validKey(v string) bool {
	b, err := base64.StdEncoding.DecodeString(v)
	return err == nil && len(b) == 32
}

func hexKey(v string) string {
	b, _ := base64.StdEncoding.DecodeString(v)
	return hex.EncodeToString(b)
}

func parseConf(text string) (*Profile, error) {
	p := &Profile{Name: "VPN", MTU: 1380}
	section, peers := "", 0
	for _, l := range strings.Split(strings.TrimPrefix(text, "\ufeff"), "\n") {
		l = strings.TrimSpace(l)
		if rest, ok := strings.CutPrefix(l, "# VPN ="); ok {
			if n := []rune(strings.TrimSpace(rest)); len(n) > 0 && len(n) <= 40 {
				p.Name = string(n)
			}
			continue
		}
		l, _, _ = strings.Cut(l, "#")
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, "[") {
			section = strings.ToLower(l)
			if section == "[peer]" {
				peers++
			}
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			return nil, errors.New("這不是 WireGuard 設定檔")
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		var err error
		switch section + k {
		case "[interface]privatekey":
			p.PrivateKey = v
		case "[interface]address":
			for _, a := range strings.Split(v, ",") {
				a, _, _ = strings.Cut(strings.TrimSpace(a), "/")
				ip, e := netip.ParseAddr(a)
				if e != nil {
					return nil, fmt.Errorf("Address 格式不對：%s", a)
				}
				p.Address = append(p.Address, ip)
			}
		case "[interface]dns":
			for _, a := range strings.Split(v, ",") {
				if ip, e := netip.ParseAddr(strings.TrimSpace(a)); e == nil {
					p.DNS = append(p.DNS, ip)
				}
			}
		case "[interface]mtu":
			if p.MTU, err = strconv.Atoi(v); err != nil || p.MTU < 1280 || p.MTU > 1500 {
				return nil, errors.New("MTU 要在 1280～1500")
			}
		case "[peer]publickey":
			p.PublicKey = v
		case "[peer]presharedkey":
			p.PSK = v
		case "[peer]endpoint":
			h, port, e := net.SplitHostPort(v)
			if e != nil {
				return nil, errors.New("Endpoint 格式不對")
			}
			p.Host = h
			if p.Port, err = strconv.Atoi(port); err != nil || p.Port < 1 || p.Port > 65535 {
				return nil, errors.New("Endpoint 的連接埠不對")
			}
		}
	}
	if peers != 1 || !validKey(p.PrivateKey) || !validKey(p.PublicKey) || (p.PSK != "" && !validKey(p.PSK)) || p.Host == "" || !p.addr(true).IsValid() {
		return nil, errors.New("設定不完整，請重新複製整份設定檔")
	}
	return p, nil
}

func (p *Profile) addr(v4 bool) netip.Addr {
	for _, a := range p.Address {
		if a.Is4() == v4 {
			return a
		}
	}
	return netip.Addr{}
}

// apiHost 是伺服器在 VPN 裡的位址（同網段的 .1）
func (p *Profile) apiHost() string {
	b := p.addr(true).As4()
	b[3] = 1
	return netip.AddrPortFrom(netip.AddrFrom4(b), 8778).String()
}

// apiToken 和伺服器 state.go 的算法相同
func (p *Profile) apiToken() string {
	raw, _ := base64.StdEncoding.DecodeString(p.PSK)
	m := hmac.New(sha256.New, raw)
	m.Write([]byte("vpn-api-v1"))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// uapi 是 wireguard-go 的設定格式
func (p *Profile) uapi(endpoint netip.Addr, routes []netip.Prefix) string {
	var b strings.Builder
	fmt.Fprintf(&b, "private_key=%s\nreplace_peers=true\npublic_key=%s\n", hexKey(p.PrivateKey), hexKey(p.PublicKey))
	if p.PSK != "" {
		fmt.Fprintf(&b, "preshared_key=%s\n", hexKey(p.PSK))
	}
	fmt.Fprintf(&b, "endpoint=%s\npersistent_keepalive_interval=25\nreplace_allowed_ips=true\n", netip.AddrPortFrom(endpoint, uint16(p.Port)))
	for _, r := range routes {
		fmt.Fprintf(&b, "allowed_ip=%s\n", r)
	}
	return b.String()
}

// Settings 的 routes、excluded 由介面算好（ui/index.html 的 buildRoutes）
type Settings struct {
	LAN         bool           `json:"lan"`
	Bypass      []string       `json:"bypass"`
	Apps        []string       `json:"apps"` // 只有 Android 用
	AutoConnect bool           `json:"autoConnect"`
	KillSwitch  bool           `json:"killSwitch"`
	Filter      string         `json:"filter"`        // 阻擋內容的選項，只給介面顯示
	DNS         []netip.Addr   `json:"dns,omitempty"` // 阻擋內容用的 DNS；空的代表用設定檔裡的
	Routes      []netip.Prefix `json:"routes,omitempty"`
	Excluded    []netip.Prefix `json:"excluded,omitempty"`
}

// dns 是連線時要用的 DNS
func (s *Settings) dns(p *Profile) []netip.Addr {
	if len(s.DNS) > 0 {
		return s.DNS
	}
	return p.DNS
}

func (s *Settings) check() error {
	if len(s.Routes) > 4000 || len(s.Excluded) > 500 {
		return errors.New("不走 VPN 的 IP 太多了")
	}
	for _, d := range s.DNS {
		if !d.IsValid() {
			return errors.New("DNS 格式不對")
		}
	}
	for _, l := range [][]netip.Prefix{s.Routes, s.Excluded} {
		for i, p := range l {
			if !p.IsValid() {
				return errors.New("網段格式不對")
			}
			l[i] = p.Masked()
		}
	}
	return nil
}
