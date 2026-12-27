#!/usr/bin/env bash
# VPN（WireGuard）— 安裝／更新腳本（Ubuntu 22.04 / 24.04，ARM 或 x86）
# vm-kind: vpn
#
#   sudo bash install.sh                 安裝；已經裝過時會問要不要沿用設定
#   sudo bash install.sh --update        只更新程式，沿用現有設定（不問任何問題）
#   sudo bash install.sh --reconfigure   重新輸入連線位址、連接埠、DNS
#   sudo bash install.sh --uninstall     移除 VPN 與所有裝置的設定
#
# 符合 oracle-vm 的安裝檔規格；上面的 vm-kind 讓 vm 把它放在「VPN」（按 v），不當成網站。

set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
BIN=/usr/local/bin/vpnctl
DATA_DIR=/var/lib/vpn
SVC_USER=vpn
APPS_DIR=/etc/vm-apps
UNIT=/etc/systemd/system/vpn.service
QUOTA_DIR=/var/lib/vpn-quota
QUOTA_UNIT=/etc/systemd/system/vpn-quota

c_ok()   { printf '\033[32m✔ %s\033[0m\n' "$*"; }
c_warn() { printf '\033[33m! %s\033[0m\n' "$*"; }
c_err()  { printf '\033[31m✘ %s\033[0m\n' "$*" >&2; }
step()   { printf '\n\033[1m== %s\033[0m\n' "$*"; }
# 讀一行輸入，去掉貼上時夾帶的 \r 與前後空白
ask() {
  local p="$1" d="${2:-}" v=""
  if [ -n "$d" ]; then read -r -p "$p [$d]: " v || true; else read -r -p "$p: " v || true; fi
  v=$(printf '%s' "$v" | tr -d '\r' | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')
  printf '%s' "${v:-$d}"
}

MODE=ask
case "${1:-}" in
  "") ;;
  --update) MODE=update ;;
  --reconfigure) MODE=reconfigure ;;
  --uninstall) MODE=uninstall ;;
  *) c_err "不認得的參數：$1（可用 --update、--reconfigure、--uninstall）"; exit 1 ;;
esac
[ "$(id -u)" -eq 0 ] || { c_err "請用 sudo 執行：sudo bash install.sh"; exit 1; }

# ---------------------------------------------------------------- 移除
if [ $MODE = uninstall ]; then
  a=$(ask "會刪除所有裝置的設定，不能復原。確定移除 VPN？輸入 yes")
  [ "$a" = yes ] || { echo "已取消"; exit 1; }
  systemctl disable --now vpn-quota.timer 2>/dev/null || true
  systemctl disable --now vpn 2>/dev/null || true
  if [ -x "$BIN" ] && [ -f "$DATA_DIR/state.json" ]; then "$BIN" down || true; fi
  rm -f "$UNIT" "$APPS_DIR/vpn.conf" "$BIN"
  rm -f "$QUOTA_UNIT.service" "$QUOTA_UNIT.timer" /usr/local/sbin/vpn-quota /etc/vpn-quota.conf
  rm -rf "$DATA_DIR" "$QUOTA_DIR"
  systemctl daemon-reload
  id "$SVC_USER" >/dev/null 2>&1 && userdel "$SVC_USER" || true
  # 其他程式存過防火牆規則時，VPN 的規則也可能一起被存進去
  if grep -qs 'VPN-' /etc/iptables/rules.v4 /etc/iptables/rules.v6; then netfilter-persistent save >/dev/null 2>&1 || true; fi
  c_ok "已移除 VPN。Oracle 安全清單的 UDP 規則請自己刪除"
  exit 0
fi

case "$(uname -m)" in
  aarch64|arm64) SRC="$HERE/vpnctl-linux-arm64" ;;
  x86_64|amd64)  SRC="$HERE/vpnctl-linux-amd64" ;;
  *) c_err "不支援的 CPU 架構：$(uname -m)"; exit 1 ;;
esac
[ -f "$SRC" ] || { c_err "找不到 $SRC，請確認整個資料夾都上傳了"; exit 1; }

