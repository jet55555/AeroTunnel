#!/bin/bash
# AeroTunnel Linux / OpenWrt 一行更新脚本（支持服务端与客户端）
# 用法：
#   服务端：curl -fsSL <发布页>/update.sh | sudo bash -s -- server
#   客户端：curl -fsSL <发布页>/update.sh | sudo bash -s -- client
# 可选参数：
#   --dir <安装目录>         指定安装目录（默认自动探测）
#   --service <服务名>       指定 systemd 服务名（默认自动探测）
#   --manifest <URL>         自定义 latest.json 地址
#   --proxy <镜像前缀>       下载镜像代理前缀（如 https://gh-proxy.com/）
#   --force                  即使版本相同也强制重新下载替换
#   --no-restart             仅替换程序，不重启服务
#   --rollback               回滚至最近一次 .bak-* 备份

set -euo pipefail

DEFAULT_MANIFEST_URL="__DEFAULT_MANIFEST_URL__"
if [ "$DEFAULT_MANIFEST_URL" = "__DEFAULT_MANIFEST_""URL__" ]; then
    DEFAULT_MANIFEST_URL="https://github.com/jet55555/AeroTunnel/releases/latest/download/latest.json"
fi
DEFAULT_PUBLIC_MANIFEST_URL="https://github.com/jet55555/AeroTunnel/releases/latest/download/latest.json"
DEFAULT_FALLBACK_MANIFESTS="__DEFAULT_FALLBACK_MANIFESTS__"
if [ "$DEFAULT_FALLBACK_MANIFESTS" = "__DEFAULT_FALLBACK_""MANIFESTS__" ]; then
    DEFAULT_FALLBACK_MANIFESTS="https://45.197.150.11/aerotunnel/latest.json,http://45.197.150.11/aerotunnel/latest-http.json"
fi

ROLE=""
INSTALL_DIR="${AEROTUNNEL_DIR:-}"
SERVICE_NAME="${AEROTUNNEL_SERVICE:-}"
MANIFEST_URL="${AEROTUNNEL_MANIFEST:-}"
PROXY_PREFIX="${AEROTUNNEL_PROXY:-}"
FORCE=0
NO_RESTART=0
ROLLBACK=0

RED="\033[31m"; GREEN="\033[32m"; YELLOW="\033[33m"; CYAN="\033[36m"; RESET="\033[0m"
log_step() { echo -e "${CYAN}==> $*${RESET}"; }
log_ok()   { echo -e "${GREEN}[OK] $*${RESET}"; }
log_warn() { echo -e "${YELLOW}[WARN] $*${RESET}"; }
log_err()  { echo -e "${RED}[ERROR] $*${RESET}" >&2; }

while [ $# -gt 0 ]; do
    case "$1" in
        server|client) ROLE="$1"; shift ;;
        --dir) INSTALL_DIR="${2:-}"; shift 2 ;;
        --service) SERVICE_NAME="${2:-}"; shift 2 ;;
        --manifest) MANIFEST_URL="${2:-}"; shift 2 ;;
        --proxy) PROXY_PREFIX="${2:-}"; shift 2 ;;
        --force) FORCE=1; shift ;;
        --no-restart) NO_RESTART=1; shift ;;
        --rollback) ROLLBACK=1; shift ;;
        -h|--help)
            echo "用法: $0 <server|client> [--dir DIR] [--service NAME] [--manifest URL] [--proxy PREFIX] [--force] [--no-restart] [--rollback]"
            exit 0
            ;;
        *) log_err "未知参数: $1"; exit 1 ;;
    esac
done

[ "$(id -u)" -eq 0 ] || { log_err "请使用 root 或 sudo 运行本脚本"; exit 1; }

is_openwrt() { [ -f /etc/openwrt_version ]; }
is_systemd() { command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; }

detect_arch() {
    case "$(uname -m)" in
        x86_64|amd64) echo "amd64" ;;
        aarch64|arm64) echo "arm64" ;;
        armv7*|arm*) echo "armv7" ;;
        *) log_err "不支持的 CPU 架构: $(uname -m)"; exit 1 ;;
    esac
}

