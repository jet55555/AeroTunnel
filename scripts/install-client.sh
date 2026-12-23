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

is_ipv4() {
    local ip="$1"
    local part
    local IFS=.
    local parts
    [[ "$ip" =~ ^[0-9.]+$ ]] || return 1
    read -r -a parts <<< "$ip"
    [ "${#parts[@]}" -eq 4 ] || return 1
    for part in "${parts[@]}"; do
        [[ "$part" =~ ^[0-9]{1,3}$ ]] || return 1
        [ "$((10#$part))" -le 255 ] || return 1
    done
    return 0
}

detect_local_ipv4s() {
    command -v ip >/dev/null 2>&1 || return 0
    ip -4 addr show 2>/dev/null | awk '/inet /{split($2,a,"/"); if (a[1] !~ /^127\./) print a[1]}' | sort -u
}

configure_console_access() {
    echo -e "${CYAN}客户端管理控制台监听地址${RESET}"
    echo "  1. 127.0.0.1（默认，仅本机；需在电脑端用 SSH 转发访问）"
    echo "  2. 本机局域网 IP（局域网可直接打开，必须设置客户端管理密码）"
    local bind_choice=""
    read -rp "请选择 [1-2，直接回车默认 1]: " bind_choice || true
    bind_choice="${bind_choice:-1}"
    if [ "$bind_choice" != "1" ] && [ "$bind_choice" != "2" ]; then
        echo -e "${YELLOW}无效选择，使用默认 1（127.0.0.1）${RESET}"
        bind_choice="1"
    fi

    if [ "$bind_choice" != "2" ]; then
        "$BIN_PATH" -config "$CONFIG_PATH" -configure-web -web-bind 127.0.0.1 || return 1
        echo -e "${GREEN}客户端控制台将仅监听 127.0.0.1:43000（需在电脑端用 SSH 转发访问）${RESET}"
        return 0
    fi

    local local_ips=""
    local suggested_ip=""
    local_ips="$(detect_local_ipv4s)"
    if [ -n "$local_ips" ]; then
        echo "检测到本机 IPv4："
        echo "$local_ips" | sed 's/^/  - /'
        if command -v ip >/dev/null 2>&1; then
            suggested_ip="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src"){print $(i+1); exit}}')"
        fi
        if [ -z "$suggested_ip" ] || ! printf '%s\n' "$local_ips" | grep -Fxq "$suggested_ip"; then
            suggested_ip="$(printf '%s\n' "$local_ips" | head -n 1)"
        fi
    fi

    local default_hint=""
    [ -z "$suggested_ip" ] || default_hint=" [直接回车使用 $suggested_ip]"
    local web_bind=""
    read -rp "请输入本机局域网 IP${default_hint}: " web_bind || true
    web_bind="${web_bind:-$suggested_ip}"
    if [ -z "$web_bind" ] || [ "${web_bind#127.}" != "$web_bind" ] || ! is_ipv4 "$web_bind" || [ "$web_bind" = "0.0.0.0" ]; then
        echo -e "${RED}需要填写本机实际使用的非回环 IPv4 地址，例如 192.168.2.3${RESET}"
        return 1
    fi

    local web_pass=""
    local web_pass2=""
    while true; do
        if ! read -rsp "请设置客户端管理密码（至少 4 位，输入不显示）: " web_pass; then
            echo
            echo -e "${RED}未读取到管理密码，已取消安装${RESET}"
            return 1
        fi
        echo
        if [ "${#web_pass}" -lt 4 ]; then
            echo -e "${YELLOW}密码至少 4 位，请重新输入${RESET}"
            continue
        fi
        if ! read -rsp "请再次输入客户端管理密码: " web_pass2; then
            echo
            echo -e "${RED}未读取到确认密码，已取消安装${RESET}"
            return 1
        fi
        echo
        if [ "$web_pass" = "$web_pass2" ]; then
            break
        fi
        echo -e "${YELLOW}两次输入不一致，请重新输入${RESET}"
    done

    if ! printf '%s' "$web_pass" | "$BIN_PATH" -config "$CONFIG_PATH" -configure-web -web-bind "$web_bind" -web-password-stdin; then
        echo -e "${RED}写入客户端控制台监听地址 / 管理密码失败${RESET}"
        web_pass=""
        web_pass2=""
        return 1
    fi
    web_pass=""
    web_pass2=""
    echo -e "${GREEN}客户端控制台将监听 ${web_bind}:43000；安装完成后请用管理密码登录${RESET}"
    return 0
}

stop_client_service() {
    if is_openwrt && [ -x "/etc/init.d/${SERVICE_NAME}" ]; then
        "/etc/init.d/${SERVICE_NAME}" stop
    elif is_systemd && [ -f "/etc/systemd/system/${SERVICE_NAME}.service" ]; then
        systemctl stop "${SERVICE_NAME}" 2>/dev/null || true
    else
        pkill -f "$BIN_PATH" 2>/dev/null || true
    fi
}

install_client() {
    mkdir -p "$INSTALL_DIR" "$DATA_DIR"
    local arch="$(detect_arch)"
    local src="./aerotunnel-client-linux-${arch}"
    [ -f "$src" ] || src="./aerotunnel-client"
    if [ -f "$src" ]; then
        if [ -f "$BIN_PATH" ]; then
            if ! cp -f "$src" "${BIN_PATH}.new" || ! chmod 755 "${BIN_PATH}.new"; then
                echo -e "${RED}准备新客户端程序失败，已安装版本和 data 未改动${RESET}"
                return 1
            fi
            stop_client_service
            local bak="${BIN_PATH}.bak-$(date +%Y%m%d-%H%M%S)"
            if ! cp -f "$BIN_PATH" "$bak" || ! mv -f "${BIN_PATH}.new" "$BIN_PATH"; then
                echo -e "${RED}替换客户端程序失败；旧程序备份位置: ${bak}${RESET}"
                return 1
            fi
            echo -e "${GREEN}已安装发布包内的新客户端程序（data 未改动，旧版备份: ${bak}）${RESET}"
        else
            if ! cp -f "$src" "$BIN_PATH"; then
                echo -e "${RED}复制客户端程序失败${RESET}"
                return 1
            fi
        fi
    elif [ ! -f "$BIN_PATH" ]; then
        echo -e "${RED}未找到可执行文件 ./aerotunnel-client-linux-${arch}，请先上传编译产物！${RESET}"
        return 1
    else
        echo -e "${YELLOW}未找到发布包内的新客户端程序，将沿用现有二进制${RESET}"
    fi
    chmod 755 "$BIN_PATH"

    read -rp "可选：现在粘贴服务端 AT1.xxx 接入码（直接回车跳过，稍后在网页粘贴）: " tok
    if [ -n "$tok" ]; then
        "$BIN_PATH" -config "$CONFIG_PATH" -token "$tok" &
        local pid=$!
        sleep 2
        kill "$pid" 2>/dev/null || true
    fi
    configure_console_access || return 1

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
        echo -e "${GREEN}OpenWrt 服务已启动！客户端控制台已按上述监听地址启动。${RESET}"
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
        echo -e "${GREEN}systemd 服务已启动！客户端控制台已按上述监听地址启动。${RESET}"
    else
        nohup "$BIN_PATH" -config "$CONFIG_PATH" >> "$LOG_FILE" 2>&1 &
        echo -e "${GREEN}后台进程已启动！客户端控制台已按上述监听地址启动。${RESET}"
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