# ---------------------------------------------------------------- 設定
step "1/5 設定"
HAVE=0; [ -f "$DATA_DIR/state.json" ] && [ -x "$BIN" ] && HAVE=1
ASK=1
OLD_HOST=""; OLD_PORT=51820; OLD_DNS=1.1.1.1,1.0.0.1
if [ $HAVE -eq 1 ]; then
  OLD_HOST=$("$BIN" get host); OLD_PORT=$("$BIN" get port); OLD_DNS=$("$BIN" get dns)
  echo "現有設定：$OLD_HOST，UDP $OLD_PORT，DNS $OLD_DNS"
  case $MODE in
    update) ASK=0 ;;
    reconfigure) ASK=1 ;;
    *) case "$(ask '沿用現有設定（只更新程式）？Y/n' Y)" in [nN]*) ASK=1 ;; *) ASK=0 ;; esac ;;
  esac
elif [ $MODE = update ]; then
  c_err "還沒安裝過，沒有設定可以沿用：請先執行 sudo bash install.sh"; exit 1
fi

if [ $ASK -eq 1 ]; then
  MYIP=$(curl -4fsS --max-time 8 https://api.ipify.org || true)
  echo "裝置要連到這台 VM 的哪個位址？直接按 Enter 用公用 IP 就可以。"
  echo "IP 可能會變的話（沒有設定保留 IP），填指向這台 VM 的網域，例如 DuckDNS。"
  while :; do
    HOST=$(ask "連線位址" "${OLD_HOST:-$MYIP}" | tr 'A-Z' 'a-z')
    if [[ "$HOST" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; then break; fi
    if [[ "$HOST" =~ ^([a-z0-9-]+\.)+[a-z]{2,}$ ]]; then
      GOT=$(getent ahostsv4 "$HOST" | awk 'NR==1{print $1}' || true)
      if [ -z "$MYIP" ] || [ "$GOT" = "$MYIP" ]; then break; fi
      c_warn "$HOST 指向 ${GOT:-（查不到）}，這台 VM 是 $MYIP"
      case "$(ask '仍要使用？y/N' N)" in [yY]*) break ;; esac
      continue
    fi
    c_warn "要填 IPv4 或網域，例如 203.0.113.10"
  done
  while :; do
    PORT=$(ask "UDP 連接埠" "$OLD_PORT")
    if ! [[ "$PORT" =~ ^[0-9]{1,5}$ ]] || [ "$PORT" -lt 1 ] || [ "$PORT" -gt 65535 ]; then c_warn "請輸入 1～65535"; continue; fi
    if { [ $HAVE -eq 0 ] || [ "$PORT" != "$OLD_PORT" ]; } && ss -Hlun "sport = :$PORT" | grep . >/dev/null; then
      c_warn "UDP $PORT 已經有別的程式在用，換一個"; continue
    fi
    break
  done
  echo "DNS 查詢會從 VPN 裡送出去。常用：1.1.1.1,1.0.0.1（Cloudflare）、8.8.8.8,8.8.4.4（Google）、94.140.14.14（AdGuard，擋廣告）"
  while :; do
    DNS=$(ask "DNS" "$OLD_DNS" | tr -d ' ')
    [[ "$DNS" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}(,([0-9]{1,3}\.){3}[0-9]{1,3})*$ ]] && break
    c_warn "要填 IPv4 位址，多個用逗號分開"
  done
fi

# ---------------------------------------------------------------- 套件
step "2/5 安裝 WireGuard"
if ! command -v wg >/dev/null || ! command -v iptables >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -q >/dev/null
  apt-get install -y -q wireguard-tools iptables >/dev/null
fi
modprobe wireguard 2>/dev/null || true
[ -d /sys/module/wireguard ] || { c_err "這台 VM 的核心沒有 WireGuard 模組（$(uname -r)）"; exit 1; }
c_ok "$(wg --version | cut -d' ' -f1-2)"

# ---------------------------------------------------------------- 程式
step "3/5 安裝程式與服務"
id "$SVC_USER" >/dev/null 2>&1 || useradd --system --home "$DATA_DIR" --shell /usr/sbin/nologin "$SVC_USER"
install -d -m 700 -o "$SVC_USER" -g "$SVC_USER" "$DATA_DIR"
install -m 755 "$SRC" "$BIN.new" && mv -f "$BIN.new" "$BIN"   # 執行中的程式不能直接覆蓋
if [ $HAVE -eq 0 ]; then "$BIN" init --host "$HOST" --port "$PORT" --dns "$DNS"
elif [ $ASK -eq 1 ]; then "$BIN" set --host "$HOST" --port "$PORT" --dns "$DNS"; fi

# 建立介面和防火牆規則要 root；之後的管理 API 用沒有登入權限的 vpn 帳號，只保留網路管理權限
cat > "$UNIT" <<EOF
[Unit]
Description=VPN (WireGuard)
After=network-online.target netfilter-persistent.service
Wants=network-online.target

[Service]
User=$SVC_USER
Group=$SVC_USER
ExecStartPre=+$BIN up
ExecStart=$BIN serve
ExecStopPost=+$BIN down
Restart=always
RestartSec=3
AmbientCapabilities=CAP_NET_ADMIN
CapabilityBoundingSet=CAP_NET_ADMIN
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectClock=true
ProtectHostname=true
RestrictNamespaces=true
RestrictSUIDSGID=true
RestrictRealtime=true
LockPersonality=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
SystemCallArchitectures=native
SystemCallFilter=@system-service
ReadWritePaths=$DATA_DIR
UMask=0077
MemoryMax=200M

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable vpn >/dev/null 2>&1
systemctl restart vpn || true

okapp=0
API=$("$BIN" get api)
for i in $(seq 1 10); do
  # 沒有驗證資料會回 403，代表服務正常
  if [ "$(curl -s --max-time 3 -o /dev/null -w '%{http_code}' "http://$API/api/me" || true)" = 403 ]; then okapp=1; break; fi
  sleep 1
done
if [ $okapp -eq 1 ]; then c_ok "VPN 服務已啟動"
else c_err "服務沒有啟動成功，最後幾行紀錄："; journalctl -u vpn -n 20 --no-pager; exit 1; fi

# 每月用量上限；手動安裝過腳本版的，沿用它的用量和設定後移除
systemctl stop vpn-quota.timer vpn-quota.service 2>/dev/null || true
install -d -m 700 "$QUOTA_DIR"
"$BIN" quota init
rm -f /usr/local/sbin/vpn-quota /etc/vpn-quota.conf "$QUOTA_DIR/state"
cat > "$QUOTA_UNIT.service" <<EOF
[Unit]
Description=VPN monthly quota check

[Service]
Type=oneshot
ExecStart=$BIN quota check
TimeoutStartSec=2min
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=$QUOTA_DIR
EOF
cat > "$QUOTA_UNIT.timer" <<EOF
[Unit]
Description=VPN monthly quota check

[Timer]
OnBootSec=1min
OnUnitActiveSec=5min

[Install]
WantedBy=timers.target
EOF
systemctl daemon-reload
systemctl enable vpn-quota.timer >/dev/null 2>&1
systemctl restart vpn-quota.timer
"$BIN" quota

install -d -m 755 "$APPS_DIR"
cat > "$APPS_DIR/vpn.conf" <<EOF
# vm 管理的程式：vpn（由 install.sh 產生；vm 按 v 管理）
# service: vpn
# manage: $BIN
EOF
chmod 644 "$APPS_DIR/vpn.conf"

# ---------------------------------------------------------------- Oracle 安全清單
step "4/5 Oracle 安全清單"
PORT=$("$BIN" get port)
if [ $ASK -eq 1 ]; then
  echo "VM 內的防火牆已經開好，但 Oracle 網頁上的「安全清單」這裡改不到，要自己新增一條："
  echo
  echo "  網路 → 虛擬雲端網路 → VCN → 安全清單 → Default Security List → 新增輸入規則"
  echo "    來源 CIDR         0.0.0.0/0"
  echo "    IP 協定           UDP（不是 TCP）"
  echo "    來源連接埠        留空"
  echo "    目的地連接埠      $PORT"
  echo
  ask "設定好了按 Enter 繼續（也可以之後再設）" >/dev/null
else
  echo "沿用現有設定（UDP $PORT）"
fi

# ---------------------------------------------------------------- 第一台裝置
step "5/5 第一台裝置"
if [ "$("$BIN" get devices)" -eq 0 ]; then
  echo "第一台裝置是管理員，之後可以直接在 App 裡新增手機、平板等其他裝置。"
  while :; do
    NAME=$(ask "裝置名稱（中英文、數字、- 和 _）" my-pc)
    "$BIN" add "$NAME" --admin --save && break
  done
else
  echo "已經有 $("$BIN" get devices) 台裝置"
  if [ $ASK -eq 1 ] && [ $HAVE -eq 1 ] && { [ "$HOST" != "$OLD_HOST" ] || [ "$PORT" != "$OLD_PORT" ]; }; then
    c_warn "連線位址或連接埠改了：每台裝置都要「重新產生設定」並重新匯入，才連得上"
  fi
fi
echo
c_ok "完成！管理：在 vm 按 v（或 sudo vpnctl help）"