detect_systemd_unit_by_bin() {
    local bin_name="$1"
    local unit_file=""
    for dir in /etc/systemd/system /lib/systemd/system /usr/lib/systemd/system; do
        [ -d "$dir" ] || continue
        for f in "$dir"/*.service; do
            [ -f "$f" ] || continue
            local exec_line
            exec_line="$(grep -E '^[[:space:]]*ExecStart=' "$f" | head -n 1 || true)"
            [ -n "$exec_line" ] || continue
            local exe
            exe="$(echo "$exec_line" | sed -E 's/^[[:space:]]*ExecStart=[-@+!]*[[:space:]]*"?([^"[:space:]]+).*/\1/')"
            if [ "$(basename "$exe")" = "$bin_name" ] && [ -f "$exe" ]; then
                echo "$(basename "$f")|${exe}"
                return 0
            fi
        done
    done
    return 1
}

# 若未指定角色，尝试按已安装的二进制自动判断
if [ -z "$ROLE" ]; then
    if detect_systemd_unit_by_bin "aerotunnel-server" >/dev/null 2>&1 || [ -f /opt/aerotunnel-server/aerotunnel-server ] || [ -f /opt/aerotunnel/aerotunnel-server ]; then
        ROLE="server"
    elif detect_systemd_unit_by_bin "aerotunnel-client" >/dev/null 2>&1 || [ -f /opt/aerotunnel-client/aerotunnel-client ] || [ -f /etc/init.d/aerotunnel-client ]; then
        ROLE="client"
    else
        log_err "请指定更新目标：server 或 client（例: curl -fsSL <URL>/update.sh | sudo bash -s -- server）"
        exit 1
    fi
fi

BIN_NAME="aerotunnel-${ROLE}"
BIN_PATH=""

if [ -n "$INSTALL_DIR" ]; then
    BIN_PATH="${INSTALL_DIR%/}/${BIN_NAME}"
else
    if detected="$(detect_systemd_unit_by_bin "$BIN_NAME" 2>/dev/null || true)" && [ -n "$detected" ]; then
        [ -n "$SERVICE_NAME" ] || SERVICE_NAME="${detected%%|*}"
        BIN_PATH="${detected#*|}"
        INSTALL_DIR="$(dirname "$BIN_PATH")"
    else
        for d in "/opt/${BIN_NAME}" "/opt/aerotunnel" "/opt/aerotunnel-test" "$(pwd)"; do
            if [ -f "${d}/${BIN_NAME}" ]; then
                INSTALL_DIR="$d"
                BIN_PATH="${d}/${BIN_NAME}"
                break
            fi
        done
    fi
fi

if [ -z "$BIN_PATH" ] || [ ! -f "$BIN_PATH" ]; then
    log_err "未找到已安装的 ${BIN_NAME}，请通过 --dir <目录> 指定安装目录"
    exit 1
fi

# 优先走新版二进制内置的 -update / -rollback（零外部依赖）
[ -n "$MANIFEST_URL" ] || MANIFEST_URL="$DEFAULT_MANIFEST_URL"
if "$BIN_PATH" -h 2>&1 | grep -q -- '-update'; then
    args=()
    if [ "$ROLLBACK" -eq 1 ]; then
        args+=("-rollback")
    else
        args+=("-update")
        # Non-public default channels (e.g. the VPS test channel) must pass the
        # resolved manifest explicitly so older binaries do not fall back to
        # their compiled GitHub default.
        if [ -n "$MANIFEST_URL" ] && { [ "$MANIFEST_URL" != "$DEFAULT_PUBLIC_MANIFEST_URL" ] || [ -n "${AEROTUNNEL_MANIFEST:-}" ]; }; then
            args+=("-update-url" "$MANIFEST_URL")
        fi
        [ -n "$PROXY_PREFIX" ] && args+=("-update-proxy" "$PROXY_PREFIX")
        [ "$FORCE" -eq 1 ] && args+=("-update-force")
    fi
    [ "$NO_RESTART" -eq 1 ] && args+=("-update-no-restart")
    log_step "使用内置更新引擎执行: ${BIN_PATH} ${args[*]}"
    exec "$BIN_PATH" "${args[@]}"
