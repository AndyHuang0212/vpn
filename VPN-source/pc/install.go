package main

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

//go:embed wintun/wintun.dll
var wintunDLL []byte

func installDir() string {
	p, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		p = `C:\Program Files`
	}
	return filepath.Join(p, "VPN")
}

func dataDir() string { return filepath.Join(installDir(), "data") }

func shortcut() string {
	p, err := windows.KnownFolderPath(windows.FOLDERID_CommonPrograms, 0)
	if err != nil {
		return ""
	}
	return filepath.Join(p, "VPN.lnk")
}

func currentSID() string {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	return u.User.Sid.String()
}

// install 要用系統管理員權限執行。程式放進 Program Files，一般程式改不了它，
// 服務（SYSTEM 權限）才不會執行到被換掉的檔案。
func install(sid string) error {
	if _, err := windows.StringToSid(sid); err != nil {
		return errors.New("缺少使用者 SID")
	}
	dir, data := installDir(), dataDir()
	if err := os.MkdirAll(data, 0o755); err != nil {
		return err
	}
	// 設定含私密金鑰：只有 SYSTEM 和 Administrators 能讀
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(data, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if s, err := m.OpenService(serviceName); err == nil {
		err = stopService(s)
		s.Close()
		if err != nil {
			return err
		}
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	exe := filepath.Join(dir, "VPN.exe")
	if !strings.EqualFold(self, exe) {
		if err := replaceFile(exe, func(w io.Writer) error {
			f, err := os.Open(self)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = io.Copy(w, f)
			return err
		}); err != nil {
			return err
		}
	}
	if err := replaceFile(filepath.Join(dir, "wintun.dll"), func(w io.Writer) error { _, err := w.Write(wintunDLL); return err }); err != nil {
		return err
	}
	cfg, err := loadConfig(data)
	if err != nil {
		cfg = defaultConfig()
	}
	if !slices.Contains(cfg.Users, sid) {
		cfg.Users = append(cfg.Users, sid)
	}
	if err := cfg.save(data); err != nil {
		return err
	}
	s, err := m.OpenService(serviceName)
	if err != nil {
		s, err = m.CreateService(serviceName, exe, mgr.Config{
			DisplayName: "VPN", Description: "建立 VPN 連線（WireGuard）。停用後 VPN 程式無法連線。",
			StartType: mgr.StartAutomatic, Dependencies: []string{"Nsi", "TcpIp"},
		}, "service")
		if err != nil {
			return err
		}
	}
	defer s.Close()
	_ = s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 2 * time.Second}, {Type: mgr.ServiceRestart, Delay: 5 * time.Second}, {Type: mgr.ServiceRestart, Delay: 30 * time.Second}}, 3600)
	if err := s.Start(); err != nil {
		return err
	}
	if l := shortcut(); l != "" { // 開始功能表捷徑；失敗不影響使用
		q := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }
		c := exec.Command("powershell", "-NoProfile", "-Command", fmt.Sprintf("$s=(New-Object -ComObject WScript.Shell).CreateShortcut(%s);$s.TargetPath=%s;$s.Save()", q(l), q(exe)))
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		_ = c.Run()
	}
	return nil
}

// replaceFile 換掉檔案；舊檔正在執行時先改名，下次開機再刪
func replaceFile(path string, write func(io.Writer) error) error {
	tmp := path + ".new"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	err = write(f)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if os.Rename(tmp, path) == nil {
		return nil
	}
	old := fmt.Sprintf("%s.%d.old", path, time.Now().UnixNano())
	if err := os.Rename(path, old); err != nil {
		return err
	}
	removeLater(old)
	return os.Rename(tmp, path)
}

func removeLater(path string) {
	if os.Remove(path) == nil {
		return
	}
	if p, err := windows.UTF16PtrFromString(path); err == nil {
		_ = windows.MoveFileEx(p, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
	}
}

func stopService(s *mgr.Service) error {
	st, err := s.Control(svc.Stop)
	if errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
		return nil
	}
	if err != nil {
		return err
	}
	for i := 0; i < 100 && st.State != svc.Stopped; i++ {
		time.Sleep(200 * time.Millisecond)
		if st, err = s.Query(); err != nil {
			return err
		}
	}
	if st.State != svc.Stopped {
		return errors.New("VPN 服務停不下來，請重新開機後再試")
	}
	time.Sleep(300 * time.Millisecond) // 等程式真的結束，檔案才能換
	return nil
}

func uninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if s, err := m.OpenService(serviceName); err == nil {
		defer s.Close()
		if err := stopService(s); err != nil {
			return err
		}
		if err := s.Delete(); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(dataDir()); err != nil {
		return err
	}
	if l := shortcut(); l != "" {
		_ = os.Remove(l)
	}
	files, _ := filepath.Glob(filepath.Join(installDir(), "*"))
	for _, f := range files {
		removeLater(f)
	}
	removeLater(installDir())
	return nil
}
