// vpnctl — VPN 伺服器（WireGuard）的管理指令與管理 API，在 Ubuntu VM 上執行
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	version = "1.1.0"
	dataDir = "/var/lib/vpn"
)

const usage = `VPN 管理（WireGuard）

  vpnctl status                     服務狀態、連線位址、流量
  vpnctl list                       裝置清單
  vpnctl add 名稱 [--admin] [--save]   新增裝置，顯示 QR code 與設定檔
                                    （--admin：可以在 App 裡管理裝置；--save：另存一份到 ~/.vm-download）
  vpnctl rekey 名稱 [--save]          重新產生設定，舊的設定立刻失效
  vpnctl disable 名稱 | enable 名稱    停用（立刻斷線）｜重新啟用
  vpnctl remove 名稱                  刪除裝置
  vpnctl rename 舊名稱 新名稱
  vpnctl admin 名稱 | unadmin 名稱     設為管理員｜取消管理員
  vpnctl set [--host 位址] [--port 埠] [--dns 1.1.1.1,1.0.0.1]
                                    修改連線設定（位址或埠改變後，裝置要重新匯入設定）
  vpnctl quota                      本月用量與上限
  vpnctl quota set 5000 8000        5000 GB 時通知，8000 GB 時停用 VPN，下個月自動恢復（set 0 = 不限制）
  vpnctl quota webhook              設定用量的 Discord 通知
  vpnctl log [-f]                   最近的紀錄
  vpnctl restart                    重新啟動
  vpnctl vm-menu                    給 vm 的管理選單（vm 按 v）
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		return
	}
	if err := command(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "✘ "+err.Error())
		os.Exit(1)
	}
}

// needRoot 沒有 root 權限時用 sudo 重新執行自己
func needRoot() error {
	if os.Geteuid() == 0 {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return syscall.Exec("/usr/bin/sudo", append([]string{"sudo", self}, os.Args[1:]...), os.Environ())
}

func command(cmd string, args []string) error {
	st := Store{dataDir}
	switch cmd {
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	case "version":
		fmt.Println(version)
		return nil
	case "serve": // systemd 用 vpn 帳號執行
		return serve(st)
	}
	if err := needRoot(); err != nil {
		return err
	}
	switch cmd {
	case "init":
		return initState(st, args)
	case "up", "down":
		s, err := st.load()
		if err != nil {
			return err
		}
		if cmd == "up" {
			return up(s)
		}
		down(s)
		return nil
	case "log":
		a := []string{"journalctl", "-u", "vpn", "-n", "60", "--no-pager"}
		if len(args) > 0 && args[0] == "-f" {
			a = []string{"journalctl", "-u", "vpn", "-f"}
		}
		return syscall.Exec("/usr/bin/journalctl", a, os.Environ())
	case "quota":
		return quotaCommand(args)
	case "restart":
		if q, err := currentQuota(); err == nil && q.Stopped {
			return errors.New("本月用量已達上限。要繼續使用，請先調高上限：vpnctl quota set 通知GB 停用GB")
		}
		if _, err := run("", "systemctl", "restart", "vpn"); err != nil {
			return err
		}
		fmt.Println("已重新啟動，裝置會在幾秒內自動恢復連線")
		return nil
	case "status", "list", "names", "get", "vm-menu":
		s, err := st.load()
		if err != nil {
			return err
		}
		return show(s, cmd, args)
	case "set":
		return set(st, args)
	case "add", "rekey", "disable", "enable", "remove", "rename", "admin", "unadmin":
		return edit(st, cmd, args)
	}
	fmt.Print(usage)
	return fmt.Errorf("不認得的指令：%s", cmd)
}

func splitFlags(args []string) (names []string, flags map[string]bool) {
	flags = map[string]bool{}
	for _, a := range args {
		if strings.HasPrefix(a, "--") {
			flags[a] = true
		} else {
			names = append(names, a)
		}
	}
	return
}

func edit(st Store, cmd string, args []string) error {
	names, flags := splitFlags(args)
	want := 1
	if cmd == "rename" {
		want = 2
	}
	if len(names) != want {
		return errors.New("要輸入一個裝置名稱（用法：vpnctl help）；名稱裡不能有空白")
	}
	var priv string
	var dev *Device
	var state *State
	err := st.update(applyWG, func(s *State) error {
		state = s
		var err error
		if cmd == "add" {
			dev, priv, err = s.add(names[0], flags["--admin"])
			return err
		}
		if dev = s.find(names[0]); dev == nil {
			return fmt.Errorf("找不到裝置 %s", names[0])
		}
		switch cmd {
		case "rekey":
			priv, err = dev.rekey()
		case "disable", "enable":
			dev.Enabled = cmd == "enable"
		case "admin", "unadmin":
			dev.Admin = cmd == "admin"
		case "remove":
			s.remove(dev)
		case "rename":
			if err = s.checkName(names[1], dev); err == nil {
				dev.Name = names[1]
			}
		}
		return err
	})
	if err != nil {
		return err
	}
	switch cmd {
	case "disable":
		fmt.Printf("已停用 %s，它連不上了\n", dev.Name)
	case "enable":
		fmt.Printf("已啟用 %s\n", dev.Name)
	case "remove":
		fmt.Printf("已刪除 %s，它的設定已失效\n", dev.Name)
	case "rename":
		fmt.Printf("已改名：%s → %s\n", names[0], dev.Name)
	case "admin":
		fmt.Printf("%s 現在可以在 App 裡管理裝置\n", dev.Name)
	case "unadmin":
		fmt.Printf("%s 不能再管理裝置\n", dev.Name)
	default:
		return printConf(state, dev, priv, flags["--save"])
	}
	return nil
}

func printConf(s *State, d *Device, priv string, save bool) error {
	conf := s.clientConf(d, priv)
	q, err := qrcode.New(conf, qrcode.Low)
	if err != nil {
		return err
	}
	role := ""
	if d.Admin {
		role = "（管理員）"
	}
	fmt.Printf("\n裝置 %s%s 的設定：\n\n%s\n", d.Name, role, conf)
	fmt.Print(terminalQR(q.Bitmap()))
	fmt.Println("\n手機：在 VPN App 按「掃描 QR code」。QR code 太大時，把視窗最大化或按 Ctrl 加滑鼠滾輪縮小字型。")
	fmt.Println("電腦：匯入設定檔。這份設定含私密金鑰，伺服器不保存、只顯示這一次；弄丟了用「重新產生設定」。")
	if !save {
		return nil
	}
	owner := os.Getenv("SUDO_USER")
	if owner == "" || owner == "root" {
		return nil
	}
	// 用使用者自己的身分寫入，避免 root 寫進別人可控制的資料夾
	_, err = run(conf, "sudo", "-H", "-u", owner, "sh", "-c",
		`umask 077; mkdir -p "$HOME/.vm-download" && rm -f "$HOME/.vm-download/$1" && cat > "$HOME/.vm-download/$1"`, "_", confFile(d))
	if err == nil {
		fmt.Printf("設定檔：~/.vm-download/%s（下載到電腦後會刪除）\n", confFile(d))
	}
	return err
}

// terminalQR 指定黑白兩色，深色、淺色的終端機都掃得到
func terminalQR(m [][]bool) string {
	var b strings.Builder
	color := func(dark bool) int {
		if dark {
			return 16
		}
		return 231
	}
	for y := 0; y < len(m); y += 2 {
		for x := range m[y] {
			low := false
			if y+1 < len(m) {
				low = m[y+1][x]
			}
			fmt.Fprintf(&b, "\x1b[38;5;%d;48;5;%dm▀", color(m[y][x]), color(low))
		}
		b.WriteString("\x1b[0m\n")
	}
	return b.String()
}

func size(n int64) string {
	f, u := float64(n), 0
	units := []string{"B", "KB", "MB", "GB", "TB"}
	for f >= 1024 && u < len(units)-1 {
		f /= 1024
		u++
	}
	if u == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", f, units[u])
}

func ago(t int64) string {
	if t == 0 {
		return "還沒連線過"
	}
	d := time.Since(time.Unix(t, 0))
	switch {
	case d < 3*time.Minute:
		return "● 連線中"
	case d < time.Hour:
		return fmt.Sprintf("%d 分鐘前", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d 小時前", int(d.Hours()))
	}
	return fmt.Sprintf("%d 天前", int(d.Hours()/24))
}

func show(s *State, cmd string, args []string) error {
	stats, serr := peerStats()
	online := 0
	var rx, tx int64
	for _, d := range s.Devices {
		p := stats[d.PublicKey]
		rx, tx = rx+p.Rx, tx+p.Tx
		if d.Enabled && p.online() {
			online++
		}
	}
	switch cmd {
	case "get": // install.sh 用
		if len(args) == 1 {
			switch args[0] {
			case "host":
				fmt.Println(s.Host)
			case "port":
				fmt.Println(s.Port)
			case "dns":
				fmt.Println(strings.Join(s.DNS, ","))
			case "devices":
				fmt.Println(len(s.Devices))
			case "api":
				fmt.Printf("%s:%d\n", s.ip4(1), apiPort)
			}
		}
	case "names":
		_, flags := splitFlags(args)
		for _, d := range s.Devices {
			if (flags["--enabled"] && !d.Enabled) || (flags["--disabled"] && d.Enabled) ||
				(flags["--admin"] && !d.Admin) || (flags["--user"] && d.Admin) {
				continue
			}
			fmt.Println(d.Name)
		}
	case "status":
		state := "執行中"
		if serr != nil {
			state = "沒有在執行（看 vpnctl log）"
		}
		fmt.Printf("VPN 服務 ：%s（版本 %s）\n", state, version)
		fmt.Printf("位置     ：%s\n", s.Location)
		fmt.Printf("連線位址 ：%s，UDP %d\n", s.Host, s.Port)
		fmt.Printf("DNS      ：%s\n", strings.Join(s.DNS, "、"))
		fmt.Printf("內部網段 ：%s\n", s.Subnet)
		fmt.Printf("裝置     ：%d 台，%d 台連線中\n", len(s.Devices), online)
		fmt.Printf("流量     ：下載 %s，上傳 %s（VPN 服務啟動後累計）\n", size(tx), size(rx))
		if q, err := currentQuota(); err == nil {
			fmt.Printf("每月上限 ：%s\n", q.summary())
		}
		fmt.Printf("\n連不上時，先確認 Oracle 安全清單有開 UDP %d（不是 TCP）。\n", s.Port)
	case "list":
		if len(s.Devices) == 0 {
			fmt.Println("還沒有裝置：vpnctl add 名稱")
		}
		for _, d := range s.Devices {
			p := stats[d.PublicKey]
			state := ago(p.Handshake)
			if !d.Enabled {
				state = "已停用"
			}
			role := ""
			if d.Admin {
				role = "［管理員］"
			}
			fmt.Printf("%s%s\n    %s　%s　下載 %s　上傳 %s\n", d.Name, role, s.ip4(d.ID), state, size(p.Tx), size(p.Rx))
		}
	case "vm-menu":
		vmMenu(s, serr == nil, online)
	}
	return nil
}

// vmMenu 的格式見 oracle-vm 的 vm.py（app_menu）
func vmMenu(s *State, running bool, online int) {
	q, qerr := currentQuota()
	usage := ""
	if qerr == nil {
		usage = "，" + q.summary()
	}
	if running {
		fmt.Printf("status\t%d 台裝置，%d 台連線中%s\n", len(s.Devices), online, usage)
	} else {
		fmt.Printf("status\t服務沒有在執行%s\n", usage)
	}
	item := func(f ...string) { fmt.Println("item\t" + strings.Join(f, "\t")) }
	item("狀態（連線位址、裝置數、流量）", "show", "status")
	item("裝置清單（IP、最後連線、流量）", "show", "list")
	item("新增裝置（顯示 QR code、下載設定檔）", "ask", "add {} --save", "裝置名稱（例如 phone，不能有空白）")
	item("新增管理員裝置（可以在 App 裡管理其他裝置）", "ask", "add {} --admin --save", "管理員裝置名稱（例如 my-pc，不能有空白）")
	if len(s.Devices) > 0 {
		item("重新產生設定（換手機、設定弄丟）", "pick", "rekey {} --save", "重新產生 {} 的設定？|舊的設定會立刻失效，要在裝置上重新匯入。", "names")
		item("停用裝置（立刻斷線，可再啟用）", "pick", "disable {}", "停用 {}？|它會立刻斷線，之後可以再啟用。", "names --enabled")
		item("啟用裝置", "pick", "enable {}", "重新啟用 {}？", "names --disabled")
		item("設為管理員", "pick", "admin {}", "讓 {} 可以在 App 裡新增、停用、刪除裝置？", "names --user")
		item("取消管理員", "pick", "unadmin {}", "{} 不能再管理裝置？|VPN 連線不受影響。", "names --admin")
		item("刪除裝置", "pick", "remove {}", "刪除 {}？|它的設定會立刻失效，不能復原。", "names")
	}
	if qerr == nil {
		limit := "目前不限制"
		if q.StopGB > 0 {
			limit = fmt.Sprintf("目前 %d %d，輸入 0 = 不限制", q.WarnGB, q.StopGB)
		}
		item("本月用量與上限", "show", "quota")
		item("調整每月用量上限", "input", "quota set", "通知和停用的 GB 數，用空白分隔（"+limit+"）")
		item("設定用量的 Discord 通知", "run", "quota webhook")
	}
	item("重新設定連線位址、連接埠、DNS", "install", "--reconfigure", "會重新詢問連線位址、UDP 連接埠和 DNS。|改了位址或連接埠，所有裝置都要重新產生設定並匯入。")
	item("移除 VPN", "install", "--uninstall", "移除 VPN 服務、防火牆規則和所有裝置的設定？|所有裝置都會連不上，不能復原。")
}

func set(st Store, args []string) error {
	fs := flag.NewFlagSet("set", flag.ContinueOnError)
	host, port, dns := fs.String("host", "", ""), fs.Int("port", 0, ""), fs.String("dns", "", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	portChanged := false
	// 連接埠牽涉防火牆，存檔後重開服務一次套用
	err := st.update(func(*State) error { return nil }, func(s *State) error {
		if *host != "" {
			h := strings.ToLower(*host)
			if !validHost(h) {
				return errors.New("連線位址要是 IPv4 或網域")
			}
			s.Host = h
		}
		if *port != 0 {
			if *port < 1 || *port > 65535 {
				return errors.New("連接埠要在 1～65535")
			}
			portChanged = s.Port != *port
			s.Port = *port
		}
		if *dns != "" {
			d, err := parseDNS(*dns)
			if err != nil {
				return err
			}
			s.DNS = d
		}
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Println("已儲存設定")
	if portChanged {
		_, err = run("", "systemctl", "try-restart", "vpn")
	}
	return err
}

func initState(st Store, args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	host, port, dns := fs.String("host", "", ""), fs.Int("port", 51820, ""), fs.String("dns", "1.1.1.1,1.0.0.1", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := os.Stat(st.path()); err == nil {
		return errors.New("已經初始化過了，修改設定請用 vpnctl set")
	}
	h := strings.ToLower(*host)
	if !validHost(h) {
		return errors.New("連線位址要是 IPv4 或網域")
	}
	d, err := parseDNS(*dns)
	if err != nil {
		return err
	}
	if *port < 1 || *port > 65535 {
		return errors.New("連接埠要在 1～65535")
	}
	priv, pub, err := newKeyPair()
	if err != nil {
		return err
	}
	routes, err := run("", "ip", "-4", "route", "show", "table", "all")
	if err != nil {
		return err
	}
	b := randomBytes(5)
	s := &State{PrivateKey: priv, PublicKey: pub, Host: h, Port: *port, Subnet: freeSubnet(routes),
		Subnet6: fmt.Sprintf("fd%02x:%02x%02x:%02x%02x::/64", b[0], b[1], b[2], b[3], b[4]),
		DNS:     d, MTU: 1380, Location: location(), Devices: []*Device{}}
	return st.save(s)
}

// freeSubnet 選一個 VM 沒在用的網段
func freeSubnet(routes string) string {
	var used []netip.Prefix
	for _, w := range strings.Fields(routes) {
		if p, err := netip.ParsePrefix(w); err == nil && p.Bits() > 0 {
			used = append(used, p)
		}
	}
	for n := 77; n < 200; n++ {
		p := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(n), 0, 0}), 24)
		free := true
		for _, u := range used {
			free = free && !u.Overlaps(p)
		}
		if free {
			return p.String()
		}
	}
	return "10.77.0.0/24"
}

var regions = map[string]string{
	"ap-tokyo-1": "Tokyo", "ap-osaka-1": "Osaka", "ap-seoul-1": "Seoul", "ap-chuncheon-1": "Chuncheon",
	"ap-singapore-1": "Singapore", "ap-singapore-2": "Singapore", "ap-sydney-1": "Sydney", "ap-melbourne-1": "Melbourne",
	"ap-mumbai-1": "Mumbai", "ap-hyderabad-1": "Hyderabad", "us-ashburn-1": "Ashburn", "us-phoenix-1": "Phoenix",
	"us-sanjose-1": "San Jose", "us-chicago-1": "Chicago", "ca-toronto-1": "Toronto", "ca-montreal-1": "Montreal",
	"eu-frankfurt-1": "Frankfurt", "eu-amsterdam-1": "Amsterdam", "eu-paris-1": "Paris", "eu-zurich-1": "Zurich",
	"uk-london-1": "London", "sa-saopaulo-1": "Sao Paulo",
}

// location 問 Oracle 這台 VM 在哪個區域；不是 Oracle 的 VM 就叫 VPN
func location() string {
	req, _ := http.NewRequest("GET", "http://169.254.169.254/opc/v2/instance/", nil)
	req.Header.Set("Authorization", "Bearer Oracle")
	r, err := (&http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err != nil {
		return "VPN"
	}
	defer r.Body.Close()
	var v struct {
		Region string `json:"canonicalRegionName"`
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if r.StatusCode != 200 || json.Unmarshal(b, &v) != nil || v.Region == "" {
		return "VPN"
	}
	if n := regions[v.Region]; n != "" {
		return n
	}
	return filepath.Base(v.Region)
}
