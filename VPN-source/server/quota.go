package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// 每月用量上限：vpn-quota.timer 每 5 分鐘用 root 執行 vpnctl quota check。
// 資料放在只有 root 能碰的資料夾，對外的管理 API（vpn 帳號）改不到。
const quotaDir = "/var/lib/vpn-quota"

type Quota struct {
	WarnGB  int64  `json:"warnGB"`
	StopGB  int64  `json:"stopGB"` // 0 = 不限制
	Webhook string `json:"webhook"`
	Month   string `json:"month"` // UTC，例如 2026-12
	Used    int64  `json:"used"`  // 本月位元組（上傳加下載）
	Last    int64  `json:"last"`  // 上次看到的介面計數器
	Warned  bool   `json:"warned"`
	Stopped bool   `json:"stopped"` // 被用量上限停用，不是使用者自己停的
	Pending string `json:"pending"` // 還沒送出的通知
}

func (q *Quota) gb() int64 { return q.Used >> 30 }

// count 累加用量；VPN 重新啟動後介面計數器會歸零
func (q *Quota) count(month string, cur int64) {
	if q.Month != month {
		q.Month, q.Used, q.Warned = month, 0, false
	}
	if cur >= q.Last {
		q.Used += cur - q.Last
	} else {
		q.Used += cur
	}
	q.Last = cur
}

// enforce 依用量停用或恢復 VPN；systemctl 失敗時不記錄，下次再試
func (q *Quota) enforce(systemctl func(action string) error) error {
	if q.StopGB > 0 && q.gb() >= q.StopGB {
		if err := systemctl("stop"); err != nil {
			return err
		}
		if !q.Stopped {
			q.Pending = fmt.Sprintf("VPN 本月已用 %d GB，達到上限，已停用。下個月自動恢復", q.gb())
		}
		q.Stopped, q.Warned = true, true
		return nil
	}
	if q.Stopped {
		if err := systemctl("start"); err != nil {
			return err
		}
		q.Stopped, q.Pending = false, "VPN 已恢復"
	}
	if q.StopGB > 0 && !q.Warned && q.gb() >= q.WarnGB {
		q.Warned, q.Pending = true, fmt.Sprintf("VPN 本月已用 %d GB，到 %d GB 會停用", q.gb(), q.StopGB)
	}
	return nil
}

func (q *Quota) setLimits(args []string) error {
	if len(args) == 1 && args[0] == "0" {
		q.WarnGB, q.StopGB, q.Warned = 0, 0, false
		return nil
	}
	if len(args) != 2 {
		return errors.New("要輸入兩個數字：通知和停用的 GB 數，例如 5000 8000（只輸入 0 = 不限制）")
	}
	warn, err1 := strconv.ParseInt(args[0], 10, 64)
	stop, err2 := strconv.ParseInt(args[1], 10, 64)
	if err1 != nil || err2 != nil || warn < 1 || stop <= warn || stop > 1_000_000 {
		return errors.New("GB 數要是正整數，而且停用要大於通知，例如 5000 8000")
	}
	if stop <= q.gb() {
		return fmt.Errorf("本月已用 %d GB，停用的 GB 數要比它大，否則會立刻斷線", q.gb())
	}
	q.WarnGB, q.StopGB, q.Warned = warn, stop, q.gb() >= warn
	return nil
}

func (q *Quota) summary() string {
	if q.Stopped {
		return fmt.Sprintf("本月已用 %d GB，達到上限，已停用", q.gb())
	}
	if q.StopGB == 0 {
		return fmt.Sprintf("本月已用 %s，沒有上限", size(q.Used))
	}
	return fmt.Sprintf("本月已用 %s／%d GB", size(q.Used), q.StopGB)
}

func (q *Quota) print() {
	fmt.Printf("本月用量 ：%s（%s，以 UTC 計算月份）\n", size(q.Used), q.Month)
	if q.StopGB == 0 {
		fmt.Println("用量上限 ：不限制")
	} else {
		fmt.Printf("用量上限 ：%d GB 時通知，%d GB 時停用 VPN，下個月自動恢復\n", q.WarnGB, q.StopGB)
	}
	hook := "沒有設定"
	if q.Webhook != "" {
		hook = "已設定"
	}
	fmt.Printf("Discord  ：%s\n", hook)
	if q.Stopped {
		fmt.Println("\nVPN 已被用量上限停用。要繼續使用，請調高上限。")
	}
}

func validWebhook(v string) bool {
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" || u.User != nil || !strings.HasPrefix(u.Path, "/api/webhooks/") {
		return false
	}
	h := u.Host
	return h == "discord.com" || h == "discordapp.com" || strings.HasSuffix(h, ".discord.com")
}

// sendWebhook 的錯誤訊息不能帶網址：拿到網址的人就能在頻道發訊息
func sendWebhook(hook, text string) error {
	b, _ := json.Marshal(map[string]string{"content": text})
	req, err := http.NewRequest("POST", hook, bytes.NewReader(b))
	if err != nil {
		return errors.New("Discord 通知網址不對")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "DiscordBot (https://github.com/AndyHuang0212/vpn, "+version+")")
	r, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return errors.New("連不到 Discord")
	}
	r.Body.Close()
	if r.StatusCode/100 != 2 {
		return fmt.Errorf("Discord 沒有接受通知（%d）", r.StatusCode)
	}
	return nil
}

// ───────── 讀寫 ─────────

type quotaStore struct{ dir string }

