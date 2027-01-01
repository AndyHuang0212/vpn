# Self-hosted VPN

[繁體中文](README.md) | English

Run a VPN on your own Oracle Cloud VM (in Tokyo, for example), switch it on and off with one tap on Windows and Android, and manage all your devices in the app. It is built on [WireGuard](https://www.wireguard.com); on iPhone, Mac and Linux you can use the official WireGuard app.

The apps and the VM tools are in Traditional Chinese.

> `203.0.113.10` and `vpn.example.com` are examples. Replace them with your own IP address and domain.

## Contents

- [What's included](#whats-included)
- [Quick start](#quick-start)
- [PC and phone apps](#pc-and-phone-apps)
- [Managing devices](#managing-devices)
- [Managing the server](#managing-the-server)
- [Building from source](#building-from-source)
- [Troubleshooting](#troubleshooting)
- [Security notes](#security-notes)
- [License](#license)
- [Third-party software](#third-party-software)

## What's included

| Folder | Purpose |
|---|---|
| `VPN-PC/` | Windows 10 / 11 app (x64) |
| `VPN-Android/` | APK for Android 8 and later |
| `web/vpn/` | VM installer (Ubuntu 22.04 / 24.04, ARM64 / x86-64) |
| `VPN-source/` | Source code and build steps |

## Quick start

### 1. Open the port

In Oracle Cloud, go to Networking → Virtual cloud networks → your VCN → Security Lists → Default Security List and add an ingress rule:

| Field | Value |
|---|---|
| Source CIDR | `0.0.0.0/0` |
| IP protocol | **UDP** (not TCP) |
| Source port | Leave empty |
| Destination port | `51820` |

The installer sets up the firewall inside the VM. You don't need a domain.

### 2. Install on the VM

With the [oracle-vm](https://github.com/AndyHuang0212/oracle-vm) tools:

1. Put the `web/vpn` folder in `web/vpn` next to `vm.bat`.
2. Run `vm.bat` and choose `4` to upload it.
3. Choose `1` to open `vm`, press `v` and follow the prompts. The defaults suit most setups.
4. The last step creates your first device (an administrator), shows its QR code and offers to download its configuration file to your PC.

Without oracle-vm, upload the whole `web/vpn` folder to the VM and run this inside it:

```bash
sudo bash install.sh
```

### 3. Connect

Open the app on your PC or phone, import the configuration file or scan the QR code, and press the round button. When 目前 IP (current IP) shows the VM's address, you're connected.

Add other devices from an administrator device: open 裝置 (Devices), enter a name, add it, then scan the QR code with the new device. **Each device needs its own configuration.**

## PC and phone apps

| Feature | Windows | Android |
|---|---|---|
| One-tap switch | Window or tray icon menu | App or the VPN Quick Settings tile |
| Current IP, latency, traffic | Yes | Yes |
| Device management (administrators) | Yes | Yes |
| Connect at startup | Yes, before anyone signs in | Yes |
| Kill switch | Built in, on by default | Android's "Block connections without VPN" |
| Bypass for the local network or chosen IPs | Yes | Yes |
| Bypass for chosen apps | No | Yes |
| Ad or malware blocking (optional) | Yes | Yes |
| In-app updates (v1.3.0 and later) | Yes | Yes |

> With the kill switch on, all internet access is blocked if the VPN drops. Turning the VPN off yourself restores normal access.

### Blocking ads or malware

Choose an option in 設定 (Settings) → 阻擋內容 (Blocking). It is off by default and set per device; the VM doesn't need an update.

| Option | DNS used |
|---|---|
| 不阻擋 (off) | The DNS in the configuration file |
| 廣告、追蹤與釣魚網站 (ads, trackers and phishing) | AdGuard (`94.140.14.14`, `94.140.15.15`) |
| 只擋惡意網站 (malware only) | Cloudflare (`1.1.1.2`, `1.0.0.2`) |

- It works by refusing to look up ad or malware domains, so it can't block ads served from the same domain as the content (YouTube, for example), and it doesn't replace antivirus software.
- If the browser's Secure DNS or Android's Private DNS is set to another provider, blocking has no effect. Set it to automatic or off.
- Apps that bypass the VPN are not filtered.
- On iPhone, Mac and Linux, change the DNS in the WireGuard app to an address above.
- To block YouTube ads, use a browser-based blocker such as Firefox with uBlock Origin. It works alongside the VPN.

### Updating the apps

When a new version is out, the app shows 有新版本 (new version available) at the top. Choose 更新 (Update) to download and install it; your settings are kept. You can also choose 檢查更新 (Check for updates) in 設定 (Settings).

- Windows asks for administrator approval once. Android asks before installing, and the first time you must allow VPN to install apps.
- The file's hash is checked first, and a file that doesn't match isn't installed. The VPN drops for a few seconds and comes back if it was on.
- Versions up to v1.2.0 don't have this feature. Download once from [Releases](https://github.com/AndyHuang0212/vpn/releases/latest).
- The server on the VM is updated separately; see [Managing the server](#managing-the-server).

### Windows

1. Run `VPN-PC/VPN.exe`. The first run installs a background service and asks for administrator approval once.
2. After that, open it from the Start menu. You can delete the original file.

`VPN.exe toggle`, `up` and `down` work well as shortcuts or hotkeys. See [`VPN-PC/README.txt`](VPN-PC/README.txt) (Chinese).

### Android

1. Install `VPN-Android/VPN.apk`.
2. Allow the VPN connection the first time you connect.
3. (Optional) Add the Quick Settings tile: swipe down twice, tap edit and drag VPN into the panel.

See [`VPN-Android/README.txt`](VPN-Android/README.txt) (Chinese).

### iPhone, Mac, Linux

Install the official [WireGuard](https://www.wireguard.com/install/) app and scan the QR code or import the file. The connection works, but you can't manage devices from there.

## Managing devices

| Action | App (administrator device) | `vm`, press `v` | Command |
|---|---|---|---|
| Add | Yes | Yes | `sudo vpnctl add NAME` |
| Disable, enable | Yes | Yes | `sudo vpnctl disable NAME` |
| Issue a new configuration | Yes | Yes | `sudo vpnctl rekey NAME` |
| Make administrator | Yes | Yes | `sudo vpnctl admin NAME` |
| Delete | Yes | Yes | `sudo vpnctl remove NAME` |

- The limit is 253 devices.
- The server doesn't keep device private keys, so each configuration is shown only once.
- If you lose a configuration, issue a new one; the old one stops working immediately.
- If you lose a phone, delete its device.

## Managing the server

| Item | Details |
|---|---|
| Status and logs | Press `v` in `vm`, or run `sudo vpnctl status` and `sudo vpnctl log` |
| Monthly usage and limit | Press `v` in `vm`, or run `sudo vpnctl quota`; see below |
| Update | Upload the new folder, then run `sudo bash install.sh --update` (with oracle-vm, just choose `4` in `vm.bat`) |
| Change address, port or DNS | `sudo bash install.sh --reconfigure`; after changing the address or port, every device needs a new configuration; a DNS change only applies to configurations issued afterwards |
| Uninstall | `sudo bash install.sh --uninstall` |
| Data and settings | `/var/lib/vpn` (contains keys), `/var/lib/vpn-quota` (usage) |

If the VM's public IP may change, reserve a public IP in Oracle Cloud or enter a DuckDNS domain during installation.

### Monthly usage limit

This helps you stay within the cloud provider's free transfer allowance. By default you are notified at 5000 GB and the VPN is turned off at 8000 GB. It comes back automatically the next month.

| Action | Command (also in `vm`, press `v`) |
|---|---|
| Show usage | `sudo vpnctl quota` |
| Change the limit | `sudo vpnctl quota set 5000 8000` (GB for the notice and for turning off) |
| No limit | `sudo vpnctl quota set 0` |
| Discord notifications | `sudo vpnctl quota webhook`, then paste the channel's webhook URL |

- Usage is checked every 5 minutes. Uploads and downloads both count, and months follow UTC.
- After the limit is reached, raising it restores the VPN immediately.
- Only VPN traffic is counted, not other services on the VM, so leave some room. It doesn't replace an Oracle budget alert.

## Building from source

See [`VPN-source/README.md`](VPN-source/README.md) (Chinese).

## Troubleshooting

| Problem | What to do |
|---|---|
| Stuck on 連線中 (connecting), server not responding | Open **UDP** 51820 in the security list; check that the VM is running, the device is enabled and the configuration is current |
| Can't connect on some Wi-Fi networks | The network may block UDP. Try another port with `--reconfigure` and update the security list |
| Two devices keep disconnecting each other | They share one configuration. Add each device separately |
| Connected, but no 裝置 (Devices) tab | The device isn't an administrator. In `vm`, press `v` and choose 設為管理員 |
| Windows shows 已連線 (connected), but 目前 IP (current IP) shows 查不到 (unavailable) and nothing loads | Versions up to v1.1.1 do this on some PCs. Run `VPN.exe` from v1.1.2 or later and choose 更新 (Update) |
| Connected, but web pages don't load | Check the service with `sudo vpnctl status`; try another DNS server with `--reconfigure`, then issue this device a new configuration |
| A site or app misbehaves, but works with the VPN off | If blocking is on, it may be a false positive. In 設定 (Settings), set 阻擋內容 to 不阻擋 |
| Ads still appear with ad blocking on | Restart the browser and check its Secure DNS setting and Android's Private DNS. Same-domain ads such as YouTube's can't be blocked |
| Printer or NAS unreachable with the VPN on | In 設定 (Settings), turn on 區域網路不走 VPN |
| No internet at all after the VPN drops | That's the kill switch. Turn the VPN off to restore access |
| No device can connect all of a sudden | The monthly limit may have been reached. Press `v` in `vm` to check, and raise the limit if needed |
| Some sites block the VPN | Streaming and other sites often block cloud server addresses. This is expected |
| Windows shows "Windows protected your PC" | Choose More info → Run anyway (the app has no paid signing certificate) |

## Security notes

**What you should do**

- Configuration files and QR codes contain private keys and act as the device's pass. Delete the file after importing it, and don't screenshot or share it.
- Administrator devices can add and delete other devices. Only give this to devices you trust.
- Traffic counts towards Oracle's monthly transfer allowance. Check Oracle's site for the current limit.
- Never commit `*.conf` files, signing keys or IP addresses. `.gitignore` covers common file names, but check `git status` before committing.

**What is protected**

- Management is reachable only from inside the VPN. No web page is exposed to the internet.
- VPN devices can't reach other services on the VM (such as RCON), the Oracle private network or each other.
- The VPN hides your IP address and encrypts traffic as far as the VM. Beyond the VM it is ordinary internet traffic. Sites see the VM's address, and you remain responsible for what you do.
- The apps connect only to your VM, plus `api.ipify.org` to look up the current IP address and GitHub to check for a new version when the app is open.
- DNS lookups leave from the VM. With blocking on, AdGuard or Cloudflare handles them and can see the domains and the VM's address.

## License

The code in this project is under the [MIT License](LICENSE). The third-party software below has its own terms.

## Third-party software

- [wireguard-go and wireguard-windows](https://www.wireguard.com): MIT License.
- [WireGuard tunnel library for Android](https://git.zx2c4.com/wireguard-android/): Apache License 2.0.
- [Wintun](https://www.wintun.net): Prebuilt Binaries License, full text in `VPN-source/pc/wintun/LICENSE.txt`.
- [ZXing Android Embedded](https://github.com/journeyapps/zxing-android-embedded): Apache License 2.0.

Other libraries and full license texts are in [`THIRD-PARTY-NOTICES.txt`](THIRD-PARTY-NOTICES.txt).

WireGuard is a registered trademark of Jason A. Donenfeld. This project is not affiliated with WireGuard, Oracle, Google or Microsoft.
