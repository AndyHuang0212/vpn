package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/bits"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tailscale/wf"
	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

const adapterName = "VPN"

var adapterGUID = windows.GUID{Data1: 0x6f1b0c52, Data2: 0x9a57, Data3: 0x4d0e, Data4: [8]byte{0xa1, 0x3c, 0x52, 0x7e, 0x90, 0x4b, 0xd8, 0x16}}

type status struct {
	Status string `json:"status"` // off、connecting、on、retrying
	Error  string `json:"error"`
	Since  int64  `json:"since"` // 連上的時間（毫秒）
	Rx     int64  `json:"rx"`
	Tx     int64  `json:"tx"`
}

// Engine 在背景服務裡執行，負責整條通道：介面卡、WireGuard、路由、DNS、防火牆
type Engine struct {
	mu     sync.Mutex
	st     status
	cancel context.CancelFunc
	done   chan struct{}
}

func (e *Engine) status() status {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.Status == "" {
		return status{Status: "off"}
	}
	return e.st
}

func (e *Engine) set(fn func(*status)) {
	e.mu.Lock()
	fn(&e.st)
	e.mu.Unlock()
}

// start、stop 由 Service 的鎖保護，不會同時執行
func (e *Engine) start(p *Profile, s Settings) {
	e.stop()
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel, e.done = cancel, make(chan struct{})
	e.set(func(st *status) { *st = status{Status: "connecting"} })
	go func(done chan struct{}) {
		defer close(done)
		var fw *wf.Session // 重試之間不關，斷線保護才不會出現空檔
		defer func() {
			if fw != nil {
				fw.Close()
			}
		}()
		for ctx.Err() == nil {
			err := e.run(ctx, p, s, &fw)
			if err == nil || ctx.Err() != nil {
				break
			}
			log.Printf("通道中斷：%v", err)
			e.set(func(st *status) {
				if st.Status == "on" {
					st.Status = "retrying"
				}
				st.Error = err.Error()
			})
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}
		e.set(func(st *status) { *st = status{Status: "off"} })
	}(e.done)
}

func (e *Engine) stop() {
	if e.cancel != nil {
		e.cancel()
		<-e.done
		e.cancel = nil
	}
}

func (e *Engine) run(ctx context.Context, p *Profile, s Settings, guard **wf.Session) error {
	tdev, err := tun.CreateTUNWithRequestedGUID(adapterName, &adapterGUID, p.MTU)
	if err != nil {
		return fmt.Errorf("無法建立虛擬網路卡：%w", err)
	}
	luid := winipcfg.LUID(tdev.(*tun.NativeTun).LUID())
	// 先開防火牆再做其他事：連線建立前的這段時間也受斷線保護
	fw, err := startFirewall(uint64(luid), s)
	if err != nil {
		tdev.Close()
		return fmt.Errorf("無法設定防火牆：%w", err)
	}
	if *guard != nil {
		(*guard).Close()
	}
	*guard = fw

	bind := conn.NewDefaultBind()
	logger := &device.Logger{Verbosef: device.DiscardLogf, Errorf: func(f string, a ...any) { log.Printf("wireguard："+f, a...) }}
	dev := device.NewDevice(tdev, bind, logger)
	defer dev.Close()

	ifIndex := bestInterface(luid)
	server, err := resolve(ctx, p.Host, ifIndex)
	if err != nil {
		return err
	}
	if err := dev.IpcSet(p.uapi(server, s.Routes)); err != nil {
		return err
	}
	if err := dev.Up(); err != nil {
		return err
	}
	bindTo(bind, ifIndex)
	if err := configure(luid, p, s); err != nil {
		return fmt.Errorf("無法設定路由或 DNS：%w", err)
	}
	log.Printf("通道已建立，等待伺服器回應")

	began, lastResolve, wasOn := time.Now(), time.Now(), false
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-dev.Wait():
			return errors.New("虛擬網路卡被關閉")
		case <-tick.C:
		}
		// 換 Wi-Fi、插拔網路線：改從新的網路送出，不用重新連線
		if i := bestInterface(luid); i != ifIndex {
			ifIndex = i
			bindTo(bind, i)
			if peer := dev.LookupPeer(device.NoisePublicKey(rawKey(p.PublicKey))); peer != nil && i != 0 {
				peer.SendKeepalive()
			}
		}
		rx, tx, hs := peerStats(dev)
		on := hs > 0 && time.Now().Unix()-hs < 180
		if on && !wasOn {
			log.Printf("已連線")
		}
		e.set(func(st *status) {
			st.Rx, st.Tx = rx, tx
			switch {
			case on:
				if !wasOn && st.Status != "on" {
					if st.Status != "retrying" || st.Since == 0 {
						st.Since = time.Now().UnixMilli()
					}
				}
				st.Status, st.Error = "on", ""
			case wasOn || st.Status == "retrying":
				st.Status = "retrying"
			case ifIndex == 0:
				st.Error = "這台電腦沒有連上網路"
			case time.Since(began) > 12*time.Second:
				st.Error = fmt.Sprintf("伺服器沒有回應。請確認 VM 已開機、Oracle 安全清單有開 UDP %d，而且這台裝置沒有被停用", p.Port)
			default:
				st.Error = ""
			}
		})
		if on {
			wasOn = true
		} else if time.Since(lastResolve) > 30*time.Second && ifIndex != 0 {
			// 伺服器可能換了 IP（DuckDNS）
			lastResolve = time.Now()
			if ip, err := resolve(ctx, p.Host, ifIndex); err == nil && ip != server {
				server = ip
				_ = dev.IpcSet(fmt.Sprintf("public_key=%s\nupdate_only=true\nendpoint=%s\n", hexKey(p.PublicKey), netip.AddrPortFrom(ip, uint16(p.Port))))
			}
		}
	}
}

