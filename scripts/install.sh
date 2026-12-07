#!/bin/sh
# Contabo Server Monitor installer — chạy với quyền root trên server Linux:
#   sudo sh install.sh                         (tự chọn binary contabo-monitor-linux-<arch>)
#   sudo sh install.sh ./contabo-monitor       (chỉ định binary)
set -eu

[ "$(id -u)" -eq 0 ] || { echo "Cần chạy bằng root (sudo)."; exit 1; }

DIR=$(cd "$(dirname "$0")" && pwd)
BIN=${1:-}
if [ -z "$BIN" ]; then
  case "$(uname -m)" in
    x86_64|amd64) BIN="$DIR/contabo-monitor-linux-amd64" ;;
    aarch64|arm64) BIN="$DIR/contabo-monitor-linux-arm64" ;;
    *) echo "Kiến trúc $(uname -m) chưa có bản build sẵn — hãy build từ mã nguồn."; exit 1 ;;
  esac
fi
[ -f "$BIN" ] || { echo "Không tìm thấy binary: $BIN"; exit 1; }

install -m 0755 "$BIN" /usr/local/bin/contabo-monitor
DATA_DIR="/var/lib/tns"
[ -d "$DATA_DIR" ] || DATA_DIR="/var/lib/contabo-monitor"
mkdir -p "$DATA_DIR" && chmod 700 "$DATA_DIR"

FLAGS="-addr :1611 -data $DATA_DIR"
[ "${TNS_TLS:-1}" = "1" ] && FLAGS="$FLAGS -tls"   # HTTPS mặc định; TNS_TLS=0 để tắt
SCHEME=https; [ "${TNS_TLS:-1}" = "1" ] || SCHEME=http

systemctl stop tns contabo-monitor 2>/dev/null || true
systemctl disable tns 2>/dev/null || true
cat > /etc/systemd/system/contabo-monitor.service <<EOF
[Unit]
Description=Contabo Server Monitor
After=network-online.target docker.service nginx.service tailscaled.service
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/contabo-monitor $FLAGS
Restart=on-failure
RestartSec=3
User=root
Environment=HOME=/root
Environment=SHELL=/bin/bash
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now contabo-monitor
sleep 1
systemctl --no-pager --lines=3 status contabo-monitor || true

IP=$(hostname -I 2>/dev/null | awk '{print $1}')
echo
echo "✔ Contabo Server Monitor đã chạy:  $SCHEME://${IP:-<server-ip>}:1611"
if [ -f "$DATA_DIR/setup-token" ]; then
  echo "  Lần đầu mở trang: nhập MÃ THIẾT LẬP dưới đây rồi đặt mật khẩu quản trị."
  echo "  Mã thiết lập: $(cat "$DATA_DIR/setup-token")   (xem lại: sudo cat $DATA_DIR/setup-token)"
fi
if command -v ufw >/dev/null 2>&1 && ufw status | grep -q "Status: active"; then
  echo "  ufw đang bật — mở cổng nếu cần:  sudo ufw allow 1611/tcp"
fi
[ "$SCHEME" = https ] && echo "  Chứng chỉ tự ký: trình duyệt sẽ cảnh báo lần đầu — chọn 'Advanced → Proceed'."
