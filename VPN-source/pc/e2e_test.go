package main

import (
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

// 實機測試：要先安裝背景服務，並設定 VPN_E2E_CONF = 一份「管理員」裝置的設定檔。
// 只有 VPN 內部網段走通道，斷線保護只擋 9.9.9.9，測試時不影響一般上網（系統的 DNS 會停幾秒）。
func TestE2E(t *testing.T) {
	path := os.Getenv("VPN_E2E_CONF")
	if path == "" {
		t.Skip("沒有設定 VPN_E2E_CONF")
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	must := func(m string, a any) json.RawMessage {
		t.Helper()
		b, err := call(m, a)
		if err != nil {
			t.Fatalf("%s：%v", m, err)
		}
		return b
	}
	dial := func(network, addr string) error {
		c, err := net.DialTimeout(network, addr, 3*time.Second)
		if err == nil {
			c.Close()
		}
		return err
	}
	dnsWorks := func() bool { // 直接問 8.8.8.8，不經過 VPN
		c, err := net.Dial("udp", "8.8.8.8:53")
		if err != nil {
			return false
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := c.Write([]byte("\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x07example\x03com\x00\x00\x01\x00\x01")); err != nil {
			return false
		}
		n, err := c.Read(make([]byte, 512))
		return err == nil && n > 12
	}
	must("import", map[string]string{"text": string(text)})
	defer func() { _, _ = call("disconnect", nil); _, _ = call("remove", nil) }()

	p, _ := parseConf(string(text))
	excluded := []netip.Prefix{netip.MustParsePrefix("::/0")}
	block := netip.MustParseAddr("9.9.9.9")
	for bits := 1; bits <= 32; bits++ { // 0.0.0.0/0 扣掉 9.9.9.9
		b := netip.PrefixFrom(block, bits).Masked().Addr().As4()
		b[(bits-1)/8] ^= 1 << (7 - (bits-1)%8)
		excluded = append(excluded, netip.PrefixFrom(netip.AddrFrom4(b), bits))
	}
	must("saveSettings", Settings{KillSwitch: true, Routes: []netip.Prefix{netip.PrefixFrom(p.addr(true), 24).Masked()}, Excluded: excluded})
	if dial("tcp", "9.9.9.9:443") != nil || !dnsWorks() {
		t.Fatal("測試前的網路就不正常")
	}

	must("connect", nil)
	var st struct {
		Status, Error string
		Rx            int64
	}
	for i := 0; i < 40 && st.Status != "on"; i++ {
		time.Sleep(500 * time.Millisecond)
		_ = json.Unmarshal(must("state", nil), &st)
	}
	if st.Status != "on" {
		t.Fatalf("連不上：%+v", st)
	}
	var r struct {
		Status int
		Body   string
		Ms     int
	}
	_ = json.Unmarshal(must("api", map[string]string{"method": "GET", "path": "/api/devices"}), &r)
	if r.Status != 200 || !strings.Contains(r.Body, `"self":true`) {
		t.Errorf("管理 API：%+v", r)
	}
	t.Logf("管理 API %d ms", r.Ms)
	if dial("tcp", "9.9.9.9:443") == nil {
		t.Error("斷線保護沒有擋住")
	}
	if err := dial("tcp", "1.1.1.1:443"); err != nil {
		t.Errorf("不走 VPN 的網段應該連得到：%v", err)
	}
	if dnsWorks() {
		t.Error("VPN 以外的 DNS 應該被擋")
	}

	must("disconnect", nil)
	if err := dial("tcp", "9.9.9.9:443"); err != nil {
		t.Errorf("關閉後應該恢復：%v", err)
	}
	if !dnsWorks() {
		t.Error("關閉後 DNS 應該恢復")
	}
	if _, err := net.InterfaceByName(adapterName); err == nil {
		t.Error("關閉後虛擬網路卡應該消失")
	}
}
