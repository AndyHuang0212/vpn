package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testState(t *testing.T) (Store, *State, *Device, *Device) {
	t.Helper()
	priv, pub, err := newKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	s := &State{PrivateKey: priv, PublicKey: pub, Host: "203.0.113.10", Port: 51820, Subnet: "10.77.0.0/24",
		Subnet6: "fd12:3456:789a::/64", DNS: []string{"1.1.1.1"}, MTU: 1380, Location: "Tokyo"}
	admin, _, err := s.add("pc", true)
	if err != nil {
		t.Fatal(err)
	}
	user, _, err := s.add("手機", false)
	if err != nil {
		t.Fatal(err)
	}
	st := Store{t.TempDir()}
	if err := st.save(s); err != nil {
		t.Fatal(err)
	}
	return st, s, admin, user
}

func TestConf(t *testing.T) {
	_, s, admin, user := testState(t)
	c := s.clientConf(user, "PRIV")
	for _, want := range []string{"# VPN = Tokyo", "Address = 10.77.0.3/32, fd12:3456:789a::3/128", "Endpoint = 203.0.113.10:51820", "MTU = 1380"} {
		if !strings.Contains(c, want) {
			t.Errorf("設定檔沒有 %q：\n%s", want, c)
		}
	}
	user.Enabled = false
	sc := s.serverConf()
	if !strings.Contains(sc, admin.PublicKey) || strings.Contains(sc, user.PublicKey) {
		t.Error("停用的裝置不能出現在伺服器設定裡")
	}
	if confFile(admin) != "pc.conf" || confFile(user) != "vpn-3.conf" {
		t.Error("檔名不對")
	}
}