fi

# 兼容旧版本（尚未内置 -update 参数）的回滚与升级路径
if [ "$ROLLBACK" -eq 1 ]; then
    latest_bak="$(ls -1t "${BIN_PATH}".bak-* 2>/dev/null | head -n 1 || true)"
    [ -n "$latest_bak" ] || { log_err "未找到可回滚备份: ${BIN_PATH}.bak-*"; exit 1; }
    log_step "回滚至 ${latest_bak}"
    cp -f "$BIN_PATH" "${BIN_PATH}.before-rollback-$(date +%Y%m%d-%H%M%S)"
    cp -f "$latest_bak" "${BIN_PATH}.restore"
    chmod 755 "${BIN_PATH}.restore"
    mv -f "${BIN_PATH}.restore" "$BIN_PATH"
    if [ "$NO_RESTART" -eq 0 ]; then
        if is_openwrt && [ "$ROLE" = "client" ] && [ -x /etc/init.d/aerotunnel-client ]; then
            /etc/init.d/aerotunnel-client restart
        elif is_systemd && [ -n "$SERVICE_NAME" ]; then
            systemctl restart "$SERVICE_NAME"
        fi
    fi
    log_ok "已回滚完成（data 目录未改动）"
    "$BIN_PATH" -version || true
    exit 0
fi

[ -n "$MANIFEST_URL" ] || MANIFEST_URL="$DEFAULT_MANIFEST_URL"

apply_proxy() {
    local u="$1"
    if [ -n "$PROXY_PREFIX" ]; then
        echo "${PROXY_PREFIX%/}/${u}"
    else
        echo "$u"
    fi
}

http_get() {
    local url="$1" dest="$2"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --connect-timeout 15 --max-time 300 -o "$dest" "$url"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO "$dest" "$url"
    else
        log_err "需要 curl 或 wget 以下载更新包"
        exit 1
    fi
}

sha256_of() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print tolower($1)}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print tolower($1)}'
    else
        log_err "未找到 sha256sum/shasum，无法校验下载包完整性，已中止更新"
        exit 1
    fi
}

http_try() {
    local url="$1" dest="$2" max_time="${3:-300}"
    rm -f "$dest"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --connect-timeout 10 --max-time "$max_time" -o "$dest" "$url" 2>/dev/null
    elif command -v wget >/dev/null 2>&1; then
        wget -qO "$dest" --timeout=15 --tries=1 "$url" 2>/dev/null
    else
        log_err "需要 curl 或 wget 以下载更新包"
        exit 1
    fi
}

parse_manifest() {
    local file="$1" key="$2"
    LATEST_VER=""
    ASSET_URL=""
    ASSET_SHA=""
    if command -v python3 >/dev/null 2>&1; then
        eval "$(python3 - "$file" "$key" <<'PY'
import json, shlex, sys
m = json.load(open(sys.argv[1], 'r', encoding='utf-8'))
k = sys.argv[2]
a = (m.get('assets') or {}).get(k) or {}
print(f"LATEST_VER={shlex.quote(str(m.get('version', '')).lstrip('vV'))}")
print(f"ASSET_URL={shlex.quote(str(a.get('url', '')))}")
print(f"ASSET_SHA={shlex.quote(str(a.get('sha256', '')).lower())}")
PY
)"
    elif command -v jq >/dev/null 2>&1; then
        LATEST_VER="$(jq -r '.version // ""' "$file" | sed 's/^[vV]//')"
        ASSET_URL="$(jq -r --arg k "$key" '.assets[$k].url // ""' "$file")"
        ASSET_SHA="$(jq -r --arg k "$key" '.assets[$k].sha256 // ""' "$file" | tr 'A-Z' 'a-z')"
    else
        LATEST_VER="$(grep -oE '"version"[[:space:]]*:[[:space:]]*"[^"]+"' "$file" | head -n1 | sed -E 's/.*"([^"]+)"$/\1/; s/^[vV]//')"
        block="$(awk -v key="\"${key}\"" 'index($0,key){f=1} f{print} f && /\}/{exit}' "$file")"
        ASSET_URL="$(echo "$block" | grep -oE '"url"[[:space:]]*:[[:space:]]*"[^"]+"' | head -n1 | sed -E 's/.*"([^"]+)"$/\1/')"
        ASSET_SHA="$(echo "$block" | grep -oE '"sha256"[[:space:]]*:[[:space:]]*"[^"]+"' | head -n1 | sed -E 's/.*"([^"]+)"$/\1/' | tr 'A-Z' 'a-z')"
    fi
}

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

