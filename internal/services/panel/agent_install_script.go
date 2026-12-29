package panel

// agentInstallScript is served at /api/agent/install.sh. It installs the
// SingBox Panel Agent under systemd or Alpine's OpenRC; the Agent then installs
// and manages the official sing-box on the host.
const agentInstallScript = `#!/bin/sh
set -eu

DEFAULT_URL=""

# The panel hands out one short command:
#   curl -fsSL <panel>/api/agent/install.sh | sh -s -- --code <code>
# When that runs as an ordinary account, re-download this same script and feed
# it to root through sudo or doas. Re-fetching instead of re-reading stdin is
# deliberate: the invoking shell may already have buffered the rest of a piped
# script, so a child process could otherwise see a truncated installer. Keeping
# the escalation here is what allows the pasted command to stay on one line.
if [ "$(id -u)" != "0" ]; then
  panel_url="$DEFAULT_URL"; previous=""
  for arg in "$@"; do
    [ "$previous" = "--url" ] && panel_url="$arg"
    previous="$arg"
  done
  case "$panel_url" in
    https://*) ;;
    *) echo "--url is required to run the installer as root" >&2; exit 1 ;;
  esac
  for elevate in sudo doas; do
    command -v "$elevate" >/dev/null 2>&1 || continue
    exec "$elevate" sh -c 'if command -v curl >/dev/null 2>&1; then curl -fsSL --proto "=https" --proto-redir "=https" --tlsv1.2 "$0/api/agent/install.sh"; elif wget --help 2>&1 | grep -q -- --https-only; then wget -qO- --https-only --secure-protocol=TLSv1_2 "$0/api/agent/install.sh"; else wget -qO- "$0/api/agent/install.sh"; fi | sh -s -- "$@"' "$panel_url" "$@"
  done
  echo "run this command as root or install sudo/doas" >&2
  exit 1
fi

URL="$DEFAULT_URL"; TOKEN=""; CODE=""; TMP=""; AUTH_CONFIG=""
BIN=/usr/local/bin/singbox-panel-agent
PREV=/usr/local/bin/singbox-panel-agent.prev
CONFIG=/etc/singbox-panel-agent/agent.conf
SYSTEMD_UNIT=/etc/systemd/system/singbox-panel-agent.service
OPENRC_INIT=/etc/init.d/singbox-panel-agent
SERVICE_FILE=""; SERVICE_MANAGER=""
BACKUP_DIR=""; CONFIG_TMP=""; UNIT_TMP=""; RESTORE_TMP=""; STEP_LOG=""
READY=/run/singbox-panel-agent.ready
EXPECTED_READY=/run/singbox-panel-agent.expected-sha256
TRANSACTION_STARTED=0; COMMITTED=0
HAD_BIN=0; HAD_CONFIG=0; HAD_UNIT=0; WAS_ACTIVE=0; WAS_ENABLED=0

TUI=0
if [ -t 1 ] && [ -r /dev/tty ] && [ "${NO_TUI:-0}" != "1" ]; then
  TUI=1
fi
TOTAL_STEPS=7
CURRENT_STEP=0
CURRENT_LABEL=""
STEP_HISTORY=""
FAIL_REASON=""
TIME_SYNC_WARNING=""

ui_bar() {
  pct="$1"
  width=28
  filled=$((pct * width / 100))
  empty=$((width - filled))
  bar=""
  k=0
  while [ "$k" -lt "$filled" ]; do
    bar="${bar}#"
    k=$((k + 1))
  done
  while [ "$empty" -gt 0 ]; do
    bar="${bar}-"
    empty=$((empty - 1))
  done
  printf '[%s] %3d%%' "$bar" "$pct"
}

ui_draw() {
  pct="$1"
  state="${2:-running}"
  [ "$TUI" = "1" ] || return 0
  printf '\033[2J\033[H'
  printf 'SingBox Panel Agent 安装程序\n'
  printf '================================================\n\n'
  printf '进度: %s\n\n' "$(ui_bar "$pct")"
  if [ -n "$STEP_HISTORY" ]; then
    printf '%s' "$STEP_HISTORY"
  fi
  if [ "$state" = "running" ] && [ -n "$CURRENT_LABEL" ]; then
    printf '  [>] (%d/%d) %s ...\n' "$CURRENT_STEP" "$TOTAL_STEPS" "$CURRENT_LABEL"
  fi
}

ui_step() {
  CURRENT_STEP="$1"
  CURRENT_LABEL="$2"
  pct=$(((CURRENT_STEP - 1) * 100 / TOTAL_STEPS))
  if [ "$TUI" = "1" ]; then
    ui_draw "$pct" running
  else
    echo "[$CURRENT_STEP/$TOTAL_STEPS] $CURRENT_LABEL ..."
  fi
}

ui_ok() {
  label="$1"
  detail="${2:-}"
  if [ -n "$detail" ]; then
    STEP_HISTORY="${STEP_HISTORY}  [✓] ${label} (${detail})
"
  else
    STEP_HISTORY="${STEP_HISTORY}  [✓] ${label}
"
  fi
  pct=$((CURRENT_STEP * 100 / TOTAL_STEPS))
  if [ "$TUI" = "1" ]; then
    ui_draw "$pct" done
  elif [ -n "$detail" ]; then
    echo "  OK: $label ($detail)"
  else
    echo "  OK: $label"
  fi
}

ui_warn() {
  label="$1"
  reason="$2"
  STEP_HISTORY="${STEP_HISTORY}  [!] ${label} — ${reason}
"
  if [ -n "$TIME_SYNC_WARNING" ]; then
    TIME_SYNC_WARNING="${TIME_SYNC_WARNING}; ${reason}"
  else
    TIME_SYNC_WARNING="$reason"
  fi
  pct=$((CURRENT_STEP * 100 / TOTAL_STEPS))
  if [ "$TUI" = "1" ]; then
    ui_draw "$pct" done
  else
    echo "warning: $label: $reason" >&2
  fi
}

fail() {
  FAIL_REASON="$1"
  exit 1
}

wait_any_key() {
  [ "$TUI" = "1" ] || return 0
  printf '\n按任意键退出...'
  if command -v stty >/dev/null 2>&1; then
    old_stty="$(stty -g </dev/tty 2>/dev/null || true)"
    if [ -n "$old_stty" ]; then
      stty -echo -icanon min 1 time 0 </dev/tty 2>/dev/null || true
      dd bs=1 count=1 </dev/tty >/dev/null 2>&1 || true
      stty "$old_stty" </dev/tty 2>/dev/null || true
      printf '\n'
      return 0
    fi
  fi
  read -r _ </dev/tty 2>/dev/null || true
  printf '\n'
}

curl_agent() {
  curl --fail --silent --show-error --location \
    --proto '=https' --proto-redir '=https' --tlsv1.2 \
    --connect-timeout 10 --max-time 300 \
    --retry 3 --retry-delay 2 --retry-connrefused "$@"
}

service_prepare() {
  if [ "$SERVICE_MANAGER" = systemd ]; then
    systemctl daemon-reload
  fi
}

service_stop() {
  if [ "$SERVICE_MANAGER" = systemd ]; then
    systemctl stop singbox-panel-agent >/dev/null 2>&1 || true
  else
    rc-service singbox-panel-agent stop >/dev/null 2>&1 || true
  fi
}

service_restart() {
  if [ "$SERVICE_MANAGER" = systemd ]; then
    systemctl restart singbox-panel-agent
  else
    rc-service singbox-panel-agent stop >/dev/null 2>&1 || true
    rc-service singbox-panel-agent start
  fi
}

service_active() {
  if [ "$SERVICE_MANAGER" = systemd ]; then
    systemctl is-active --quiet singbox-panel-agent
  else
    rc-service singbox-panel-agent status >/dev/null 2>&1
  fi
}

service_enabled() {
  if [ "$SERVICE_MANAGER" = systemd ]; then
    systemctl is-enabled --quiet singbox-panel-agent
  else
    [ -e /etc/runlevels/default/singbox-panel-agent ]
  fi
}

service_enable() {
  if [ "$SERVICE_MANAGER" = systemd ]; then
    systemctl enable singbox-panel-agent >/dev/null 2>&1
  else
    rc-update add singbox-panel-agent default >/dev/null 2>&1
  fi
}

service_disable() {
  if [ "$SERVICE_MANAGER" = systemd ]; then
    systemctl disable singbox-panel-agent >/dev/null 2>&1 || true
  else
    rc-update del singbox-panel-agent default >/dev/null 2>&1 || true
  fi
}

http_date_to_iso() {
  printf '%s\n' "$1" | awk '
    {
      gsub(/\r/, "")
      if (NF < 5) exit 1
      d = $2 + 0
      m = tolower($3)
      y = $4
      t = $5
      if (m == "jan") mn = "01"
      else if (m == "feb") mn = "02"
      else if (m == "mar") mn = "03"
      else if (m == "apr") mn = "04"
      else if (m == "may") mn = "05"
      else if (m == "jun") mn = "06"
      else if (m == "jul") mn = "07"
      else if (m == "aug") mn = "08"
      else if (m == "sep") mn = "09"
      else if (m == "oct") mn = "10"
      else if (m == "nov") mn = "11"
      else if (m == "dec") mn = "12"
      else exit 1
      if (d < 1 || d > 31 || y !~ /^[0-9][0-9][0-9][0-9]$/ || t !~ /^[0-9][0-9]:[0-9][0-9]:[0-9][0-9]$/) exit 1
      printf "%s-%s-%02d %s\n", y, mn, d, t
    }
  '
}

verify_time_via_https() {
  HTTP_TIME_STATUS=""
  http_date="$(curl_agent -D - -o /dev/null --max-time 10 "$URL/api/health" 2>/dev/null | awk '
    {
      gsub(/\r/, "")
      if (tolower($0) ~ /^date:[[:space:]]*/) {
        sub(/^[^:]*:[[:space:]]*/, "")
        last = $0
      }
    }
    END { if (last != "") print last }
  ' || true)"
  [ -n "$http_date" ] || return 1
  iso_utc="$(http_date_to_iso "$http_date" 2>/dev/null || true)"
  [ -n "$iso_utc" ] || return 1
  remote_epoch="$(date -u -d "$iso_utc" +%s 2>/dev/null || true)"
  local_epoch="$(date -u +%s 2>/dev/null || true)"
  case "$remote_epoch$local_epoch" in
    *[!0-9]*|'') return 1 ;;
  esac
  drift=$((local_epoch - remote_epoch))
  abs_drift=${drift#-}
  if [ "$abs_drift" -le 15 ]; then
    HTTP_TIME_STATUS="HTTPS 校验通过，偏差 ${abs_drift}s"
    return 0
  fi
  if date -u -s "$iso_utc" >/dev/null 2>&1; then
    local_epoch="$(date -u +%s 2>/dev/null || true)"
    case "$local_epoch" in
      *[!0-9]*|'') ;;
      *)
        drift=$((local_epoch - remote_epoch))
        abs_drift=${drift#-}
        if [ "$abs_drift" -le 15 ]; then
          HTTP_TIME_STATUS="已通过主控 HTTPS 校准"
          return 0
        fi
        ;;
    esac
  fi
  HTTP_TIME_STATUS="与主控 HTTPS 时间偏差 ${abs_drift}s"
  return 1
}

sync_time_utc() {
  ui_step 2 "更新软件包并安装 chrony"
  pkg_err=""
  if command -v apk >/dev/null 2>&1; then
    if ! (apk update && apk add --no-cache chrony tzdata) >"$STEP_LOG" 2>&1; then
      pkg_err="apk 安装 chrony/tzdata 失败"
    fi
  elif command -v apt-get >/dev/null 2>&1; then
    if ! (apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq chrony tzdata) >"$STEP_LOG" 2>&1; then
      pkg_err="apt-get 安装 chrony/tzdata 失败"
    fi
  elif command -v dnf >/dev/null 2>&1; then
    if ! (dnf makecache -q -y && dnf install -y -q chrony tzdata) >"$STEP_LOG" 2>&1; then
      pkg_err="dnf 安装 chrony/tzdata 失败"
    fi
  elif command -v yum >/dev/null 2>&1; then
    if ! (yum makecache -q -y && yum install -y -q chrony tzdata) >"$STEP_LOG" 2>&1; then
      pkg_err="yum 安装 chrony/tzdata 失败"
    fi
  else
    pkg_err="未找到受支持的包管理器"
  fi
  if [ -n "$pkg_err" ]; then
    ui_warn "更新软件包并安装 chrony" "$pkg_err"
  else
    ui_ok "更新软件包并安装 chrony"
  fi

  ui_step 3 "配置 UTC 时区并验证 chrony 时间同步"
  tz_set=0
  if command -v timedatectl >/dev/null 2>&1 && timedatectl set-timezone UTC >/dev/null 2>&1; then
    tz_set=1
  elif command -v setup-timezone >/dev/null 2>&1 && setup-timezone -z UTC >/dev/null 2>&1; then
    tz_set=1
  fi
  if [ "$tz_set" != "1" ] && [ -f /usr/share/zoneinfo/UTC ]; then
    if ln -snf /usr/share/zoneinfo/UTC /etc/localtime && printf 'UTC\n' > /etc/timezone; then
      tz_set=1
    fi
  fi

  if [ "$SERVICE_MANAGER" = systemd ]; then
    systemctl disable --now systemd-timesyncd >/dev/null 2>&1 || true
    chrony_unit=""
    if systemctl list-unit-files chrony.service >/dev/null 2>&1 && systemctl list-unit-files chrony.service | grep -q 'chrony\.service'; then
      chrony_unit=chrony
    elif systemctl list-unit-files chronyd.service >/dev/null 2>&1 && systemctl list-unit-files chronyd.service | grep -q 'chronyd\.service'; then
      chrony_unit=chronyd
    fi
    if [ -n "$chrony_unit" ]; then
      systemctl enable "$chrony_unit" >/dev/null 2>&1 || true
      if ! systemctl is-active --quiet "$chrony_unit" >/dev/null 2>&1; then
        systemctl start "$chrony_unit" >/dev/null 2>&1 || true
      fi
    fi
  else
    rc-update add chronyd default >/dev/null 2>&1 || true
    if ! rc-service chronyd status >/dev/null 2>&1; then
      rc-service chronyd start >/dev/null 2>&1 || true
    fi
  fi

  tz_now="$(date +%Z 2>/dev/null || true)"
  tz_ok=0
  if [ "$tz_now" = "UTC" ] || [ "$tz_now" = "GMT" ]; then
    tz_ok=1
  fi

  sync_ok=0
  sync_err=""
  sync_note=""
  if command -v chronyc >/dev/null 2>&1; then
    tracking="$(chronyc tracking 2>/dev/null || true)"
    if [ -n "$tracking" ] && printf '%s\n' "$tracking" | grep -Eq 'Leap status[[:space:]]*:[[:space:]]*Normal'; then
      sync_ok=1
    else
      chronyc -a burst 4/4 >/dev/null 2>&1 || true
      sync_try=0
      while [ "$sync_try" -lt 8 ]; do
        sleep 1
        tracking="$(chronyc tracking 2>/dev/null || true)"
        if [ -n "$tracking" ] && printf '%s\n' "$tracking" | grep -Eq 'Leap status[[:space:]]*:[[:space:]]*Normal'; then
          sync_ok=1
          break
        fi
        sync_try=$((sync_try + 1))
      done
    fi
    if [ "$sync_ok" = "1" ]; then
      chronyc -a makestep >/dev/null 2>&1 || true
    else
      sync_err="chrony 暂未完成 NTP 同步（可能仍在初次校时、UDP 123 被拦截或容器权限受限）"
    fi
  else
    sync_err="未检测到 chronyc，无法验证时间同步"
  fi

  if [ "$sync_ok" != "1" ]; then
    if verify_time_via_https; then
      sync_ok=1
      sync_err=""
      sync_note="$HTTP_TIME_STATUS"
    elif [ -n "$HTTP_TIME_STATUS" ]; then
      sync_err="chrony 暂未完成 NTP 同步，且${HTTP_TIME_STATUS}（可能 UDP 123 被拦截或容器权限受限）"
    fi
  fi

  if [ "$tz_ok" = "1" ] && [ "$sync_ok" = "1" ]; then
    if [ -n "$sync_note" ]; then
      ui_ok "UTC 时区与时间同步已验证" "$(date -u '+%Y-%m-%d %H:%M:%S UTC') · $sync_note"
    else
      ui_ok "UTC 时区与时间同步已验证" "$(date -u '+%Y-%m-%d %H:%M:%S UTC')"
    fi
  else
    err_detail=""
    if [ "$tz_ok" != "1" ]; then
      err_detail="时区未切换为 UTC（当前: ${tz_now:-未知}）"
    fi
    if [ -n "$sync_err" ]; then
      if [ -n "$err_detail" ]; then
        err_detail="${err_detail}；${sync_err}"
      else
        err_detail="$sync_err"
      fi
    fi
    ui_warn "UTC 时区与时间同步" "$err_detail"
  fi
}

restore_target() {
  target="$1"; backup="$2"; existed="$3"
  if [ "$existed" = "1" ]; then
    RESTORE_TMP="$(mktemp "$(dirname "$target")/.singbox-panel-restore.XXXXXX")" || return 1
    cp -p "$backup" "$RESTORE_TMP" || return 1
    mv -f "$RESTORE_TMP" "$target" || return 1
    RESTORE_TMP=""
  else
    rm -f "$target" || return 1
  fi
}

cleanup() {
  status=$?
  trap - EXIT HUP INT TERM
  set +e
  rollback_note=""
  if [ "$TRANSACTION_STARTED" = "1" ] && [ "$COMMITTED" != "1" ]; then
    service_stop
    rollback_failed=0
    restore_target "$BIN" "$BACKUP_DIR/bin" "$HAD_BIN" || rollback_failed=1
    restore_target "$CONFIG" "$BACKUP_DIR/config" "$HAD_CONFIG" || rollback_failed=1
    restore_target "$SERVICE_FILE" "$BACKUP_DIR/unit" "$HAD_UNIT" || rollback_failed=1
    service_prepare >/dev/null 2>&1 || rollback_failed=1
    if [ "$WAS_ENABLED" = "1" ]; then
      service_enable || rollback_failed=1
    else
      service_disable
    fi
    if [ "$WAS_ACTIVE" = "1" ]; then
      service_restart >/dev/null 2>&1 || rollback_failed=1
    fi
    if [ "$rollback_failed" = "1" ]; then
      rollback_note="自动回滚未完全成功，请检查备份目录：$BACKUP_DIR"
      BACKUP_DIR=""
    else
      rollback_note="已自动回滚到安装前的 Agent 与配置"
    fi
  fi

  if [ "$status" = "0" ]; then
    if [ "$TUI" = "1" ]; then
      ui_draw 100 done
      printf '\n结果: 安装成功，singbox-panel-agent 已启动并连接主控。\n'
      if [ -n "$TIME_SYNC_WARNING" ]; then
        printf '提示: 时区或时间同步存在异常 — %s\n' "$TIME_SYNC_WARNING"
      fi
    else
      echo "singbox-panel-agent installed and connected."
    fi
  else
    if [ -n "$CURRENT_LABEL" ]; then
      STEP_HISTORY="${STEP_HISTORY}  [✗] ${CURRENT_LABEL}
"
    fi
    pct=$((CURRENT_STEP * 100 / TOTAL_STEPS))
    if [ "$TUI" = "1" ]; then
      ui_draw "$pct" failed
      printf '\n结果: 安装失败（退出码 %d）\n' "$status"
    else
      echo "Agent installation failed (exit $status)" >&2
    fi
    if [ -n "$FAIL_REASON" ]; then
      printf '原因: %s\n' "$FAIL_REASON" >&2
    fi
    if [ -n "$TIME_SYNC_WARNING" ]; then
      printf '时区同步告警: %s\n' "$TIME_SYNC_WARNING" >&2
    fi
    if [ -n "$STEP_LOG" ] && [ -s "$STEP_LOG" ]; then
      printf '详细报错:\n' >&2
      tail -n 10 "$STEP_LOG" >&2
    fi
    if [ -n "$rollback_note" ]; then
      printf '回滚状态: %s\n' "$rollback_note" >&2
    fi
  fi

  [ -z "$TMP" ] || rm -f "$TMP"
  [ -z "$CONFIG_TMP" ] || rm -f "$CONFIG_TMP"
  [ -z "$UNIT_TMP" ] || rm -f "$UNIT_TMP"
  [ -z "$RESTORE_TMP" ] || rm -f "$RESTORE_TMP"
  [ -z "$AUTH_CONFIG" ] || rm -f "$AUTH_CONFIG"
  [ -z "$STEP_LOG" ] || rm -f "$STEP_LOG"
  [ "$COMMITTED" = "1" ] || rm -f "$EXPECTED_READY"
  [ -z "$BACKUP_DIR" ] || rm -rf "$BACKUP_DIR"

  wait_any_key
  exit "$status"
}
trap cleanup EXIT
trap 'FAIL_REASON="用户中断安装"; exit 1' HUP INT TERM

while [ $# -gt 0 ]; do
  case "$1" in
    --url|--token|--code)
      [ $# -ge 2 ] && [ -n "$2" ] || fail "$1 requires a value"
      case "$1" in
        --url) URL="$2" ;;
        --token) TOKEN="$2" ;;
        --code) CODE="$2" ;;
      esac
      shift 2
      ;;
    --insecure) fail "--insecure is disabled in production" ;;
    *) fail "unknown option: $1" ;;
  esac
done
[ "$(id -u)" = "0" ] || fail "must run as root"
case "$URL" in
  https://*) ;;
  *) fail "--url must be a non-empty HTTPS URL" ;;
esac
case "$URL" in
  *[[:space:]]*) fail "--url must not contain whitespace" ;;
esac

STEP_LOG="$(mktemp /tmp/.singbox-panel-agent-step.XXXXXX)"

ui_step 1 "检查运行环境与依赖"
if ! command -v curl >/dev/null 2>&1; then
  if command -v apk >/dev/null 2>&1; then
    apk add --no-cache curl ca-certificates >"$STEP_LOG" 2>&1 || fail "安装 curl 失败"
  elif command -v apt-get >/dev/null 2>&1; then
    (apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y curl ca-certificates) >"$STEP_LOG" 2>&1 || fail "安装 curl 失败"
  elif command -v dnf >/dev/null 2>&1; then
    dnf install -y curl ca-certificates >"$STEP_LOG" 2>&1 || fail "安装 curl 失败"
  elif command -v yum >/dev/null 2>&1; then
    yum install -y curl ca-certificates >"$STEP_LOG" 2>&1 || fail "安装 curl 失败"
  else
    fail "curl is required and no supported package manager was found"
  fi
fi

if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
  SERVICE_MANAGER=systemd
  SERVICE_FILE=$SYSTEMD_UNIT
elif command -v rc-service >/dev/null 2>&1 && command -v rc-update >/dev/null 2>&1 && [ -d /etc/init.d ]; then
  SERVICE_MANAGER=openrc
  SERVICE_FILE=$OPENRC_INIT
else
  fail "systemd or OpenRC is required"
fi

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) GOARCH=amd64 ;;
  aarch64|arm64) GOARCH=arm64 ;;
  *) fail "unsupported arch: $ARCH" ;;
esac
ui_ok "检查运行环境与依赖" "$SERVICE_MANAGER / $GOARCH"

sync_time_utc

ui_step 4 "换取节点长期凭证"
if [ -z "$TOKEN" ]; then
  [ -n "$CODE" ] || fail "missing one-time registration code"
  TOKEN="$(curl_agent -X POST --data-urlencode "code=$CODE" "$URL/api/agent/register" 2>"$STEP_LOG")" || fail "一次性安装码换取凭证失败（可能已过期或已被使用）"
fi
case "$TOKEN" in
  *[!0-9a-fA-F]*|'') fail "panel returned an invalid Agent token" ;;
esac
[ "${#TOKEN}" -ge 32 ] && [ "${#TOKEN}" -le 128 ] || fail "panel returned an invalid Agent token length"

# Keep the long-lived token out of curl's argv (and therefore /proc/*/cmdline).
AUTH_CONFIG="$(mktemp /tmp/.singbox-panel-agent-auth.XXXXXX)"
chmod 600 "$AUTH_CONFIG"
printf 'header = "Authorization: Bearer %s"\n' "$TOKEN" > "$AUTH_CONFIG"
ui_ok "换取节点长期凭证"

ui_step 5 "下载并校验 Agent ($GOARCH)"
mkdir -p /usr/local/bin
TMP="$(mktemp /usr/local/bin/.singbox-panel-agent.XXXXXX)"
curl_agent --config "$AUTH_CONFIG" "$URL/api/agent/download?arch=$GOARCH" -o "$TMP" 2>"$STEP_LOG" || fail "下载 Agent 二进制失败"
EXPECTED="$(curl_agent --config "$AUTH_CONFIG" "$URL/api/agent/checksum?arch=$GOARCH" 2>"$STEP_LOG" | tr -d '[:space:]')" || fail "获取 Agent 校验和失败"
case "$EXPECTED" in
  *[!0-9a-fA-F]*|'') fail "invalid Agent checksum" ;;
esac
[ "${#EXPECTED}" = "64" ] || fail "invalid Agent checksum length"
if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "$TMP" | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then
  ACTUAL="$(shasum -a 256 "$TMP" | awk '{print $1}')"
elif command -v openssl >/dev/null 2>&1; then
  ACTUAL="$(openssl dgst -sha256 "$TMP" | awk '{print $NF}')"
else
  fail "sha256sum, shasum or openssl is required"
fi
[ "$(printf '%s' "$ACTUAL" | tr 'A-F' 'a-f')" = "$(printf '%s' "$EXPECTED" | tr 'A-F' 'a-f')" ] || fail "Agent SHA256 mismatch"
chmod 755 "$TMP"
"$TMP" --version | grep -q '^singbox-panel-agent ' || fail "invalid Agent binary"
ui_ok "下载并校验 Agent ($GOARCH)"

ui_step 6 "写入配置并注册系统服务"
mkdir -p /etc/singbox-panel-agent /var/lib/singbox-panel-agent "$(dirname "$SERVICE_FILE")"
BACKUP_DIR="$(mktemp -d /var/lib/singbox-panel-agent/.install-rollback.XXXXXX)"
chmod 700 "$BACKUP_DIR"
if [ -f "$BIN" ]; then cp -p "$BIN" "$BACKUP_DIR/bin"; HAD_BIN=1; fi
if [ -f "$CONFIG" ]; then cp -p "$CONFIG" "$BACKUP_DIR/config"; HAD_CONFIG=1; fi
if [ -f "$SERVICE_FILE" ]; then cp -p "$SERVICE_FILE" "$BACKUP_DIR/unit"; HAD_UNIT=1; fi
if service_active; then WAS_ACTIVE=1; fi
if service_enabled; then WAS_ENABLED=1; fi
TRANSACTION_STARTED=1

# Stop any lingering self-update watchdog before replacing the Agent binary
# so an older upgrade transaction cannot roll back or stop this installation.
if [ "$SERVICE_MANAGER" = systemd ]; then
  systemctl stop singbox-panel-agent-upgrade.service >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/singbox-panel-agent-upgrade.service
elif [ -f /run/singbox-panel-agent-upgrade.pid ]; then
  UPGRADE_PID="$(cat /run/singbox-panel-agent-upgrade.pid 2>/dev/null || true)"
  if [ -n "$UPGRADE_PID" ] && [ -r "/proc/$UPGRADE_PID/cmdline" ] && tr '\0' ' ' < "/proc/$UPGRADE_PID/cmdline" 2>/dev/null | grep -q 'singbox-panel-agent-upgrade'; then
    kill "$UPGRADE_PID" >/dev/null 2>&1 || true
  fi
fi
rm -f /run/singbox-panel-agent-upgrade.sh /run/singbox-panel-agent-upgrade.pid

printf '%s\n' "$ACTUAL" > "$EXPECTED_READY"
chmod 644 "$EXPECTED_READY"
mv -f "$TMP" "$BIN"
TMP=""

CONFIG_TMP="$(mktemp /etc/singbox-panel-agent/.agent.conf.XXXXXX)"
umask 077
printf 'URL=%s\nTOKEN=%s\n' "$URL" "$TOKEN" > "$CONFIG_TMP"
chmod 600 "$CONFIG_TMP"
mv -f "$CONFIG_TMP" "$CONFIG"
CONFIG_TMP=""

if [ "$SERVICE_MANAGER" = systemd ]; then
  UNIT_TMP="$(mktemp /etc/systemd/system/.singbox-panel-agent.service.XXXXXX)"
  cat > "$UNIT_TMP" <<EOF
[Unit]
Description=SingBox Panel Agent
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=0

[Service]
ExecStart=/usr/local/bin/singbox-panel-agent --config /etc/singbox-panel-agent/agent.conf
Restart=always
RestartSec=5s
LimitNOFILE=infinity
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectClock=true
LockPersonality=true
RestrictRealtime=true

[Install]
WantedBy=multi-user.target
EOF
  chmod 644 "$UNIT_TMP"
else
  UNIT_TMP="$(mktemp /etc/init.d/.singbox-panel-agent.XXXXXX)"
  cat > "$UNIT_TMP" <<EOF
#!/sbin/openrc-run
description="SingBox Panel Agent"
supervisor="supervise-daemon"
command="/usr/local/bin/singbox-panel-agent"
command_args="--config /etc/singbox-panel-agent/agent.conf"
command_user="root"
pidfile="/run/singbox-panel-agent.pid"
rc_cgroup_cleanup="NO"
respawn_delay=5
respawn_max=0
output_log="/var/log/singbox-panel-agent.log"
error_log="/var/log/singbox-panel-agent.log"
umask 0077

depend() {
  after net
}
EOF
  chmod 755 "$UNIT_TMP"
fi
mv -f "$UNIT_TMP" "$SERVICE_FILE"
UNIT_TMP=""

service_prepare >"$STEP_LOG" 2>&1 || fail "重载服务管理器配置失败"
service_enable >"$STEP_LOG" 2>&1 || fail "启用 Agent 开机自启失败"
ui_ok "写入配置并注册系统服务"

ui_step 7 "启动 Agent 并等待上线连接主控"
rm -f "$READY"
service_restart >"$STEP_LOG" 2>&1 || fail "启动 Agent 服务失败"
i=0
while [ "$i" -lt 30 ]; do
  READY_SHA="$(sed -n '2p' "$READY" 2>/dev/null || true)"
  if service_active && [ "$READY_SHA" = "$ACTUAL" ]; then
    COMMITTED=1
    rm -f "$PREV" "$EXPECTED_READY"
    rm -rf "$BACKUP_DIR"
    BACKUP_DIR=""
    ui_ok "启动 Agent 并等待上线连接主控"
    exit 0
  fi
  i=$((i + 1))
  sleep 2
done
fail "新 Agent 启动后未能在 60 秒内连接主控，请检查网络或面板地址"
`
