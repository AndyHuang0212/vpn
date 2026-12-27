VPN — VM 安裝檔

完整步驟請看 https://github.com/AndyHuang0212/vpn 的 README.md。
搭配 Oracle VM 管理工具（oracle-vm）時，vm 按 v 安裝和管理。簡要：

1. Oracle 安全清單新增一條輸入規則：來源 0.0.0.0/0 · UDP（不是 TCP）· 目的地連接埠 51820
2. 把這個 vpn 資料夾放進 vm.bat 旁邊的 web 資料夾（web\vpn），點兩下 vm.bat 選 4 上傳
3. 開 vm 按 v：設定連線位址、連接埠、DNS（大部分按 Enter 就好）和第一台裝置
4. 手機掃描 QR code；電腦下載設定檔後，在 VPN.exe 匯入

管理：vm 按 v（新增、停用、刪除裝置，重新產生設定），或在管理員裝置的 App 裡管理
      指令版：sudo vpnctl help
用量：預設每月 5000 GB 時通知、8000 GB 時停用，下個月自動恢復；vm 按 v 可以查看和調整
位置：安裝檔 ~/web/vpn，程式 /usr/local/bin/vpnctl，設定 /var/lib/vpn（含金鑰，只有 root 和服務能讀）
更新：新版 vpn 資料夾放回 web\vpn，vm.bat 選 4，會自動更新並沿用設定
移除：vm 按 v → 移除 VPN，或 sudo bash install.sh --uninstall

不使用 oracle-vm 時：把整個資料夾上傳到 VM，在資料夾裡執行 sudo bash install.sh（更新加 --update）
