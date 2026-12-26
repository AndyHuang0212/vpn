package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	iface   = "vpn0"
	apiPort = 8778
)

func run(stdin string, name string, args ...string) (string, error) {
	c := exec.Command(name, args...)
	if stdin != "" {
		c.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), fmt.Errorf("%s %s：%s", name, strings.Join(args, " "), msg)
	}
	return out.String(), nil
}

// applyWG 只更新有變動的裝置，其他裝置的連線不會中斷
func applyWG(s *State) error {
	if _, err := run("", "ip", "link", "show", "dev", iface); err != nil {
		return nil // 服務沒開：啟動時會套用
	}
	_, err := run(s.serverConf(), "wg", "syncconf", iface, "/dev/stdin")
	return err
}

type rule struct {
	bin   string // iptables 或 ip6tables
	table string
	from  string // 從哪個內建鏈跳進來
	chain string
	rules []string
}

// firewall 全部放在自己的鏈，重複執行、移除都不會動到其他規則
func firewall(s *State) []rule {
	srv := s.ip4(1).String()
	in := []string{
		fmt.Sprintf("-p udp --dport %d -j ACCEPT", s.Port),
		fmt.Sprintf("-i %s -d %s -p tcp --dport %d -j ACCEPT", iface, srv, apiPort),
		fmt.Sprintf("-i %s -d %s -p icmp -j ACCEPT", iface, srv),
		fmt.Sprintf("-i %s -j REJECT", iface), // VPN 裝置連不到 VM 上的其他服務（RCON 等）
	}
	fwd := []string{fmt.Sprintf("-o %s -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT", iface)}
	// 不能連到 Oracle 的執行個體資料、VCN 內網和其他 VPN 裝置
	for _, n := range []string{"169.254.0.0/16", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10"} {
		fwd = append(fwd, fmt.Sprintf("-i %s -d %s -j REJECT", iface, n))
	}
	fwd = append(fwd, fmt.Sprintf("-i %s ! -o %s -s %s -j ACCEPT", iface, iface, s.Subnet))
	mss := []string{
		fmt.Sprintf("-o %s -p tcp --tcp-flags SYN,RST SYN -j TCPMSS --clamp-mss-to-pmtu", iface),
		fmt.Sprintf("-i %s -p tcp --tcp-flags SYN,RST SYN -j TCPMSS --clamp-mss-to-pmtu", iface),
	}
	return []rule{
		{"iptables", "filter", "INPUT", "VPN-IN", in},
		{"iptables", "filter", "FORWARD", "VPN-FWD", fwd},
		{"iptables", "nat", "POSTROUTING", "VPN-NAT", []string{fmt.Sprintf("-s %s ! -o %s -j MASQUERADE", s.Subnet, iface)}},
		{"iptables", "mangle", "FORWARD", "VPN-MSS", mss},
		// VM 沒有 IPv6 出口：立刻拒絕，裝置會馬上改用 IPv4，也不會從原本的網路漏出去
		{"ip6tables", "filter", "INPUT", "VPN-IN", []string{fmt.Sprintf("-i %s -j REJECT", iface)}},
		{"ip6tables", "filter", "FORWARD", "VPN-FWD", []string{fmt.Sprintf("-i %s -j REJECT", iface)}},
	}
}

func firewallUp(s *State) error {
	for _, r := range firewall(s) {
		base := []string{"-w", "-t", r.table}
		ipt := func(args ...string) error {
			_, err := run("", r.bin, append(append([]string{}, base...), args...)...)
			return err
		}
		_ = ipt("-N", r.chain)
		if err := ipt("-F", r.chain); err != nil {
			return err
		}
		for _, l := range r.rules {
			if err := ipt(append([]string{"-A", r.chain}, strings.Fields(l)...)...); err != nil {
				return err
			}
		}
		for ipt("-D", r.from, "-j", r.chain) == nil {
		}
		// Oracle 映像檔的 INPUT、FORWARD 最後是 REJECT，所以要插在最前面
		if err := ipt("-I", r.from, "1", "-j", r.chain); err != nil {
			return err
		}
	}
	return nil
}

