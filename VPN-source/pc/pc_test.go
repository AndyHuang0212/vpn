package main

import (
	"encoding/base64"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"
)

var key = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

func sample() string {
	return "\ufeff# VPN = Tokyo\r\n[Interface]\r\nPrivateKey = " + key + "\r\nAddress = 10.77.0.5/32, fd12::5/128\r\nDNS = 1.1.1.1, 1.0.0.1\r\nMTU = 1380\r\n\r\n[Peer]\r\nPublicKey = " + key +
		"\r\nPresharedKey = " + key + "\r\nAllowedIPs = 0.0.0.0/0, ::/0\r\nEndpoint = vpn.example.com:51820 # x\r\nPersistentKeepalive = 25\r\n"
}

func TestParseConf(t *testing.T) {
	p, err := parseConf(sample())
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Tokyo" || p.Host != "vpn.example.com" || p.Port != 51820 || p.apiHost() != "10.77.0.1:8778" || p.addr(false).String() != "fd12::5" || len(p.DNS) != 2 {
		t.Errorf("%+v", p)
	}
	for name, bad := range map[string]string{
		"空白": "", "網頁": "<html>", "沒有私密金鑰": strings.Replace(sample(), "PrivateKey", "X", 1),
		"金鑰不對": strings.Replace(sample(), key, "abc", 1), "兩個 Peer": sample() + "[Peer]\nPublicKey = " + key,
		"連接埠": strings.Replace(sample(), "51820", "99999", 1), "只有 IPv6": strings.Replace(sample(), "10.77.0.5/32, ", "", 1),
	} {
		if _, err := parseConf(bad); err == nil {
			t.Errorf("%s 應該被拒絕", name)
		}
	}
}

func TestToken(t *testing.T) { // 和伺服器 apiToken 的結果要一樣
	p := &Profile{PSK: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}
	if got := p.apiToken(); got != "cwUMlyb1tXtwPb3YkEiR8_zAZuGBUSyAymE8b6IkQDw" {
		t.Errorf("token = %s", got)
	}
}

func TestUAPI(t *testing.T) {
	p, _ := parseConf(sample())
	u := p.uapi(netip.MustParseAddr("203.0.113.10"), []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")})
	if !strings.Contains(u, "endpoint=203.0.113.10:51820\n") || !strings.Contains(u, "allowed_ip=0.0.0.0/0\n") {
		t.Error(u)
	}
}

func TestFilterDNS(t *testing.T) {
	p, _ := parseConf(sample())
	var s Settings
	if got := s.dns(p); len(got) != 2 || got[0].String() != "1.1.1.1" {
		t.Error("不阻擋時要用設定檔的 DNS：", got)
	}
	if err := json.Unmarshal([]byte(`{"filter":"ads","dns":["94.140.14.14"]}`), &s); err != nil || s.check() != nil {
		t.Fatal(err)
	}
	if got := s.dns(p); len(got) != 1 || got[0].String() != "94.140.14.14" {
		t.Error("阻擋時要改用過濾的 DNS：", got)
	}
	s.DNS = []netip.Addr{{}}
	if s.check() == nil {
		t.Error("壞的 DNS 要拒絕")
	}
}

func TestServiceState(t *testing.T) {
	s := &Service{dir: t.TempDir(), cfg: defaultConfig()}
	call := func(m string, a any) (any, error) { b, _ := json.Marshal(a); return s.handle(m, b) }
	if _, err := call("connect", nil); err == nil {
		t.Error("沒有設定不能連線")
	}
	if _, err := call("import", map[string]string{"text": sample()}); err != nil {
		t.Fatal(err)
	}
	if _, err := call("saveSettings", map[string]any{"routes": []string{"bad"}}); err == nil {
		t.Error("壞的網段要拒絕")
	}
	if _, err := call("saveSettings", map[string]any{"routes": []string{"0.0.0.0/0"}, "killSwitch": true}); err != nil {
		t.Error(err)
	}
	v, _ := call("state", nil)
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), key) || !strings.Contains(string(b), `"status":"off"`) {
		t.Error("狀態不能有金鑰：", string(b))
	}
	if c, err := loadConfig(s.dir); err != nil || c.Profile.Name != "Tokyo" || !c.Settings.KillSwitch {
		t.Error(c, err)
	}
	if _, err := call("api", map[string]string{"method": "GET", "path": "/api/me"}); err == nil {
		t.Error("沒連線不能用管理 API")
	}
	if !sameBoot(bootTime()) || sameBoot(time.Now().Add(-9000*time.Hour)) {
		t.Error("sameBoot")
	}
}
