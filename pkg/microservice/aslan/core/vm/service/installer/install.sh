#!/bin/sh
set -eu

fail() { echo "$*" >&2; exit 1; }
started=$(date +%s)
progress() {
    printf '[%s] %s\n' "$(date +%H:%M:%S)" "$1"
}
server_url='__ZADIG_SERVER_URL__'
resource_url='__ZADIG_RESOURCE_URL__'
version='__ZADIG_AGENT_VERSION__'
token= download_url= workspace=
while [ "$#" -gt 0 ]; do
    case "$1" in
        --upgrade) shift; continue ;; # Existing agents are detected automatically.
        --server-url|--token|--download-url|--work-dir)
            [ "$#" -ge 2 ] || fail "Missing value for $1"
            case "$1" in
                --server-url) server_url=$2 ;;
                --token) token=$2 ;;
                --download-url) download_url=$2 ;;
                --work-dir) workspace=$2 ;;
            esac
            shift 2 ;;
        *) fail "Unknown argument: $1" ;;
    esac
done
[ -n "$server_url" ] && [ -n "$token" ] || fail 'server-url and token are required'
progress "Checking system and permissions..."
case "$(uname -s)" in
    Linux) platform=linux ;;
    Darwin) platform=darwin ;;
    *) fail 'Only Linux and macOS are supported by this installer; use PowerShell on Windows' ;;
esac
case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) fail 'Unsupported CPU architecture; supported architectures are amd64 and arm64' ;;
esac
if [ -z "$download_url" ]; then
    case "$version" in ''|*[!a-zA-Z0-9._+-]*) fail 'Invalid agent release version' ;; esac
    download_url="${resource_url%/}/zadig-agent-$platform-$arch-v$version"
fi
for url in "$server_url" "$download_url"; do
    case "$url" in http://?*|https://?*) ;; *) fail 'Installation requires an HTTP(S) URL' ;; esac
    case "$url" in *\?*|*\#*|*[[:space:]]*) fail 'URLs must not contain whitespace, query or fragment' ;; esac
    authority=${url#*://}; authority=${authority%%/*}
    case "$authority" in ''|*@*) fail 'URL host is missing or contains credentials' ;; esac
done
command -v curl >/dev/null 2>&1 || fail 'curl is required'
caller_uid=$(id -u)
run_as_root() {
    if [ "$caller_uid" = 0 ]; then "$@"; else sudo -H "$@"; fi
}
if [ "$caller_uid" != 0 ]; then
    command -v sudo >/dev/null 2>&1 || fail 'Run this installer as root or install sudo'
    sudo -H true
fi
agent=/usr/local/bin/zadig-agent
if [ -n "$workspace" ]; then
    # The installed agent reads root's account home even when sudo preserves HOME.
    configured=$(run_as_root sh -c 'if [ -f ~root/.zadig-agent/agent_config.yaml ]; then echo yes; fi')
    if [ "$configured" = yes ]; then workspace=; fi