// rejectV6 把裝置送來的 IPv6 都當成給本機的封包，INPUT 的 REJECT 才會立刻回覆；
// 不用為了這件事打開整台 VM 的 IPv6 轉送
func rejectV6(on bool) {
	rule := []string{"-6", "rule", "del", "iif", iface, "lookup", strconv.Itoa(apiPort)}
	for i := 0; i < 5; i++ {
		if _, err := run("", "ip", rule...); err != nil {
			break
		}
	}
	_, _ = run("", "ip", "-6", "route", "flush", "table", strconv.Itoa(apiPort))
	if on {
		rule[2] = "add"
		_, _ = run("", "ip", rule...)
		_, _ = run("", "ip", "-6", "route", "add", "local", "::/0", "dev", "lo", "table", strconv.Itoa(apiPort))
	}
}

func firewallDown(s *State) {
	for _, r := range firewall(s) {
		for {
			if _, err := run("", r.bin, "-w", "-t", r.table, "-D", r.from, "-j", r.chain); err != nil {
				break
			}
		}
		_, _ = run("", r.bin, "-w", "-t", r.table, "-F", r.chain)
		_, _ = run("", r.bin, "-w", "-t", r.table, "-X", r.chain)
	}
}

func up(s *State) error {
	_, _ = run("", "ip", "link", "del", "dev", iface)
	p4, p6 := s.prefix4(), s.prefix6()
	cmds := [][]string{
		{"ip", "link", "add", "dev", iface, "type", "wireguard"},
		{"ip", "link", "set", "dev", iface, "mtu", strconv.Itoa(s.MTU)},
		{"ip", "address", "add", netip.PrefixFrom(s.ip4(1), p4.Bits()).String(), "dev", iface},
	}
	for _, c := range cmds {
		if _, err := run("", c[0], c[1:]...); err != nil {
			return err
		}
	}
	// 核心關掉 IPv6 的 VM 也要能用
	_, _ = run("", "ip", "address", "add", netip.PrefixFrom(s.ip6(1), p6.Bits()).String(), "dev", iface)
	if err := applyWG(s); err != nil {
		return err
	}
	if _, err := run("", "sysctl", "-q", "-w", "net.ipv4.ip_forward=1"); err != nil {
		return err
	}
	rejectV6(true)
	if err := firewallUp(s); err != nil {
		return err
	}
	_, err := run("", "ip", "link", "set", "dev", iface, "up")
	return err
}

func down(s *State) {
	_, _ = run("", "ip", "link", "del", "dev", iface)
	rejectV6(false)
	firewallDown(s)
}

// ───────── 連線狀態 ─────────

type peerStat struct {
	Endpoint  string
	Handshake int64 // Unix 秒，0 = 服務啟動後還沒連過
	Rx, Tx    int64 // 從伺服器看：Rx = 裝置上傳
}

func (p peerStat) online() bool {
	return p.Handshake > 0 && time.Now().Unix()-p.Handshake < 180
}

func parseDump(out string) map[string]peerStat {
	res := map[string]peerStat{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimRight(l, "\r"), "\t")
		if len(f) != 8 { // 第一行是介面自己（4 欄）
			continue
		}
		p := peerStat{Endpoint: f[2]}
		if p.Endpoint == "(none)" {
			p.Endpoint = ""
		}
		p.Handshake, _ = strconv.ParseInt(f[4], 10, 64)
		p.Rx, _ = strconv.ParseInt(f[5], 10, 64)
		p.Tx, _ = strconv.ParseInt(f[6], 10, 64)
		res[f[0]] = p
	}
	return res
}

func peerStats() (map[string]peerStat, error) {
	out, err := run("", "wg", "show", iface, "dump")
	if err != nil {
		return map[string]peerStat{}, errors.New("VPN 服務沒有在執行")
	}
	return parseDump(out), nil
}
