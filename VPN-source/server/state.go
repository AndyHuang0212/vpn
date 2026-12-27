package main

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Device 是一台可以連線的裝置。私密金鑰只在新增（或重新產生）時交給裝置，伺服器不保存。
type Device struct {
	ID        int       `json:"id"` // 等於 IP 的最後一碼
	Name      string    `json:"name"`
	PublicKey string    `json:"publicKey"`
	PSK       string    `json:"psk"`
	Admin     bool      `json:"admin"`
	Enabled   bool      `json:"enabled"`
	Created   time.Time `json:"created"`
}

type State struct {
	PrivateKey string    `json:"privateKey"`
	PublicKey  string    `json:"publicKey"`
	Host       string    `json:"host"` // 裝置要連的公用 IP 或網域
	Port       int       `json:"port"`
	Subnet     string    `json:"subnet"`  // 例如 10.77.0.0/24
	Subnet6    string    `json:"subnet6"` // 例如 fd12:3456:789a::/64
	DNS        []string  `json:"dns"`
	MTU        int       `json:"mtu"`
	Location   string    `json:"location"`
	Devices    []*Device `json:"devices"`
}

var (
	errNotFound = errors.New("找不到這個裝置")
	nameRe      = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_-]{0,31}$`)
	hostRe      = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,}$`)
)

func newKeyPair() (priv, pub string, err error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	b := base64.StdEncoding
	return b.EncodeToString(k.Bytes()), b.EncodeToString(k.PublicKey().Bytes()), nil
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// apiToken 由裝置的預先共用金鑰算出，只有匯入設定的 App 算得出來；
// 同一台電腦上的網頁或其他程式就算連得到管理 API 也通不過驗證。
func apiToken(psk string) string {
	raw, _ := base64.StdEncoding.DecodeString(psk)
	m := hmac.New(sha256.New, raw)
	m.Write([]byte("vpn-api-v1"))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s *State) prefix4() netip.Prefix { return netip.MustParsePrefix(s.Subnet) }
func (s *State) prefix6() netip.Prefix { return netip.MustParsePrefix(s.Subnet6) }

func (s *State) ip4(id int) netip.Addr {
	b := s.prefix4().Addr().As4()
	b[3] = byte(id)
	return netip.AddrFrom4(b)
}

func (s *State) ip6(id int) netip.Addr {
	b := s.prefix6().Addr().As16()
	b[15] = byte(id)
	return netip.AddrFrom16(b)
}

func (s *State) find(key string) *Device {
	for _, d := range s.Devices {
		if d.Name == key {
			return d
		}
	}
	return nil
}

func (s *State) byID(id int) *Device {
	for _, d := range s.Devices {
		if d.ID == id {
			return d
		}
	}
	return nil
}

func (s *State) checkName(name string, skip *Device) error {
	if !nameRe.MatchString(name) {
		return errors.New("裝置名稱只能用中英文、數字、- 和 _，最多 32 個字")
	}
	for _, d := range s.Devices {
		if d != skip && strings.EqualFold(d.Name, name) {
			return fmt.Errorf("已經有叫 %s 的裝置", d.Name)
		}
	}
	return nil
}

func (s *State) add(name string, admin bool) (*Device, string, error) {
	if err := s.checkName(name, nil); err != nil {
		return nil, "", err
	}
	for id := 2; id < 255; id++ {
		if s.byID(id) == nil {
			d := &Device{ID: id, Name: name, Admin: admin, Enabled: true, Created: time.Now().UTC().Truncate(time.Second)}
			priv, err := d.rekey()
			if err != nil {
				return nil, "", err
			}
			s.Devices = append(s.Devices, d)
			return d, priv, nil
		}
	}
	return nil, "", errors.New("裝置數量已達上限（253 台）")
}

func (d *Device) rekey() (string, error) {
	priv, pub, err := newKeyPair()
	if err != nil {
		return "", err
	}
	d.PublicKey = pub
	d.PSK = base64.StdEncoding.EncodeToString(randomBytes(32))
	return priv, nil
}

func (s *State) remove(d *Device) {
	for i, x := range s.Devices {
		if x == d {
			s.Devices = append(s.Devices[:i], s.Devices[i+1:]...)
			return
		}
	}
}

// clientConf 是標準的 WireGuard 設定檔，官方 App 也能用；# VPN 那一行只給自製 App 顯示名稱
func (s *State) clientConf(d *Device, priv string) string {
	return fmt.Sprintf(`# VPN = %s
[Interface]
PrivateKey = %s
Address = %s/32, %s/128
DNS = %s
MTU = %d

[Peer]
PublicKey = %s
PresharedKey = %s
AllowedIPs = 0.0.0.0/0, ::/0
Endpoint = %s:%d
PersistentKeepalive = 25
`, s.Location, priv, s.ip4(d.ID), s.ip6(d.ID), strings.Join(s.DNS, ", "), s.MTU, s.PublicKey, d.PSK, s.Host, s.Port)
}

// serverConf 給 wg syncconf 用；停用的裝置不列出來，會立刻斷線
func (s *State) serverConf() string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Interface]\nPrivateKey = %s\nListenPort = %d\n", s.PrivateKey, s.Port)
	for _, d := range s.Devices {
		if d.Enabled {
			fmt.Fprintf(&b, "\n[Peer]\nPublicKey = %s\nPresharedKey = %s\nAllowedIPs = %s/32, %s/128\n",
				d.PublicKey, d.PSK, s.ip4(d.ID), s.ip6(d.ID))
		}
	}
	return b.String()
}

