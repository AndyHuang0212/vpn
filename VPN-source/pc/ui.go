package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"fyne.io/systray"
	"github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

//go:embed ui.html
var uiHTML string

//go:embed on.ico
var iconOn []byte

//go:embed off.ico
var iconOff []byte

func message(text string, flags uint32) {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString("VPN")
	_, _ = windows.MessageBox(0, t, c, flags|windows.MB_SETFOREGROUND)
}

// ───────── 介面呼叫的功能（ui/index.html 的 native()） ─────────

func native(hwnd win.HWND, method string, args json.RawMessage) (any, error) {
	switch method {
	case "state":
		return uiState()
	case "publicIp":
		return publicIP()
	case "setup":
		return true, elevateSelf("install "+currentSID(), func() bool { v, err := serviceVersion(); return err == nil && v == version })
	case "uninstall":
		setRunAtLogin(false)
		return true, elevateSelf("uninstall", func() bool { _, err := serviceVersion(); return err != nil })
	case "checkUpdate":
		r, err := findUpdate(version)
		if err != nil || r == nil {
			return map[string]string{"version": ""}, err
		}
		return map[string]string{"version": r.Version}, nil
	case "update":
		if err := update(); err != nil {
			return nil, err
		}
		systray.Quit() // 新版已經在等這個程式結束
		return true, nil
	case "pickFile":
		return pickFile(hwnd)
	case "saveFile":
		var in struct{ Name, Text string }
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, err
		}
		return saveFile(hwnd, in.Name, in.Text)
	case "saveSettings":
		var in struct{ AutoConnect bool }
		if json.Unmarshal(args, &in) == nil {
			setRunAtLogin(in.AutoConnect)
		}
	}
	return call(method, args)
}

func serviceVersion() (string, error) {
	b, err := call("state", nil)
	if err != nil {
		return "", err
	}
	var v struct{ Version string }
	return v.Version, json.Unmarshal(b, &v)
}

func uiState() (any, error) {
	b, err := call("state", nil)
	v := map[string]any{}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		// 別的 Windows 帳號裝的：再安裝一次就會加入這個帳號
		err = os.ErrNotExist
	}
	if err != nil {
		return map[string]any{"platform": "windows", "service": "missing", "version": version, "status": "off", "error": "", "since": 0, "rx": 0, "tx": 0,
			"profile": nil, "settings": defaultConfig().Settings}, nil
	}
	v["platform"], v["service"] = "windows", "ok"
	if v["version"] != version {
		v["service"] = "outdated"
	}
	return v, nil
}

func publicIP() (string, error) {
	c := http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, Proxy: http.ProxyFromEnvironment}}
	r, err := c.Get("https://api.ipify.org")
	if err != nil {
		return "", errors.New("查不到目前的 IP")
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 100))
	ip, err := netip.ParseAddr(strings.TrimSpace(string(b)))
	if err != nil {
		return "", errors.New("查不到目前的 IP")
	}
	return ip.String(), nil
}

func elevateSelf(args string, done func() bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return elevate(exe, args, done)
}

// elevate 用系統管理員權限執行 exe，等到 done 成立
func elevate(exe, args string, done func() bool) error {
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	a, _ := windows.UTF16PtrFromString(args)
	if err := windows.ShellExecute(0, verb, file, a, nil, windows.SW_HIDE); err != nil {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return errors.New("已取消")
		}
		return err
	}
	for i := 0; i < 120; i++ {
		time.Sleep(500 * time.Millisecond)
		if done() {
			return nil
		}
	}
	return errors.New("沒有完成，請再試一次")
}

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

// setRunAtLogin 開機自動連線時，登入後也顯示系統匣圖示（連線本身由服務負責）
func setRunAtLogin(on bool) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if on {
		_ = k.SetStringValue("VPN", `"`+filepath.Join(installDir(), "VPN.exe")+`" tray`)
	} else {
		_ = k.DeleteValue("VPN")
	}
}

func fileDialog(hwnd win.HWND, name string, save bool) (string, bool) {
	buf := make([]uint16, 1024)
	copy(buf, windows.StringToUTF16(name))
	var filter []uint16
	for _, s := range []string{"WireGuard 設定檔 (*.conf)", "*.conf", "所有檔案", "*.*"} {
		filter = append(filter, windows.StringToUTF16(s)...)
	}
	filter = append(filter, 0)
	o := win.OPENFILENAME{HwndOwner: hwnd, LpstrFilter: &filter[0], LpstrFile: &buf[0], NMaxFile: uint32(len(buf)), Flags: win.OFN_EXPLORER | win.OFN_NOCHANGEDIR}
	o.LStructSize = uint32(unsafe.Sizeof(o))
	ok := false
	if save {
		o.Flags |= win.OFN_OVERWRITEPROMPT
		o.LpstrDefExt = windows.StringToUTF16Ptr("conf")
		ok = win.GetSaveFileName(&o)
	} else {
		o.Flags |= win.OFN_FILEMUSTEXIST
		ok = win.GetOpenFileName(&o)
	}
	runtime.KeepAlive(filter)
	return windows.UTF16ToString(buf), ok
}

