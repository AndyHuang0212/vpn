package main

import (
	"fmt"
	"net/netip"
	"os"

	"github.com/tailscale/wf"
	"golang.org/x/sys/windows"
)

// startFirewall 用 Windows 篩選平台（WFP）加上暫時的規則，Close 或服務結束時自動消失：
//   - 一律擋掉不走 VPN 的 DNS 查詢，避免 DNS 外洩
//   - 開啟斷線保護時，除了 VPN 本身、DHCP 和指定不走 VPN 的網段，其他全部擋掉
func startFirewall(luid uint64, s Settings) (*wf.Session, error) {
	sess, err := wf.New(&wf.Options{Name: "VPN", Description: "VPN 斷線保護與 DNS 防外洩", Dynamic: true})
	if err != nil {
		return nil, err
	}
	if err := addRules(sess, luid, s); err != nil {
		sess.Close()
		return nil, err
	}
	return sess, nil
}

func addRules(sess *wf.Session, luid uint64, s Settings) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	app, err := wf.AppID(exe)
	if err != nil {
		return err
	}
	guid := func() windows.GUID { g, _ := windows.GenerateGUID(); return g }
	sub := wf.SublayerID(guid())
	if err := sess.AddSublayer(&wf.Sublayer{ID: sub, Name: "VPN", Weight: 0xffff}); err != nil {
		return err
	}
	const (
		wBlockAll = iota
		wExcluded
		wBlockDNS
		wAllow
	)
	v4 := []wf.LayerID{wf.LayerALEAuthConnectV4, wf.LayerALEAuthRecvAcceptV4}
	v6 := []wf.LayerID{wf.LayerALEAuthConnectV6, wf.LayerALEAuthRecvAcceptV6}
	both := append(append([]wf.LayerID{}, v4...), v6...)
	add := func(name string, layers []wf.LayerID, weight uint64, action wf.Action, conds ...*wf.Match) error {
		for _, l := range layers {
			r := &wf.Rule{ID: wf.RuleID(guid()), Name: "VPN：" + name, Layer: l, Sublayer: sub, Weight: weight, Conditions: conds, Action: action}
			if err := sess.AddRule(r); err != nil {
				return fmt.Errorf("%s：%w", name, err)
			}
		}
		return nil
	}
	eq := func(f wf.FieldID, v any) *wf.Match { return &wf.Match{Field: f, Op: wf.MatchTypeEqual, Value: v} }
	udp, tcp := eq(wf.FieldIPProtocol, wf.IPProtoUDP), eq(wf.FieldIPProtocol, wf.IPProtoTCP)

	type step struct {
		name   string
		layers []wf.LayerID
		weight uint64
		action wf.Action
		conds  []*wf.Match
	}
	steps := []step{
		{"本機", both, wAllow, wf.ActionPermit, []*wf.Match{{Field: wf.FieldFlags, Op: wf.MatchTypeFlagsAllSet, Value: wf.ConditionFlagIsLoopback}}},
		{"通道內", both, wAllow, wf.ActionPermit, []*wf.Match{eq(wf.FieldIPLocalInterface, luid)}},
		{"VPN 服務", both, wAllow, wf.ActionPermit, []*wf.Match{eq(wf.FieldALEAppID, app)}},
		{"DNS 防外洩（UDP）", both, wBlockDNS, wf.ActionBlock, []*wf.Match{udp, eq(wf.FieldIPRemotePort, uint16(53))}},
		{"DNS 防外洩（TCP）", both, wBlockDNS, wf.ActionBlock, []*wf.Match{tcp, eq(wf.FieldIPRemotePort, uint16(53))}},
	}
	if s.KillSwitch {
		steps = append(steps,
			step{"DHCP", v4, wAllow, wf.ActionPermit, []*wf.Match{udp, eq(wf.FieldIPLocalPort, uint16(68)), eq(wf.FieldIPRemotePort, uint16(67))}},
			step{"DHCPv6", v6, wAllow, wf.ActionPermit, []*wf.Match{udp, eq(wf.FieldIPLocalPort, uint16(546)), eq(wf.FieldIPRemotePort, uint16(547))}})
		for _, n := range []string{"fe80::/10", "ff02::/16"} { // 找路由器和鄰居
			steps = append(steps, step{"IPv6 鄰居", v6, wAllow, wf.ActionPermit, []*wf.Match{eq(wf.FieldIPProtocol, wf.IPProtoICMPV6), eq(wf.FieldIPRemoteAddress, netip.MustParsePrefix(n))}})
		}
		for _, n := range s.Excluded {
			l := v6
			if n.Addr().Is4() {
				l = v4
			}
			steps = append(steps, step{"不走 VPN 的網段", l, wExcluded, wf.ActionPermit, []*wf.Match{eq(wf.FieldIPRemoteAddress, n)}})
		}
		steps = append(steps, step{"斷線保護", both, wBlockAll, wf.ActionBlock, nil})
	}
	for _, x := range steps {
		if err := add(x.name, x.layers, x.weight, x.action, x.conds...); err != nil {
			return err
		}
	}
	return nil
}
