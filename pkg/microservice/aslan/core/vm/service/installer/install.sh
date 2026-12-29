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
            fail "Cannot verify executable for PID $1; retry installation"
        }
        [ "$executable" != "$agent (deleted)" ] || fail "Agent PID $1 still uses a deleted executable; stop it before installing"
        [ "$executable" = "$agent" ] || fail "Agent PID $1 runs from another path; stop it before installing"
    fi
    echo "$1:$2"
}
stop_existing_agent() {
    running=$(find_agent)
    if [ -n "$running" ]; then
        owner=${running#*:}
        progress "Stopping Zadig Agent (PID ${running%:*}, UID $owner)..."
        if [ "$owner" = "$caller_uid" ]; then
            "$agent_stage" stop
        elif [ "$owner" = 0 ]; then
            run_as_root "$agent_stage" stop
        else
            command -v sudo >/dev/null 2>&1 || fail "Stop the agent as UID $owner before installing; sudo is unavailable"
            sudo -H -u "#$owner" "$agent_stage" stop
        fi
        remaining=60
        while [ "$remaining" -gt 0 ]; do
            sleep 1
            current=$(find_agent)
            [ -n "$current" ] || break
            [ "$current" = "$running" ] || fail 'Agent restarted during installation; stop it before retrying'
            remaining=$((remaining - 1))
        done
        [ "$remaining" -gt 0 ] || fail 'Existing agent did not exit within 60 seconds; executable unchanged'
    fi
    run_as_root "$agent_stage" wait-for-stop
}
agent_file=$(mktemp)
agent_stage=
cleanup() {
    rm -f "$agent_file"
    if [ -n "$agent_stage" ]; then run_as_root rm -f "$agent_stage"; fi
}
trap cleanup EXIT
progress "Downloading Zadig Agent ($platform/$arch)..."
download_started=$(date +%s)
meter=--silent
if [ -t 2 ]; then meter=--progress-bar; fi
# Never forward the agent token to a redirect target, even if curlrc enables -L.
status=$(curl -q --compressed --proto '=http,https' -fS "$meter" --no-location -w '%{http_code}' \
    -H "X-Zadig-Agent-Token: $token" "$download_url" -o "$agent_file")
[ "$status" = 200 ] || fail "Agent download returned HTTP $status; use a direct download URL"
progress "Download complete ($(($(date +%s) - download_started))s)."
progress "Preparing the executable..."
run_as_root mkdir -p /usr/local/bin
agent_stage=$(run_as_root mktemp /usr/local/bin/.zadig-agent-install-XXXXXX)
run_as_root install -m 755 "$agent_file" "$agent_stage"
run_as_root "$agent_stage" upgrade-probe >/dev/null
if [ -e "$agent" ] || [ -L "$agent" ]; then
    [ -f "$agent" ] && [ ! -L "$agent" ] || fail 'Refusing to replace a non-regular agent file'
    stop_existing_agent
    progress "Backing up the existing agent..."
    run_as_root cp -p "$agent" "$agent.previous-$(date +%s)-$$"
    current=$(find_agent)
    [ -z "$current" ] || fail 'Agent is still running; executable unchanged'
fi
progress "Installing the executable..."
run_as_root mv -f "$agent_stage" "$agent"
agent_stage=
set -- install --server-url "$server_url" --token "$token"
if [ -n "$workspace" ]; then set -- "$@" --work-dir "$workspace"; fi
progress "Running agent setup..."
run_as_root "$agent" "$@"
progress "Installer finished in $(($(date +%s) - started))s."