func pickFile(hwnd win.HWND) (string, error) {
	p, ok := fileDialog(hwnd, "", false)
	if !ok {
		return "", nil
	}
	fi, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if fi.Size() > 64<<10 {
		return "", errors.New("這不是 WireGuard 設定檔")
	}
	b, err := os.ReadFile(p)
	return string(b), err
}

func saveFile(hwnd win.HWND, name, text string) (bool, error) {
	p, ok := fileDialog(hwnd, filepath.Base(name), true)
	if !ok {
		return false, nil
	}
	return true, os.WriteFile(p, []byte(text), 0o600)
}

// ───────── 視窗 ─────────

var window struct {
	sync.Mutex
	open bool
	hwnd win.HWND
}

func openWindow() {
	window.Lock()
	defer window.Unlock()
	if window.open {
		if window.hwnd != 0 {
			win.ShowWindow(window.hwnd, win.SW_RESTORE)
			win.SetForegroundWindow(window.hwnd)
		}
		return
	}
	window.open = true
	go windowThread()
}

func systemScale() float64 {
	p := windows.NewLazySystemDLL("user32.dll").NewProc("GetDpiForSystem")
	if p.Find() != nil {
		return 1 // Windows 10 1607 以前
	}
	dpi, _, _ := p.Call()
	return float64(dpi) / 96
}

func windowThread() {
	runtime.LockOSThread() // 視窗和它的訊息迴圈要在同一個執行緒
	defer runtime.UnlockOSThread()
	defer func() { window.Lock(); window.open, window.hwnd = false, 0; window.Unlock() }()
	if v, err := webviewloader.GetInstalledVersion(); err != nil || v == "" {
		message("需要 Microsoft Edge WebView2 執行階段。\n請到 https://go.microsoft.com/fwlink/p/?LinkId=2124703 下載安裝後再開啟。", windows.MB_ICONWARNING)
		return
	}
	cache, _ := os.UserCacheDir()
	scale := systemScale()
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath: filepath.Join(cache, "VPN"), AutoFocus: true,
		WindowOptions: webview2.WindowOptions{Title: "VPN", Width: uint(440 * scale), Height: uint(700 * scale), IconId: 1, Center: true},
	})
	if w == nil {
		message("無法開啟視窗，請更新 Microsoft Edge WebView2 後再試。", windows.MB_ICONWARNING)
		return
	}
	hwnd := win.HWND(uintptr(w.Window()))
	window.Lock()
	window.hwnd = hwnd
	window.Unlock()
	win.SetForegroundWindow(hwnd)
	_ = w.Bind("nativeCall", func(id int, method, args string) {
		go func() {
			v, err := native(hwnd, method, json.RawMessage(args))
			b := []byte("null")
			if err == nil {
				b, err = json.Marshal(v)
			}
			if err != nil {
				b, _ = json.Marshal(err.Error())
			}
			js := fmt.Sprintf("__reply(%d,%t,%s)", id, err == nil, b)
			w.Dispatch(func() { w.Eval(js) })
		}()
	})
	w.SetHtml(uiHTML)
	w.Run()
}

// ───────── 系統匣 ─────────

// runUI 只會有一個程式在執行；再點一次圖示就叫出原本的視窗
func runUI(showWindow bool) {
	name, _ := windows.UTF16PtrFromString(`Local\VPN-show-window`)
	ev, err := windows.CreateEvent(nil, 0, 0, name)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if showWindow {
			_ = windows.SetEvent(ev)
		}
		return
	}
	go func() {
		for {
			if s, err := windows.WaitForSingleObject(ev, windows.INFINITE); err != nil || s != windows.WAIT_OBJECT_0 {
				return
			}
			openWindow()
		}
	}()
	systray.Run(func() {
		systray.SetIcon(iconOff)
		systray.SetTooltip("VPN")
		systray.SetOnTapped(openWindow)
		toggle := systray.AddMenuItem("開啟 VPN", "")
		open := systray.AddMenuItem("開啟視窗", "")
		systray.AddSeparator()
		quit := systray.AddMenuItem("結束（不會中斷 VPN）", "")
		if showWindow {
			openWindow()
		}
		go func() {
			last := ""
			tick := time.NewTicker(time.Second)
			for {
				select {
				case <-toggle.ClickedCh:
					if _, err := toggleVPN(); err != nil {
						openWindow() // 還沒安裝或還沒匯入設定
					}
				case <-open.ClickedCh:
					openWindow()
				case <-quit.ClickedCh:
					systray.Quit()
					return
				case <-tick.C:
				}
				st := currentStatus()
				if st == last {
					continue
				}
				last = st
				tip, icon, item := "VPN：未連線", iconOff, "開啟 VPN"
				switch st {
				case "on":
					tip, icon, item = "VPN：已連線", iconOn, "關閉 VPN"
				case "connecting", "retrying":
					tip, item = "VPN：連線中…", "關閉 VPN"
				}
				systray.SetTooltip(tip)
				systray.SetIcon(icon)
				toggle.SetTitle(item)
			}
		}()
	}, func() {})
}

func currentStatus() string {
	b, err := call("state", nil)
	if err != nil {
		return "off"
	}
	var v struct{ Status string }
	_ = json.Unmarshal(b, &v)
	return v.Status
}

func toggleVPN() (string, error) {
	m := "connect"
	if currentStatus() != "off" {
		m = "disconnect"
	}
	_, err := call(m, nil)
	return m, err
}