func (st quotaStore) load() (*Quota, error) {
	q := &Quota{WarnGB: 5000, StopGB: 8000}
	b, err := os.ReadFile(filepath.Join(st.dir, "quota.json"))
	if errors.Is(err, os.ErrNotExist) {
		return q, nil
	}
	if err == nil {
		err = json.Unmarshal(b, q)
	}
	return q, err
}

func (st quotaStore) save(q *Quota) error {
	b, err := json.MarshalIndent(q, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(st.dir, "quota.json", append(b, '\n'))
}

// update 先補上到目前為止的用量再執行 fn；fn 失敗時仍會存下用量，所以 fn 失敗前不能改 q
func (st quotaStore) update(fn func(q *Quota) error) error {
	if err := os.MkdirAll(st.dir, 0o700); err != nil {
		return err
	}
	unlock, err := lockFile(filepath.Join(st.dir, "lock"), st.dir)
	if err != nil {
		return err
	}
	defer unlock()
	q, err := st.load()
	if err != nil {
		return err
	}
	q.count(quotaMonth(), ifaceBytes())
	err = fn(q)
	return errors.Join(err, st.save(q))
}

func quotaMonth() string { return time.Now().UTC().Format("2006-01") }

func ifaceBytes() (n int64) {
	for _, f := range []string{"rx_bytes", "tx_bytes"} {
		b, _ := os.ReadFile("/sys/class/net/" + iface + "/statistics/" + f)
		v, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		n += v
	}
	return n
}

// currentQuota 只看不存
func currentQuota() (*Quota, error) {
	q, err := quotaStore{quotaDir}.load()
	if err == nil {
		q.count(quotaMonth(), ifaceBytes())
	}
	return q, err
}

// importLegacy 接手 README 之前教的手動安裝版（名稱=值 的文字檔）
func (q *Quota) importLegacy(conf, state string) {
	v := map[string]string{}
	for _, l := range strings.Split(conf+"\n"+state, "\n") {
		if k, x, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			v[k] = strings.Trim(x, `"'`)
		}
	}
	num := func(k string) int64 { n, _ := strconv.ParseInt(v[k], 10, 64); return max(n, 0) }
	if v["month"] != "" {
		q.Month, q.Used, q.Last, q.Stopped = v["month"], num("used"), num("last"), v["stopped"] == "1"
	}
	if w, s := num("WARN_GB"), num("STOP_GB"); w > 0 && s > w {
		q.WarnGB, q.StopGB = w, s
	}
	if validWebhook(v["WEBHOOK"]) {
		q.Webhook = v["WEBHOOK"]
	}
	q.Warned = q.gb() >= q.WarnGB
}

// ───────── 指令 ─────────

func quotaCheck(q *Quota) error {
	err := q.enforce(func(action string) error {
		_, err := run("", "systemctl", action, "vpn")
		return err
	})
	if q.Pending != "" {
		fmt.Println(q.Pending)
		if q.Webhook != "" {
			if e := sendWebhook(q.Webhook, q.Pending); e != nil {
				return errors.Join(err, e) // 留著下次再送
			}
		}
		q.Pending = ""
	}
	return err
}

func quotaCommand(args []string) error {
	st := quotaStore{quotaDir}
	cmd := ""
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "":
		q, err := currentQuota()
		if err == nil {
			q.print()
		}
		return err
	case "check": // vpn-quota.timer 用
		return st.update(quotaCheck)
	case "init": // install.sh 用
		if _, err := os.Stat(filepath.Join(st.dir, "quota.json")); err == nil {
			return nil
		}
		conf, _ := os.ReadFile("/etc/vpn-quota.conf")
		state, _ := os.ReadFile(filepath.Join(st.dir, "state"))
		q, err := st.load()
		if err != nil {
			return err
		}
		q.importLegacy(string(conf), string(state))
		if err := os.MkdirAll(st.dir, 0o700); err != nil {
			return err
		}
		return st.save(q)
	case "set":
		err := st.update(func(q *Quota) error {
			if err := q.setLimits(args); err != nil {
				return err
			}
			return quotaCheck(q)
		})
		if err != nil {
			return err
		}
		return quotaCommand(nil)
	case "webhook":
		return quotaWebhook(st)
	}
	return errors.New("用法：vpnctl quota ｜ quota set 5000 8000 ｜ quota set 0 ｜ quota webhook")
}

// quotaWebhook 用輸入的，不放在指令參數：參數會被其他帳號和 sudo 的紀錄看到
func quotaWebhook(st quotaStore) error {
	fmt.Println("Discord 頻道設定 → 整合 → Webhook → 新增，複製網址後貼在這裡。")
	fmt.Print("Webhook 網址（輸入 off 關閉通知，直接按 Enter 取消）：")
	line, err := bufio.NewReader(io.LimitReader(os.Stdin, 4096)).ReadString('\n')
	if err != nil && err != io.EOF {
		return err
	}
	v := strings.TrimSpace(line)
	switch {
	case v == "":
		fmt.Println("沒有變更")
		return nil
	case strings.EqualFold(v, "off"):
		v = ""
	case !validWebhook(v):
		return errors.New("這不是 Discord 的 Webhook 網址")
	default:
		if err := sendWebhook(v, "VPN 用量通知已設定"); err != nil {
			return err
		}
	}
	if err := st.update(func(q *Quota) error { q.Webhook = v; return nil }); err != nil {
		return err
	}
	if v == "" {
		fmt.Println("已關閉 Discord 通知")
	} else {
		fmt.Println("已設定，並送出一則測試通知")
	}
	return nil
}