MANIFEST_FILE="${TMP_DIR}/latest.json"
ASSET_KEY="server-linux"
[ "$ROLE" = "client" ] && ASSET_KEY="linux-client"

CANDIDATE_MANIFESTS=()
CANDIDATE_PROXIES=()
if [ -n "$PROXY_PREFIX" ]; then
    CANDIDATE_MANIFESTS+=("$(apply_proxy "$MANIFEST_URL")")
    CANDIDATE_PROXIES+=("$PROXY_PREFIX")
fi
CANDIDATE_MANIFESTS+=("$MANIFEST_URL")
CANDIDATE_PROXIES+=("")
if [ -z "${AEROTUNNEL_MANIFEST:-}" ] && [ "$MANIFEST_URL" = "$DEFAULT_MANIFEST_URL" ] && [ -z "$PROXY_PREFIX" ]; then
    # Public GitHub mirrors only belong to the production default channel;
    # isolated custom/test channels must never mix in GitHub or production URLs.
    if [ "$MANIFEST_URL" = "$DEFAULT_PUBLIC_MANIFEST_URL" ]; then
        MIRRORS="${AEROTUNNEL_MIRRORS:-https://gh-proxy.com/,https://gh-proxy.org/,https://ghproxy.net/,https://ghfast.top/}"
        if [ "$MIRRORS" != "off" ] && [ "$MIRRORS" != "none" ]; then
            IFS=',' read -ra _mirror_arr <<< "$MIRRORS"
            for _m in "${_mirror_arr[@]}"; do
                _m="${_m// /}"; _m="${_m%/}"
                [ -n "$_m" ] || continue
                CANDIDATE_MANIFESTS+=("${_m}/${DEFAULT_MANIFEST_URL}")
                CANDIDATE_PROXIES+=("${_m}/")
            done
        fi
    fi
    FALLBACKS="${AEROTUNNEL_VPS_MANIFEST:-$DEFAULT_FALLBACK_MANIFESTS}"
    if [ "$FALLBACKS" != "off" ] && [ "$FALLBACKS" != "none" ]; then
        IFS=',' read -ra _fb_arr <<< "$FALLBACKS"
        for _fb in "${_fb_arr[@]}"; do
            _fb="${_fb// /}"
            [ -n "$_fb" ] || continue
            CANDIDATE_MANIFESTS+=("$_fb")
            CANDIDATE_PROXIES+=("")
        done
    fi
fi

PKG_FILE="${TMP_DIR}/package.zip"
UPDATED=0
LATEST_VER=""
CUR_VER="$("$BIN_PATH" -version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -n1 || true)"