fi
# Legacy agents watched ~/.zadig-agent/.stop and did not hold the instance lock.
# Inspect executable names only; the command line may contain the registration token.
find_agent() {
    stopping=${1:-}
    processes=$(run_as_root ps -A -ww -o pid=,uid=,comm=) || fail 'Cannot inspect running agents'
    matches=$(printf '%s\n' "$processes" | awk -v agent="$agent" '
        NF == 3 && ($3 == agent || $3 == "zadig-agent") { print $1, $2 }
    ')
    set -- $matches
    [ "$#" -gt 0 ] || return 0
    [ "$#" -eq 2 ] || fail 'Multiple Zadig Agent processes found; stop them before installing'
    if [ "$platform" = linux ]; then
        executable=$(run_as_root readlink "/proc/$1/exe") || {
            # The process can exit between ps and readlink.
            [ ! -d "/proc/$1" ] && return 0
            # During exit, /proc/PID/exe can disappear before the PID does.
            # Keep waiting for the verified process; do not consider it stopped yet.
            if [ "$1:$2" = "$stopping" ]; then
                echo "$stopping"
                return 0
            fi
            fail "Cannot verify executable for PID $1; retry installation"
        }
        # A running Linux process keeps its executable open after unlink.
        case "$executable" in
            "$agent"|"$agent (deleted)") ;;
            *) fail "Agent PID $1 runs from another path; stop it before installing" ;;
        esac
    fi
    echo "$1:$2"
}
as_owner() {
    uid=$1
    shift
    if [ "$uid" = "$caller_uid" ]; then
        "$@"
    elif [ "$uid" = 0 ]; then
        run_as_root "$@"
    else
        command -v sudo >/dev/null 2>&1 || fail "Stop the agent as UID $uid before installing; sudo is unavailable"
        sudo -H -u "#$uid" "$@"
    fi
}
stop_existing_agent() {
    running=$1
    tool=$2
    if [ -n "$running" ]; then
        owner=${running#*:}
        progress "Stopping Zadig Agent (PID ${running%:*}, UID $owner)..."
        as_owner "$owner" "$tool" stop
        remaining=60
        while [ "$remaining" -gt 0 ]; do
            sleep 1
            current=$(find_agent "$running")
            [ -n "$current" ] || break
            [ "$current" = "$running" ] || fail 'Agent restarted during installation; stop it before retrying'
            remaining=$((remaining - 1))
        done
        [ "$remaining" -gt 0 ] || fail 'Existing agent did not exit within 60 seconds; executable unchanged'
    fi
    run_as_root "$tool" wait-for-stop
}
# New agents record the PID that completed the heartbeat, even if it arrived
# before install returned. Older agents need a fresh config write instead.
wait_for_heartbeat() {
    progress "Waiting for the new agent to connect to Zadig..."
    run_as_root touch "$backup/started"
    since=$(date +%s)
    report_at=5
    remaining=60
    while [ "$remaining" -gt 0 ]; do
        health=$(run_as_root sh -c '
            if [ -e "$1/.disconnected" ]; then echo disconnected; exit; fi
            file="$1/agent_config.yaml"
            if [ -f "$file" ]; then
                if test "$file" -nt "$2/started"; then echo fresh; fi
                grep -E "^(status: (init|registered|running|abnormal|stop)|heartbeat_pid: [0-9]+)$" "$file" || :
            fi
        ' sh "$config_dir" "$backup" | awk '
            /^disconnected$/ { status="disconnected" }
            /^fresh$/ { fresh=1 }
            /^status:/ { status=$2 }
            /^heartbeat_pid:/ { pid=$2 }
            END {
                if (status == "running" && pid) print "pid:" pid
                else if (status == "running" && fresh) print "legacy"
                else if (status == "running" || !status) print "pending"
                else print status
            }
        ')
        elapsed=$(($(date +%s) - since))
        case "$health" in
            disconnected)
                disconnected=yes
                was_connected=no
                fail 'Agent disconnected while waiting for a heartbeat' ;;
            pid:*|legacy)
                current=$(find_agent)
                case "$current" in
                    *:0) if [ "$health" = legacy ] || [ "$health" = "pid:${current%:*}" ]; then return 0; fi ;;
                esac
                health="waiting for matching process" ;;
        esac
        if [ "$elapsed" -ge "$report_at" ]; then
            current=$(find_agent)
            pid=${current%:*}
            progress "Waiting for heartbeat (${elapsed}s, agent PID: ${pid:-not running}, status: $health)..."
            report_at=$((elapsed + 5))
        fi
        [ "$elapsed" -lt 60 ] || break
        remaining=$((remaining - 1))
        sleep 1
    done
    fail "New agent did not confirm a heartbeat within 60 seconds; check $config_dir/log/service.log and zadig-agent.log"
}

restore_agent() {
    progress "Restoring the previous agent..."
    if [ "$replaced" = yes ]; then
        if run_as_root test -f "$config_dir/service.json"; then
            if run_as_root test -f "$backup/service.json"; then
                run_as_root "$agent" service stop
            else
                run_as_root "$agent" service uninstall
            fi
        fi
        current=$(find_agent)
        stop_existing_agent "$current" "$agent"
        run_as_root mv -f "$backup/previous" "$agent"
        for name in agent_config.yaml service.json; do
            if run_as_root test -f "$backup/$name"; then
                run_as_root mv -f "$backup/$name" "$config_dir/$name"
            else
                run_as_root rm -f "$config_dir/$name"
            fi
        done
    else
        current=$(find_agent)
        [ -z "$current" ] || fail 'Agent is still running; inspect its status before retrying'
    fi
    run_as_root rm -f "$config_dir/.stop"
    if [ "$disconnected" = yes ]; then
        run_as_root touch "$config_dir/.disconnected"
    else
        run_as_root rm -f "$config_dir/.disconnected"
    fi
    if [ -n "$previous" ] && [ "$was_connected" = yes ]; then
        old_uid=${previous#*:}
        if [ "$old_uid" != 0 ]; then
            as_owner "$old_uid" sh -c 'rm -f "$HOME/.zadig-agent/.disconnected" "$HOME/.zadig-agent/.stop"'
        fi
        if [ "$old_uid" = 0 ] && run_as_root grep -Eq '"backend"[[:space:]]*:[[:space:]]*"(systemd|launchd)"' "$config_dir/service.json" 2>/dev/null; then
            run_as_root "$agent" service start
        else
            as_owner "$old_uid" sh -c 'nohup "$1" start </dev/null >/dev/null 2>&1 &' sh "$agent"
        fi
        remaining=10
        while [ "$remaining" -gt 0 ]; do
            sleep 1
            current=$(find_agent)
            case "$current" in *:"$old_uid") break ;; esac
            remaining=$((remaining - 1))
        done
        [ "$remaining" -gt 0 ] || fail 'Previous executable restored but restart could not be confirmed'
    fi
    progress "Previous executable restored."
}

