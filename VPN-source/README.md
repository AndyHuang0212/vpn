# VPN — 原始碼

| 資料夾 | 內容 | 結果 |
|---|---|---|
| `ui/` | PC 和 Android 共用的介面（單一 `index.html`） | 內嵌到兩個 App |
| `server/` | Go：管理指令 `vpnctl`、管理 API | `web/vpn/vpnctl-linux-*` |
| `pc/` | Go：Windows 背景服務、視窗、系統匣 | `VPN-PC/VPN.exe` |
| `android/` | Java：Android App | `VPN-Android/VPN.apk` |
| `icons/` | 產生所有圖示（`go run main.go`） | `pc/*.ico`、`android/.../mipmap-*` |

安裝腳本直接放在 `web/vpn/install.sh`，沒有另一份。

## 編譯

在 Windows 上執行：

```powershell
powershell -ExecutionPolicy Bypass -File build.ps1              # 全部
powershell -ExecutionPolicy Bypass -File build.ps1 -Only pc     # 只編譯 pc、server 或 android
```

它會先跑測試，再把結果放到對應的資料夾。需要 Go（版本看 `go.mod`）；Android 版另外需要 JDK 17 以上和 Android SDK（platform 36），並設定環境變數 `JAVA_HOME`、`ANDROID_HOME`。

`pc/rsrc_windows_amd64.syso` 是圖示與版本資訊，改過 `res.rc`、`app.manifest` 或圖示後重新產生：

```bash
cd pc
windres --target=pe-x86-64 -O coff res.rc rsrc_windows_amd64.syso
```

### Android 簽章

APK 要用同一把金鑰簽章，才能直接更新已安裝的版本。金鑰不在這個專案裡：`signing.properties`（`storeFile`、`alias`、`password` 三行）預設讀專案旁邊的 `private/vpn-signing/`，也可以用環境變數 `VPN_SIGNING` 指定；找不到就改用除錯金鑰。

## 改版本號

`server/main.go`、`pc/main.go`、`pc/res.rc`、`pc/app.manifest`、`android/app/build.gradle`（`versionCode` 也要增加），再重新產生 `syso` 並編譯。每個 Release 都要這樣做：App 比對標籤和內建版本，附上舊版的檔案會一直提示更新。PC 程式和背景服務的版本不同時，App 會提示更新服務。

## 測試

| 測試 | 指令 |
|---|---|
| 分流計算 | `node --test ui/routes.test.js` |
| 伺服器、PC、Android | `build.ps1` 會自動執行 |
| Windows 實機（要先安裝服務） | 設定 `VPN_E2E_CONF` 後，在 `pc` 執行 `go test -run TestE2E -v .`，說明在 `e2e_test.go` |

## 設計

- **設定檔**是標準 WireGuard 格式，第一行的 `# VPN = Tokyo` 只給 App 顯示名稱。
- **管理 API** 只聽 VPN 內部的 `10.77.0.1:8778`（網段和 VM 衝突時會自動換）。用來源 IP（WireGuard 保證不能偽造）加上由預先共用金鑰算出的 token 驗證，並拒絕瀏覽器的跨站請求。token 的算法在 `server/state.go`、`pc/conf.go`、`android/.../Vpn.java`，三邊要一致。
- **分流**由 `ui/index.html` 的 `buildRoutes` 算出要走 VPN 的網段，兩個 App 直接套用。
- **阻擋內容**要用的 DNS 在 `ui/index.html` 的 `FILTERS`，連線時取代設定檔裡的 DNS，和伺服器無關。
- **App 內更新**查 GitHub 最新的 Release（`pc/update.go`、`android/.../Updater.java`），所以標籤要是 `vX.Y.Z`，附檔要叫 `VPN.exe`、`VPN.apk`。下載後核對 GitHub 提供的 SHA-256；APK 另外由 Android 核對簽章，`VPN.exe` 沒有簽章。改到自己的專案發布時，兩個檔案裡的網址也要改。
- **伺服器**的防火牆規則都放在 `VPN-` 開頭的鏈，服務停止時移除。管理 API 用沒有登入權限的 `vpn` 帳號執行，只保留網路管理權限。
- **每月用量上限**（`server/quota.go`）由 `vpn-quota.timer` 每 5 分鐘用 root 執行 `vpnctl quota check`，累加 `vpn0` 介面的流量。資料在只有 root 能讀寫的 `/var/lib/vpn-quota`，管理 API 改不到。
- **Windows** 的背景服務用 SYSTEM 權限，程式和設定在 `C:\Program Files\VPN`，一般程式改不了；介面用具名管道控制它，只有安裝時的 Windows 帳號能用。斷線保護和 DNS 防外洩用 Windows 篩選平台，服務結束時規則自動消失。