func rawKey(v string) (k [32]byte) {
	s := hexKey(v)
	for i := range k {
		n, _ := strconv.ParseUint(s[2*i:2*i+2], 16, 8)
		k[i] = byte(n)
	}
	return
}

func peerStats(dev *device.Device) (rx, tx, handshake int64) {
	out, _ := dev.IpcGet()
	for _, l := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(l, "=")
		n, _ := strconv.ParseInt(v, 10, 64)
		switch k {
		case "rx_bytes":
			rx = n
		case "tx_bytes":
			tx = n
		case "last_handshake_time_sec":
			handshake = n
		}
	}
	return
}

// configure 設定位址、路由、DNS；介面卡關閉時 Windows 會一起清掉
func configure(luid winipcfg.LUID, p *Profile, s Settings) error {
	for _, v4 := range []bool{true, false} {
		fam := winipcfg.AddressFamily(windows.AF_INET)
		hop, bits := netip.IPv4Unspecified(), 32
		if !v4 {
			fam, hop, bits = winipcfg.AddressFamily(windows.AF_INET6), netip.IPv6Unspecified(), 128
		}
		a := p.addr(v4)
		if !a.IsValid() {
			continue
		}
		var routes []*winipcfg.RouteData
		for _, r := range s.Routes {
			if r.Addr().Is4() == v4 {
				routes = append(routes, &winipcfg.RouteData{Destination: r, NextHop: hop, Metric: 0})
			}
		}
		// 一定要先設路由再設位址：SetRoutesForFamily 會清掉介面卡上的所有路由，
		// 包括 Windows 為位址自動建立的本機路由，少了它收到的封包會全部被丟掉
		err := luid.SetRoutesForFamily(fam, routes)
		if err == nil {
			err = luid.SetIPAddressesForFamily(fam, []netip.Prefix{netip.PrefixFrom(a, bits)})
		}
		if !v4 && err != nil {
			continue // 這台電腦關掉了 IPv6
		}
		if err != nil {
			return err
		}
		row, err := luid.IPInterface(fam)
		if err != nil {
			return err
		}
		row.UseAutomaticMetric, row.Metric = false, 0
		row.NLMTU = uint32(p.MTU)
		row.DadTransmits = 0
		row.RouterDiscoveryBehavior = winipcfg.RouterDiscoveryDisabled
		if err := row.Set(); err != nil {
			return err
		}
		var dns []netip.Addr
		for _, d := range s.dns(p) {
			if d.Is4() == v4 {
				dns = append(dns, d)
			}
		}
		if err := luid.SetDNS(fam, dns, nil); err != nil {
			return err
		}
	}
	return nil
}

// bestInterface 找出不經過 VPN 時會用哪張網路卡上網；0 = 沒有網路
func bestInterface(own winipcfg.LUID) uint32 {
	table, err := winipcfg.GetIPForwardTable2(winipcfg.AddressFamily(windows.AF_INET))
	if err != nil {
		return 0
	}
	best, index := ^uint32(0), uint32(0)
	for i := range table {
		r := &table[i]
		if r.DestinationPrefix.PrefixLength != 0 || r.InterfaceLUID == own {
			continue
		}
		if ifr, err := r.InterfaceLUID.Interface(); err != nil || ifr.OperStatus != winipcfg.IfOperStatusUp {
			continue
		}
		ipi, err := r.InterfaceLUID.IPInterface(winipcfg.AddressFamily(windows.AF_INET))
		if err != nil {
			continue
		}
		if m := r.Metric + ipi.Metric; m < best {
			best, index = m, r.InterfaceIndex
		}
	}
	return index
}

// bindTo 讓加密後的封包直接從實體網路卡送出，不會又繞回 VPN
func bindTo(b conn.Bind, index uint32) {
	if x, ok := b.(conn.BindSocketToInterface); ok {
		if err := x.BindSocketToInterface4(index, index == 0); err != nil {
			log.Printf("無法指定網路卡：%v", err)
		}
	}
}

// resolve 查伺服器的 IP。斷線保護開著時系統的 DNS 會被擋，所以直接從實體網路卡問公用 DNS
func resolve(ctx context.Context, host string, ifIndex uint32) (netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip, nil
	}
	if ifIndex == 0 {
		return netip.Addr{}, errors.New("這台電腦沒有連上網路")
	}
	d := net.Dialer{Timeout: 3 * time.Second, Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			const ipUnicastIf = 31
			serr = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, ipUnicastIf, int(bits.ReverseBytes32(ifIndex)))
		})
		return errors.Join(err, serr)
	}}
	for _, srv := range []string{"1.1.1.1:53", "8.8.8.8:53"} {
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, strings.TrimSuffix(network, "6"), srv)
		}}
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		ips, err := r.LookupNetIP(c, "ip4", host)
		cancel()
		if err == nil && len(ips) > 0 {
			return ips[0].Unmap(), nil
		}
	}
	return netip.Addr{}, fmt.Errorf("查不到 %s 的 IP，請檢查網路或網域", host)
}
