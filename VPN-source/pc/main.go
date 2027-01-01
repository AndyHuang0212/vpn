// VPN — Windows 程式。同一個執行檔有兩種角色：
// 背景服務（SYSTEM 權限，負責通道）和介面（一般權限，用具名管道控制服務）。
package main

import (
	"os"

	"golang.org/x/sys/windows"
)

const version = "1.3.1"

func main() {
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "":
		runUI(true)
	case "tray":
		runUI(false)
	case "updated": // 更新完成後由舊版開啟
		pid := ""
		if len(os.Args) > 2 {
			pid = os.Args[2]
		}
		afterUpdate(pid)
	case "service":
		err = runService()
		if err != nil {
			os.Exit(1)
		}
	case "install":
		sid := ""
		if len(os.Args) > 2 {
			sid = os.Args[2]
		}
		err = install(sid)
	case "uninstall":
		err = uninstall()
	case "up": // 給捷徑、快速鍵用
		_, err = call("connect", nil)
	case "down":
		_, err = call("disconnect", nil)
	case "toggle":
		_, err = toggleVPN()
	default:
		message("用法：VPN.exe [up | down | toggle | tray]", windows.MB_ICONINFORMATION)
	}
	if err != nil {
		message(err.Error(), windows.MB_ICONWARNING)
		os.Exit(1)
	}
}