agent_file=$(mktemp)
agent_stage=
backup=
rollback=no
replaced=no
cleanup() {
    result=$?
    trap - EXIT
    rm -f "$agent_file" || echo "Cannot remove $agent_file" >&2
    if [ -n "$agent_stage" ]; then run_as_root rm -f "$agent_stage" || echo "Cannot remove $agent_stage" >&2; fi
    if [ "$rollback" = yes ]; then
        echo "Installation failed. Recovery files: $backup" >&2
        restore_agent
    fi
    if [ -n "$backup" ]; then
        run_as_root rm -f "$backup/previous" "$backup/agent_config.yaml" "$backup/service.json" "$backup/started" &&
        run_as_root rmdir "$backup" || echo "Could not remove backup directory: $backup" >&2
    fi
    exit "$result"
}
trap cleanup EXIT
progress "Downloading Zadig Agent ($platform/$arch)..."
download_started=$(date +%s)
meter=--silent
if [ -t 2 ]; then meter=--progress-bar; fi
# Never forward the agent token to a redirect target, even if curlrc enables -L.
status=$(curl -q --compressed --proto '=http,https' -fS "$meter" -w '%{http_code}' \
    -H "X-Zadig-Agent-Token: $token" "$download_url" -o "$agent_file")
[ "$status" = 200 ] || fail "Agent download returned HTTP $status; use a direct download URL"
progress "Download complete ($(($(date +%s) - download_started))s)."
progress "Preparing the executable..."
run_as_root mkdir -p /usr/local/bin
agent_stage=$(run_as_root mktemp /usr/local/bin/.zadig-agent-install-XXXXXX)
run_as_root install -m 755 "$agent_file" "$agent_stage"
run_as_root "$agent_stage" upgrade-probe >/dev/null
if [ -L "$agent" ] || { [ -e "$agent" ] && [ ! -f "$agent" ]; }; then
    fail 'Refusing to replace a non-regular agent file'
fi
previous=$(find_agent)
config_dir=$(run_as_root sh -c 'echo ~root/.zadig-agent')
launchd=no
if [ "$platform" = darwin ] &&
    run_as_root grep -Eq '"backend"[[:space:]]*:[[:space:]]*"launchd"' "$config_dir/service.json" 2>/dev/null; then
    run_as_root grep -Eq '"executable"[[:space:]]*:[[:space:]]*"/usr/local/bin/zadig-agent"' "$config_dir/service.json" ||
        fail 'Existing launchd service uses another executable; check service.json'
    launchd=yes
fi
if [ -f "$agent" ]; then
    progress "Backing up the existing agent..."
    backup=$(run_as_root mktemp -d /usr/local/bin/.zadig-agent-backup-XXXXXX)
    run_as_root cp -p "$agent" "$backup/previous"
    disconnected=no
    if run_as_root test -e "$config_dir/.disconnected"; then disconnected=yes; fi
    was_connected=yes
    if [ "${previous#*:}" = 0 ]; then
        if [ "$disconnected" = yes ]; then was_connected=no; fi
    elif [ -n "$previous" ] && as_owner "${previous#*:}" sh -c 'test -e "$HOME/.zadig-agent/.disconnected"'; then
        was_connected=no
    fi
    rollback=yes
fi
# Unload even a crash-looping service with no live PID. Stopping only the
# process leaves launchd holding the previous binary's launch constraints.
running_before_stop=$previous
if [ "$launchd" = yes ]; then
    progress "Unloading the previous Zadig Agent from launchd..."
    run_as_root "$agent_stage" service stop
    running_before_stop=$(find_agent)
fi
stop_existing_agent "$running_before_stop" "$agent_stage"
if [ -n "$backup" ]; then
    # Snapshot configuration only after the old heartbeat writer has exited.
    for name in agent_config.yaml service.json; do
        if run_as_root test -f "$config_dir/$name"; then
            run_as_root cp -p "$config_dir/$name" "$backup/$name"
        fi
    done
fi
current=$(find_agent)
[ -z "$current" ] || fail 'Agent is still running; executable unchanged'
progress "Installing the executable..."
run_as_root mv -f "$agent_stage" "$agent"
agent_stage=
replaced=yes
set -- install --server-url "$server_url" --token "$token"
if [ -n "$workspace" ]; then set -- "$@" --work-dir "$workspace"; fi
if run_as_root grep -Eq '"auto_start"[[:space:]]*:[[:space:]]*false' "$config_dir/service.json" 2>/dev/null; then
    set -- "$@" --auto-start=false
fi
progress "Running agent setup..."
run_as_root "$agent" "$@"
if [ -n "$backup" ]; then
    wait_for_heartbeat
    rollback=no
    progress "Heartbeat confirmed. Removing installation backup..."
fi
progress "Installer finished in $(($(date +%s) - started))s."