for i in "${!CANDIDATE_MANIFESTS[@]}"; do
    M_URL="${CANDIDATE_MANIFESTS[$i]}"
    M_PROXY="${CANDIDATE_PROXIES[$i]}"
    log_step "获取更新清单: ${M_URL}"
    if ! http_try "$M_URL" "$MANIFEST_FILE" 20; then
        log_warn "更新清单源不可用，尝试下一个源"
        continue
    fi
    parse_manifest "$MANIFEST_FILE" "$ASSET_KEY"
    if [ -z "$LATEST_VER" ] || [ -z "$ASSET_URL" ] || [ ${#ASSET_SHA} -ne 64 ]; then
        log_warn "更新清单缺少版本、下载地址或合法 SHA-256（资产键: ${ASSET_KEY}），尝试下一个源"
        continue
    fi
    if [ "$FORCE" -eq 0 ] && [ -n "$CUR_VER" ] && [ "$CUR_VER" = "$LATEST_VER" ]; then
        log_ok "当前已是最新版本 v${CUR_VER}，无需更新（强制重装请加 --force）"
        exit 0
    fi
    DL_URL="$ASSET_URL"
    if [ -n "$M_PROXY" ] && [[ "$ASSET_URL" == *github.com/* || "$ASSET_URL" == *githubusercontent.com/* ]]; then
        DL_URL="${M_PROXY%/}/${ASSET_URL}"
    fi
    log_step "发现版本 v${LATEST_VER}（当前 v${CUR_VER:-unknown}），正在下载 ${DL_URL} ..."
    if ! http_try "$DL_URL" "$PKG_FILE" 300; then
        log_warn "下载失败，尝试下一个更新源"
        continue
    fi
    ACTUAL_SHA="$(sha256_of "$PKG_FILE")"
    if [ "$ACTUAL_SHA" != "$ASSET_SHA" ]; then
        log_warn "SHA-256 校验失败（源 ${M_URL}），尝试下一个更新源"
        continue
    fi
    log_ok "SHA-256 校验通过: ${ACTUAL_SHA}"
    UPDATED=1
    break
done
[ "$UPDATED" -eq 1 ] || { log_err "所有更新源均失败，请检查网络或稍后重试"; exit 1; }

ARCH="$(detect_arch)"
WANT_BIN="${BIN_NAME}-linux-${ARCH}"
EXTRACT_DIR="${TMP_DIR}/extract"
mkdir -p "$EXTRACT_DIR"

if command -v unzip >/dev/null 2>&1; then
    unzip -qo "$PKG_FILE" -d "$EXTRACT_DIR"
elif command -v python3 >/dev/null 2>&1; then
    python3 -m zipfile -e "$PKG_FILE" "$EXTRACT_DIR"
else
    log_err "旧版本升级需要 unzip 或 python3 解压 zip（升级至 v1.0.13+ 后将内置零依赖更新引擎）"
    exit 1
fi

NEW_BIN="$(find "$EXTRACT_DIR" -type f \( -name "$WANT_BIN" -o -name "$BIN_NAME" \) | head -n1 || true)"
[ -n "$NEW_BIN" ] || { log_err "更新包中未找到 ${WANT_BIN}"; exit 1; }

STAMP="$(date +%Y%m%d-%H%M%S)"
BAK_PATH="${BIN_PATH}.bak-${STAMP}"
STAGE_PATH="${BIN_PATH}.new-${STAMP}"

cp -f "$NEW_BIN" "$STAGE_PATH"
chmod 755 "$STAGE_PATH"
cp -f "$BIN_PATH" "$BAK_PATH"
mv -f "$STAGE_PATH" "$BIN_PATH"
log_ok "已替换 ${BIN_PATH}（旧版备份: ${BAK_PATH}，data 目录未改动）"

if [ "$NO_RESTART" -eq 0 ]; then
    if is_openwrt && [ "$ROLE" = "client" ] && [ -x /etc/init.d/aerotunnel-client ]; then
        /etc/init.d/aerotunnel-client restart
        log_ok "已重启 OpenWrt 服务 aerotunnel-client"
    elif is_systemd; then
        [ -n "$SERVICE_NAME" ] || {
            [ -f "/etc/systemd/system/${BIN_NAME}.service" ] && SERVICE_NAME="${BIN_NAME}.service"
        }
        if [ -n "$SERVICE_NAME" ]; then
            systemctl restart "$SERVICE_NAME"
            log_ok "已重启 systemd 服务: ${SERVICE_NAME}"
        else
            log_warn "未检测到关联的 systemd 服务，请手动重启进程以生效"
        fi
    else
        log_warn "未检测到托管服务，请手动重启进程以生效"
    fi
fi

"$BIN_PATH" -version || true