// confFile 是下載時的檔名：官方 WireGuard 只接受 15 個以內的英數字
func confFile(d *Device) string {
	ok := len(d.Name) <= 15
	for _, r := range d.Name {
		ok = ok && r < 128
	}
	if ok {
		return d.Name + ".conf"
	}
	return "vpn-" + strconv.Itoa(d.ID) + ".conf"
}

func validHost(h string) bool {
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Is4()
	}
	return len(h) <= 253 && hostRe.MatchString(h)
}

func parseDNS(v string) ([]string, error) {
	var res []string
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' }) {
		ip, err := netip.ParseAddr(f)
		if err != nil || !ip.Is4() {
			return nil, fmt.Errorf("DNS 要填 IPv4 位址：%s", f)
		}
		res = append(res, ip.String())
	}
	if len(res) == 0 {
		return nil, errors.New("至少要一個 DNS")
	}
	return res, nil
}

// ───────── 讀寫 ─────────

type Store struct{ dir string }

func (st Store) path() string { return filepath.Join(st.dir, "state.json") }

func (st Store) load() (*State, error) {
	b, err := os.ReadFile(st.path())
	if err != nil {
		return nil, err
	}
	s := &State{}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("%s 損壞：%w", st.path(), err)
	}
	return s, nil
}

func (st Store) save(s *State) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(st.dir, "state.json", append(b, '\n'))
}

// writeFile 先寫暫存檔再換上去，中途斷電也不會留下寫一半的檔案
func writeFile(dir, name string, b []byte) error {
	f, err := os.CreateTemp(dir, name+"-*.tmp") // 權限 600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = matchOwner(dir, f.Name()) // root 執行指令時，檔案仍要讓服務帳號讀得到
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

// update 鎖住設定、修改、存檔再套用到 WireGuard；指令和管理 API 都走這裡，同時執行也不會互相蓋掉。
// 套用失敗會換回原本的設定。
func (st Store) update(apply func(*State) error, fn func(*State) error) error {
	unlock, err := lockFile(filepath.Join(st.dir, "lock"), st.dir)
	if err != nil {
		return err
	}
	defer unlock()
	s, err := st.load()
	if err != nil {
		return err
	}
	old, _ := json.Marshal(s)
	if err := fn(s); err != nil {
		return err
	}
	if err := st.save(s); err != nil {
		return err
	}
	if err := apply(s); err != nil {
		prev := &State{}
		if json.Unmarshal(old, prev) == nil && st.save(prev) == nil {
			_ = apply(prev)
		}
		return err
	}
	return nil
}
