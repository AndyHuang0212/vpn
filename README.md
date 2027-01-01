# 自架 VPN

繁體中文 | [English](README.en.md)

用自己的 Oracle Cloud VM（例如東京）架設 VPN，在 Windows 和 Android 上一鍵開關，並在 App 裡管理所有裝置。底層是 [WireGuard](https://www.wireguard.com)，iPhone、Mac、Linux 可以用官方 WireGuard App。

> 文件中的 `203.0.113.10`、`vpn.example.com` 都是範例，請換成你自己的 IP 和網域。

## 目錄

- [包含的檔案](#包含的檔案)
- [快速開始](#快速開始)
- [電腦與手機 App](#電腦與手機-app)
- [管理裝置](#管理裝置)
- [管理伺服器](#管理伺服器)
- [自行編譯](#自行編譯)
- [疑難排解](#疑難排解)
- [安全注意事項](#安全注意事項)
- [授權](#授權)
- [第三方軟體](#第三方軟體)

## 包含的檔案

| 資料夾 | 用途 |
|---|---|
| `VPN-PC/` | Windows 10 / 11 程式（x64） |
| `VPN-Android/` | Android 8 以上的 APK |
| `web/vpn/` | VM 安裝檔（Ubuntu 22.04 / 24.04，ARM64 / x86-64） |
| `VPN-source/` | 原始碼與編譯方式 |

## 快速開始

### 1. 開放連接埠

Oracle Cloud → 網路 → 虛擬雲端網路 → VCN → 安全清單 → Default Security List，新增輸入規則：

| 欄位 | 填入 |
|---|---|
| 來源 CIDR | `0.0.0.0/0` |
| IP 協定 | **UDP**（不是 TCP） |
| 來源連接埠 | 留空 |
| 目的地連接埠 | `51820` |

VM 內的防火牆由安裝程式設定。不需要網域。

### 2. 安裝到 VM

搭配 [oracle-vm](https://github.com/AndyHuang0212/oracle-vm) 管理工具：

1. 把 `web/vpn` 資料夾放到 `vm.bat` 旁邊的 `web/vpn`。
2. 執行 `vm.bat` 選 `4` 上傳。
3. 再選 `1` 開啟 `vm`，按 `v`，照畫面設定。大部分直接按 Enter 就好。
4. 最後會建立第一台裝置（管理員），顯示 QR code，並可以把設定檔下載到電腦。

不使用 oracle-vm 時，把 `web/vpn` 整個資料夾上傳到 VM，在資料夾裡執行：

```bash
sudo bash install.sh
```

### 3. 連線

在電腦或手機開啟 App，匯入剛才的設定檔或掃描 QR code，按下圓形按鈕。「目前 IP」變成 VM 的 IP 就完成了。

其他裝置用管理員裝置的 App 新增：「裝置」→ 輸入名稱 → 新增，再用新裝置掃描 QR code。**每台裝置要用自己的設定**，不能共用。

## 電腦與手機 App

| 功能 | Windows | Android |
|---|---|---|
| 一鍵開關 | 視窗或右下角圖示選單 | App 或下拉快速設定的「VPN」磁磚 |
| 目前 IP、延遲、流量 | 有 | 有 |
| 裝置管理（管理員） | 有 | 有 |
| 開機自動連線 | 有，不用登入就會連 | 有 |
| 斷線保護 | 內建，預設開啟 | 用 Android 系統的「封鎖沒有使用 VPN 的連線」 |
| 區域網路、指定 IP 不走 VPN | 有 | 有 |
| 指定 App 不走 VPN | 沒有 | 有 |
| 阻擋廣告或惡意網站（選用） | 有 | 有 |
| App 內更新（v1.3.0 起） | 有 | 有 |

> 斷線保護開著時，VPN 中斷會擋住所有上網；自己按關閉則恢復一般上網。

### 阻擋廣告或惡意網站

在「設定」→「阻擋內容」選擇，預設不阻擋。每台裝置各自設定，不用更新 VM。

| 選項 | 使用的 DNS |
|---|---|
| 不阻擋 | 設定檔裡的 DNS |
| 廣告、追蹤與釣魚網站 | AdGuard（`94.140.14.14`、`94.140.15.15`） |
| 只擋惡意網站 | Cloudflare（`1.1.1.2`、`1.0.0.2`） |

- 原理是讓廣告或惡意網域查不到 IP，所以擋不掉和內容同網域的廣告（例如 YouTube），也不能取代防毒軟體。
- 瀏覽器的「安全 DNS」或 Android 的「私人 DNS」如果指定了其他業者，阻擋會失效，請改回自動或關閉。
- 不走 VPN 的 App 不會被阻擋。
- iPhone、Mac、Linux 可以在 WireGuard App 裡把 DNS 改成上表的位址。
- 想擋 YouTube 廣告，可以在瀏覽器裡擋，例如 Firefox 加 uBlock Origin，能和 VPN 同時使用。

### 更新 App

有新版時，App 上方會顯示「有新版本」，按「更新」就會自動下載並安裝，設定會保留。也可以在「設定」按「檢查更新」。

- Windows 會請系統管理員確認一次；Android 會詢問是否安裝，第一次要允許 VPN 安裝應用程式。
- 安裝前會核對檔案的雜湊，不符就不安裝。VPN 會中斷幾秒，原本開著的會自動恢復。
- v1.2.0 以前的版本沒有這個功能，要先到 [Releases](https://github.com/AndyHuang0212/vpn/releases/latest) 下載一次。
- VM 上的伺服器要另外更新，方式看[管理伺服器](#管理伺服器)。

### Windows

1. 執行 `VPN-PC/VPN.exe`。第一次會安裝背景服務，需要系統管理員確認一次。
2. 安裝後從開始功能表開啟，原本的檔案可以刪除。

`VPN.exe toggle`、`up`、`down` 可以做成捷徑或快速鍵。詳細說明看 [`VPN-PC/README.txt`](VPN-PC/README.txt)。

### Android

1. 安裝 `VPN-Android/VPN.apk`。
2. 第一次連線時允許建立 VPN。
3. （選用）加入快速設定磁磚：下拉兩次 → 編輯 → 把「VPN」拖上去。

詳細說明看 [`VPN-Android/README.txt`](VPN-Android/README.txt)。

### iPhone、Mac、Linux

安裝官方 [WireGuard](https://www.wireguard.com/install/)，掃描 QR code 或匯入設定檔。可以正常連線，但不能管理裝置。

## 管理裝置

| 動作 | App（管理員裝置） | `vm` 按 `v` | 指令 |
|---|---|---|---|
| 新增 | 有 | 有 | `sudo vpnctl add 名稱` |
| 停用、啟用 | 有 | 有 | `sudo vpnctl disable 名稱` |
| 重新產生設定 | 有 | 有 | `sudo vpnctl rekey 名稱` |
| 設為管理員 | 有 | 有 | `sudo vpnctl admin 名稱` |
| 刪除 | 有 | 有 | `sudo vpnctl remove 名稱` |

- 最多 253 台。
- 伺服器不保存裝置的私密金鑰，所以設定只會顯示一次。
- 設定弄丟了就重新產生，舊的會立刻失效。
- 手機遺失時，刪除那台裝置即可。

## 管理伺服器

| 項目 | 說明 |
|---|---|
| 狀態、記錄 | `vm` 按 `v`，或 `sudo vpnctl status`、`sudo vpnctl log` |
| 每月用量與上限 | `vm` 按 `v`，或 `sudo vpnctl quota`，說明見下方 |
| 更新 | 上傳新版資料夾後執行 `sudo bash install.sh --update`（oracle-vm 使用者用 `vm.bat` 選 `4` 即可） |
| 改位址、連接埠、DNS | `sudo bash install.sh --reconfigure`；改位址或連接埠後，每台裝置都要重新產生設定；DNS 只影響之後新增或重新產生的設定 |
| 移除 | `sudo bash install.sh --uninstall` |
| 資料與設定 | `/var/lib/vpn`（含金鑰）、`/var/lib/vpn-quota`（用量） |

VM 的公用 IP 如果會變，請在 Oracle 設定保留的公用 IP，或安裝時填 DuckDNS 網域。

### 每月用量上限

避免超過雲端主機的免費傳輸額度。預設用到 5000 GB 時通知、8000 GB 時停用 VPN，下個月自動恢復。

| 動作 | 指令（`vm` 按 `v` 也有） |
|---|---|
| 看用量 | `sudo vpnctl quota` |
| 調整上限 | `sudo vpnctl quota set 5000 8000`（通知、停用的 GB 數） |
| 不限制 | `sudo vpnctl quota set 0` |
| Discord 通知 | `sudo vpnctl quota webhook`，再貼上頻道的 Webhook 網址 |

- 每 5 分鐘檢查一次，上傳和下載都計入，月份以 UTC 計算。
- 達到上限後，調高上限就會立刻恢復。
- 只計算 VPN 的流量，VM 上的其他服務不算在內，所以上限要留空間。它也不能取代 Oracle 的預算警示。

## 自行編譯

步驟看 [`VPN-source/README.md`](VPN-source/README.md)。

## 疑難排解

| 狀況 | 處理 |
|---|---|
| 一直「連線中」，伺服器沒有回應 | 安全清單要開 **UDP** 51820；確認 VM 已開機、裝置沒有被停用、設定不是舊的 |
| 在某些 Wi-Fi 連不上 | 該網路可能擋 UDP。用 `--reconfigure` 換成其他連接埠試試，安全清單也要跟著改 |
| 兩台裝置輪流斷線 | 它們用了同一份設定，請各自新增 |
| 已連線但沒有「裝置」頁 | 這台不是管理員：在 `vm` 按 `v` → 設為管理員 |
| Windows 顯示「已連線」，但「目前 IP」查不到、完全不能上網 | v1.1.1 以前的版本在部分電腦會這樣。執行 v1.1.2 以後的 `VPN.exe`，按「更新」 |
| 連上後打不開網頁 | `sudo vpnctl status` 確認服務；換一個 DNS（`--reconfigure`，再重新產生這台裝置的設定） |
| 某些網站或 App 不正常，關閉 VPN 就好 | 如果有開阻擋內容，可能是誤擋：設定 →「阻擋內容」改成「不阻擋」 |
| 選了阻擋廣告，還是看得到廣告 | 重新開啟瀏覽器，並檢查瀏覽器的「安全 DNS」和 Android 的「私人 DNS」；YouTube 等同網域的廣告擋不掉 |
| 開 VPN 後不能用印表機、NAS | 設定 → 開啟「區域網路不走 VPN」 |
| VPN 斷線後完全不能上網 | 這是斷線保護：按一下關閉 VPN 就會恢復 |
| 所有裝置突然都連不上 | 可能達到每月用量上限：在 `vm` 按 `v` 查看，需要時調高上限 |
| 某些網站擋 VPN | 雲端主機的 IP 常被影音平台等網站封鎖，屬於正常現象 |
| Windows 出現「已保護您的電腦」 | 其他資訊 → 仍要執行（程式沒有購買簽章憑證） |

## 安全注意事項

**使用時注意**

- 設定檔和 QR code 含私密金鑰，等於這台裝置的通行證。匯入後刪除檔案，不要截圖或傳給別人。
- 管理員裝置可以新增和刪除其他裝置，只給自己信任的裝置。
- 流量會算進 Oracle 的每月傳輸額度，額度以官網為準。
- 不要提交 `*.conf`、簽章金鑰或 IP。`.gitignore` 已排除常見檔名，提交前仍請檢查 `git status`。

**保護範圍**

- 管理功能只在 VPN 裡面連得到，沒有對外開放任何網頁。
- 連上 VPN 的裝置連不到 VM 的其他服務（例如 RCON）、Oracle 內網和其他 VPN 裝置。
- VPN 會隱藏你的 IP，並加密到 VM 這一段；VM 之後和一般上網相同。網站看到的是 VM 的 IP，責任仍在你身上。
- App 只會連到你的 VM，另外用 `api.ipify.org` 查詢目前 IP，並在開啟 App 時到 GitHub 檢查新版。
- DNS 查詢從 VM 送出。選了阻擋內容時由 AdGuard 或 Cloudflare 處理，它們看得到查詢的網域和 VM 的 IP。

## 授權

本專案的程式以 [MIT License](LICENSE) 授權；下列第三方軟體依各自的授權條款。

## 第三方軟體

- [wireguard-go、wireguard-windows](https://www.wireguard.com)：MIT License。
- [WireGuard tunnel library for Android](https://git.zx2c4.com/wireguard-android/)：Apache License 2.0。
- [Wintun](https://www.wintun.net)：Prebuilt Binaries License，全文在 `VPN-source/pc/wintun/LICENSE.txt`。
- [ZXing Android Embedded](https://github.com/journeyapps/zxing-android-embedded)：Apache License 2.0。

其他函式庫和授權全文在 [`THIRD-PARTY-NOTICES.txt`](THIRD-PARTY-NOTICES.txt)。

WireGuard 是 Jason A. Donenfeld 的註冊商標。本專案與 WireGuard、Oracle、Google、Microsoft 無關。