func TestNames(t *testing.T) {
	_, s, _, _ := testState(t)
	for _, bad := range []string{"", "a b", "PC", "-x", "a;b", "a/b", "a\nb", strings.Repeat("x", 33)} {
		if _, _, err := s.add(bad, false); err == nil {
			t.Errorf("%q 應該被拒絕", bad)
		}
	}
	for i := len(s.Devices); i < 253; i++ {
		if _, _, err := s.add("d"+strings.Repeat("0", i%20)+string(rune('a'+i%26))+strings.Repeat("z", i/26), false); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, _, err := s.add("too-many", false); err == nil {
		t.Error("超過 253 台應該被拒絕")
	}
}

func TestHostDNSSubnet(t *testing.T) {
	for h, want := range map[string]bool{"203.0.113.10": true, "vpn.example.com": true, "bad": false, "a b.com": false, "::1": false, "x.com;id": false} {
		if validHost(h) != want {
			t.Errorf("validHost(%q) != %v", h, want)
		}
	}
	if _, err := parseDNS("1.1.1.1, 8.8.8.8"); err != nil {
		t.Error(err)
	}
	if _, err := parseDNS("dns.google"); err == nil {
		t.Error("DNS 不能是網域")
	}
	if got := freeSubnet("default via 10.0.0.1 dev e\n10.77.0.0/16 dev e\n10.0.0.0/24 dev e"); got != "10.78.0.0/24" {
		t.Error(got)
	}
}

func TestDump(t *testing.T) {
	m := parseDump("priv\tpub\t51820\toff\nKEY\tPSK\t198.51.100.1:5000\t10.77.0.2/32\t1700000000\t100\t200\t25\nK2\tPSK\t(none)\t10.77.0.3/32\t0\t0\t0\toff\n")
	if len(m) != 2 || m["KEY"].Rx != 100 || m["KEY"].Tx != 200 || m["KEY"].online() || m["K2"].Endpoint != "" {
		t.Errorf("%+v", m)
	}
}

func TestAPI(t *testing.T) {
	st, _, admin, user := testState(t)
	applied, applyErr := 0, error(nil)
	a := &API{st: st, apply: func(*State) error { applied++; return applyErr },
		stats: func() (map[string]peerStat, error) {
			return map[string]peerStat{user.PublicKey: {Handshake: time.Now().Unix(), Rx: 5, Tx: 9}}, nil
		}}
	h := a.handler()
	call := func(d *Device, method, path, body string, mod func(*http.Request)) (int, string) {
		r := httptest.NewRequest(method, "http://10.77.0.1:8778"+path, strings.NewReader(body))
		r.RemoteAddr = "10.77.0." + map[int]string{2: "2", 3: "3"}[d.ID] + ":5555"
		r.Header.Set("Authorization", "Bearer "+apiToken(d.PSK))
		if mod != nil {
			mod(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	expect := func(name string, want int, d *Device, method, path, body string, mod func(*http.Request)) string {
		t.Helper()
		code, out := call(d, method, path, body, mod)
		if code != want {
			t.Errorf("%s：%d，應該是 %d：%s", name, code, want, out)
		}
		return out
	}
	expect("自己的資料", 200, user, "GET", "/api/me", "", nil)
	expect("一般裝置不能看清單", 403, user, "GET", "/api/devices", "", nil)
	expect("一般裝置不能新增", 403, user, "POST", "/api/devices", `{"name":"x"}`, nil)
	expect("沒有 token", 403, admin, "GET", "/api/me", "", func(r *http.Request) { r.Header.Del("Authorization") })
	expect("別台的 token", 403, admin, "GET", "/api/me", "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+apiToken(user.PSK)) })
	expect("冒用別台的 IP", 403, admin, "GET", "/api/me", "", func(r *http.Request) { r.RemoteAddr = "10.77.0.3:1" })
	expect("DNS rebinding", 403, admin, "GET", "/api/me", "", func(r *http.Request) { r.Host = "evil.example.com:8778" })
	expect("跨站請求", 403, admin, "GET", "/api/me", "", func(r *http.Request) { r.Header.Set("Origin", "http://evil.example.com") })

	var list []deviceView
	if err := json.Unmarshal([]byte(expect("清單", 200, admin, "GET", "/api/devices", "", nil)), &list); err != nil || len(list) != 2 {
		t.Fatal(err, list)
	}
	if !list[0].Self || !list[1].Online || list[1].Download != 9 || list[1].Upload != 5 {
		t.Errorf("%+v", list)
	}
	out := expect("清單不能有金鑰", 200, admin, "GET", "/api/devices", "", nil)
	if strings.Contains(out, user.PSK) || strings.Contains(out, user.PublicKey) {
		t.Error("清單洩漏金鑰")
	}

	var c confView
	if err := json.Unmarshal([]byte(expect("新增", 200, admin, "POST", "/api/devices", `{"name":"平板"}`, nil)), &c); err != nil {
		t.Fatal(err)
	}
	if c.Device.ID != 4 || !strings.Contains(c.Conf, "PrivateKey") || len(c.QR) < 100 {
		t.Errorf("%+v", c.Device)
	}
	expect("同名", 400, admin, "POST", "/api/devices", `{"name":"平板"}`, nil)
	expect("停用", 200, admin, "POST", "/api/devices/3/enabled", "false", nil)
	expect("停用後不能用", 403, user, "GET", "/api/me", "", nil)
	expect("啟用", 200, admin, "POST", "/api/devices/3/enabled", "true", nil)
	expect("改名", 200, admin, "POST", "/api/devices/3/name", `"phone"`, nil)
	expect("壞名稱", 400, admin, "POST", "/api/devices/3/name", `"a b"`, nil)
	expect("重新產生", 200, admin, "POST", "/api/devices/3/rekey", "", nil)
	expect("舊 token 失效", 403, user, "GET", "/api/me", "", nil)
	expect("不能刪自己", 400, admin, "DELETE", "/api/devices/2", "", nil)
	expect("不能停用自己", 400, admin, "POST", "/api/devices/2/enabled", "false", nil)
	expect("自己可以改名", 200, admin, "POST", "/api/devices/2/name", `"my-pc"`, nil)
	expect("刪除", 200, admin, "DELETE", "/api/devices/4", "", nil)
	expect("刪除不存在的", 404, admin, "DELETE", "/api/devices/4", "", nil)
	if applied != 7 {
		t.Errorf("套用了 %d 次", applied)
	}

	applyErr = errors.New("wg 失敗")
	expect("套用失敗", 400, admin, "DELETE", "/api/devices/3", "", nil)
	if s, _ := st.load(); s.byID(3) == nil {
		t.Error("套用失敗要換回原本的設定")
	}
}
