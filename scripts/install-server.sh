#!/bin/bash
# AeroTunnel Server Linux 一键安装与运维脚本（含 systemd 与内核网络优化）

set -u

APP_NAME="AeroTunnel Server"
INSTALL_DIR="/opt/aerotunnel-server"
BIN_PATH="${INSTALL_DIR}/aerotunnel-server"
DATA_DIR="${INSTALL_DIR}/data"
CONFIG_PATH="${DATA_DIR}/server-config.json"
LOG_FILE="${INSTALL_DIR}/server.log"
SERVICE_NAME="aerotunnel-server"
SERVICE_FILE="/etc/systemd/system/${SERVICE_NAME}.service"

RED="\033[31m"; GREEN="\033[32m"; YELLOW="\033[33m"; CYAN="\033[36m"; BOLD="\033[1m"; RESET="\033[0m"

require_root() {
    [ "$(id -u)" -eq 0 ] || { echo -e "${RED}请使用 root 用户运行 (sudo -i)${RESET}"; exit 1; }
}

apply_sysctl_optimize() {
    echo -e "${CYAN}正在优化 Linux TCP 网络与文件描述符限制 (BBR + 1048576 nofile)...${RESET}"
    cat > /etc/sysctl.d/99-aerotunnel.conf <<'EOF'
fs.file-max = 1048576
net.core.default_qdisc = fq
net.ipv4.tcp_congestion_control = bbr
net.core.somaxconn = 65535
net.core.rmem_max = 16777216
net.core.wmem_max = 16777216
net.ipv4.tcp_rmem = 4096 87380 16777216
net.ipv4.tcp_wmem = 4096 65536 16777216
net.ipv4.tcp_max_syn_backlog = 65535
net.ipv4.tcp_tw_reuse = 1
net.ipv4.tcp_fin_timeout = 15
net.ipv4.tcp_slow_start_after_idle = 0
net.ipv4.tcp_keepalive_time = 600
net.ipv4.tcp_keepalive_intvl = 30
net.ipv4.tcp_keepalive_probes = 3
net.ipv4.ip_local_port_range = 10000 65535
EOF
    sysctl --system >/dev/null 2>&1 || sysctl -p /etc/sysctl.d/99-aerotunnel.conf >/dev/null 2>&1 || true

    mkdir -p /etc/security/limits.d
    cat > /etc/security/limits.d/99-aerotunnel.conf <<'EOF'
* soft nofile 1048576
* hard nofile 1048576
root soft nofile 1048576
root hard nofile 1048576
EOF
    echo -e "${GREEN}网络与连接数优化完成！${RESET}"
}

install_service() {
    mkdir -p "$INSTALL_DIR" "$DATA_DIR"
    if [ ! -f "$BIN_PATH" ]; then
        local src="./aerotunnel-server-linux-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')"
        if [ -f "$src" ]; then
            cp -f "$src" "$BIN_PATH"
        elif [ -f "./aerotunnel-server" ]; then
            cp -f "./aerotunnel-server" "$BIN_PATH"
        else
            echo -e "${RED}未找到二进制文件，请先将编译好的 aerotunnel-server-linux-amd64 上传至当前目录或 ${BIN_PATH}${RESET}"
            return 1
        fi
    fi
    chmod 755 "$BIN_PATH"

    cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=${APP_NAME}
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=${INSTALL_DIR}
ExecStart=${BIN_PATH} -config ${CONFIG_PATH} -log-file ${LOG_FILE}
Restart=always
RestartSec=3
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload
    systemctl enable "${SERVICE_NAME}.service"
    systemctl restart "${SERVICE_NAME}.service"
    sleep 1
    echo -e "${GREEN}${APP_NAME} 已启动并设为开机自启！${RESET}"
    echo -e "${YELLOW}最近启动日志（首次启动会打印后台地址与初始随机密码）：${RESET}"
    tail -n 20 "$LOG_FILE" 2>/dev/null || journalctl -u "$SERVICE_NAME" -n 20 --no-pager
}

show_menu() {
    local status="未运行"
    systemctl is-active --quiet "${SERVICE_NAME}.service" 2>/dev/null && status="${GREEN}运行中${RESET}" || status="${YELLOW}未运行${RESET}"
    echo -e "\n${BOLD}${CYAN}====== ${APP_NAME} 管理菜单 ======${RESET}"
    echo -e "当前状态: ${status}"
    echo "1. 安装并启动服务 (含开机自启)"
    echo "2. 启动服务"
    echo "3. 停止服务"
    echo "4. 重启服务"
    echo "5. 查看运行日志"
    echo "6. 重置管理员密码"
    echo "7. 一键开启 BBR 与高并发内核优化"
    echo "8. 卸载服务"
    echo "0. 退出"
    echo "========================================="
}

require_root
while true; do
    show_menu
    read -rp "请选择 [0-8]: " choice
    case "$choice" in
        1) apply_sysctl_optimize; install_service ;;
        2) systemctl start "$SERVICE_NAME" && echo -e "${GREEN}已启动${RESET}" ;;
        3) systemctl stop "$SERVICE_NAME" && echo -e "${YELLOW}已停止${RESET}" ;;
        4) systemctl restart "$SERVICE_NAME" && echo -e "${GREEN}已重启${RESET}" ;;
        5) tail -f "$LOG_FILE" ;;
        6) systemctl stop "$SERVICE_NAME" 2>/dev/null || true; "$BIN_PATH" -config "$CONFIG_PATH" -reset-password; systemctl start "$SERVICE_NAME" ;;
        7) apply_sysctl_optimize ;;
        8)
            read -rp "输入 YES 确认卸载: " c
            if [ "$c" = "YES" ]; then
                systemctl disable --now "$SERVICE_NAME" 2>/dev/null || true
                rm -f "$SERVICE_FILE"
                systemctl daemon-reload 2>/dev/null || true
                rm -rf "$INSTALL_DIR"
                echo -e "${GREEN}已卸载完成${RESET}"
            fi
            ;;
        0) exit 0 ;;
        *) echo "无效选项" ;;
    esac
done
