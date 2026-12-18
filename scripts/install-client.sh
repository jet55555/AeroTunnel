#!/bin/bash
# AeroTunnel Client (Linux / OpenWrt) 一键安装与管理脚本

set -u

APP_NAME="AeroTunnel Client"
INSTALL_DIR="/opt/aerotunnel-client"
BIN_PATH="${INSTALL_DIR}/aerotunnel-client"
DATA_DIR="${INSTALL_DIR}/data"
CONFIG_PATH="${DATA_DIR}/client-config.json"
LOG_FILE="${INSTALL_DIR}/client.log"
SERVICE_NAME="aerotunnel-client"

GREEN="\033[32m"; YELLOW="\033[33m"; RED="\033[31m"; CYAN="\033[36m"; RESET="\033[0m"

[ "$(id -u)" -eq 0 ] || { echo -e "${RED}请使用 root 用户运行${RESET}"; exit 1; }

is_openwrt() { [ -f /etc/openwrt_version ]; }
is_systemd() { command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; }

detect_arch() {
    case "$(uname -m)" in
        x86_64|amd64) echo "amd64" ;;
        aarch64|arm64) echo "arm64" ;;
        armv7*|arm*) echo "armv7" ;;
        *) echo "amd64" ;;
    esac
}

install_client() {
    mkdir -p "$INSTALL_DIR" "$DATA_DIR"
    local arch="$(detect_arch)"
    local src="./aerotunnel-client-linux-${arch}"
    if [ ! -f "$BIN_PATH" ]; then
        if [ -f "$src" ]; then
            cp -f "$src" "$BIN_PATH"
        elif [ -f "./aerotunnel-client" ]; then
            cp -f "./aerotunnel-client" "$BIN_PATH"
        else
            echo -e "${RED}未找到可执行文件 ${src}，请先上传编译产物！${RESET}"
            return 1
        fi
    fi
    chmod 755 "$BIN_PATH"

    read -rp "可选：现在粘贴服务端 AT1.xxx 接入码（直接回车跳过，稍后在网页粘贴）: " tok
    if [ -n "$tok" ]; then
        "$BIN_PATH" -config "$CONFIG_PATH" -token "$tok" &
        local pid=$!
        sleep 2
        kill "$pid" 2>/dev/null || true
    fi

    if is_openwrt; then
        cat > "/etc/init.d/${SERVICE_NAME}" <<EOF
#!/bin/sh /etc/rc.common
START=95
STOP=10
USE_PROCD=1

start_service() {
    procd_open_instance
    procd_set_param command ${BIN_PATH} -config ${CONFIG_PATH}
    procd_set_param respawn
    procd_set_param limits nofile="65535 65535"
    procd_close_instance
}
EOF
        chmod +x "/etc/init.d/${SERVICE_NAME}"
        "/etc/init.d/${SERVICE_NAME}" enable
        "/etc/init.d/${SERVICE_NAME}" restart
        echo -e "${GREEN}OpenWrt 服务已启动！本地控制台: http://<本机IP>:43000/${RESET}"
    elif is_systemd; then
        cat > "/etc/systemd/system/${SERVICE_NAME}.service" <<EOF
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
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
EOF
        systemctl daemon-reload
        systemctl enable "${SERVICE_NAME}.service"
        systemctl restart "${SERVICE_NAME}.service"
        echo -e "${GREEN}systemd 服务已启动！本地控制台: http://<本机IP>:43000/${RESET}"
    else
        nohup "$BIN_PATH" -config "$CONFIG_PATH" >> "$LOG_FILE" 2>&1 &
        echo -e "${GREEN}后台进程已启动！本地控制台: http://<本机IP>:43000/${RESET}"
    fi
}

update_client() {
    if [ ! -f "$BIN_PATH" ]; then
        echo -e "${RED}未检测到已安装的客户端，请先选择 1 安装。${RESET}"
        return 1
    fi
    local arch="$(detect_arch)"
    local src="./aerotunnel-client-linux-${arch}"
    [ -f "$src" ] || src="./aerotunnel-client"
    if [ ! -f "$src" ]; then
        echo -e "${RED}未找到可执行文件 ./aerotunnel-client-linux-${arch}${RESET}"
        return 1
    fi
    local bak="${BIN_PATH}.bak-$(date +%Y%m%d-%H%M%S)"
    cp -f "$src" "${BIN_PATH}.new"
    chmod 755 "${BIN_PATH}.new"

    if is_openwrt; then
        "/etc/init.d/${SERVICE_NAME}" stop
    elif is_systemd; then
        systemctl stop "${SERVICE_NAME}" 2>/dev/null || true
    else
        pkill -f "$BIN_PATH" 2>/dev/null || true
    fi

    cp -f "$BIN_PATH" "$bak"
    mv -f "${BIN_PATH}.new" "$BIN_PATH"

    if is_openwrt; then
        "/etc/init.d/${SERVICE_NAME}" restart
    elif is_systemd; then
        systemctl start "${SERVICE_NAME}"
    else
        nohup "$BIN_PATH" -config "$CONFIG_PATH" >> "$LOG_FILE" 2>&1 &
    fi

    echo -e "${GREEN}升级完成，data 目录未改动。旧版本备份: ${bak}${RESET}"
    "$BIN_PATH" -version || true
}

echo -e "${CYAN}=== ${APP_NAME} 安装/管理 ===${RESET}"
echo "1. 安装并启动客户端"
echo "2. 重启客户端"
echo "3. 停止客户端"
echo "4. 查看日志"
echo "5. 卸载客户端"
echo "6. 升级客户端（保留 data）"
read -rp "请选择 [1-6]: " ch
case "$ch" in
    1) install_client ;;
    2) is_openwrt && "/etc/init.d/${SERVICE_NAME}" restart || systemctl restart "${SERVICE_NAME}" ;;
    3) is_openwrt && "/etc/init.d/${SERVICE_NAME}" stop || systemctl stop "${SERVICE_NAME}" ;;
    4) tail -f "$LOG_FILE" ;;
    5)
        is_openwrt && { "/etc/init.d/${SERVICE_NAME}" stop; "/etc/init.d/${SERVICE_NAME}" disable; rm -f "/etc/init.d/${SERVICE_NAME}"; }
        is_systemd && { systemctl disable --now "${SERVICE_NAME}" 2>/dev/null || true; rm -f "/etc/systemd/system/${SERVICE_NAME}.service"; systemctl daemon-reload; }
        rm -rf "$INSTALL_DIR"
        echo -e "${GREEN}已卸载${RESET}"
        ;;
    6) update_client ;;
esac
