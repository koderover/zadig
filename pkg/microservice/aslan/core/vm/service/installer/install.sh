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
token= download_url= workspace= upgrade=false
while [ "$#" -gt 0 ]; do
    case "$1" in
        --upgrade) upgrade=true; shift; continue ;;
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
run_as_root() {
    if [ "$(id -u)" -eq 0 ]; then "$@"; else sudo -H "$@"; fi
}
if [ "$(id -u)" -ne 0 ]; then
    command -v sudo >/dev/null 2>&1 || fail 'Run this installer as root or install sudo'
    sudo -H true
fi
agent=/usr/local/bin/zadig-agent
if [ -e "$agent" ] || [ -L "$agent" ]; then
    "$upgrade" || fail 'Agent already exists; use the recovery or upgrade command'
    [ -f "$agent" ] && [ ! -L "$agent" ] || fail 'Refusing to replace a non-regular agent file'
fi
agent_file=$(mktemp)
agent_stage=
cleanup() {
    rm -f "$agent_file"
    if [ -n "$agent_stage" ]; then run_as_root rm -f "$agent_stage"; fi
}
trap cleanup EXIT
protocols='=https'
case "$download_url" in http://*) protocols='=http,https' ;; esac
progress "Downloading Zadig Agent ($platform/$arch)..."
download_started=$(date +%s)
curl --proto "$protocols" --proto-redir "$protocols" -fsSL -H "X-Zadig-Agent-Token: $token" "$download_url" -o "$agent_file"
progress "Download complete ($(($(date +%s) - download_started))s)."
if "$upgrade" && { [ -e "$agent" ] || [ -L "$agent" ]; }; then
    progress "Stopping the existing agent and waiting for exit (at least 6s)..."
    run_as_root "$agent" stop
    sleep 6
    chmod 700 "$agent_file"
    run_as_root "$agent_file" wait-for-stop
    progress "Backing up the existing agent..."
    run_as_root cp -p "$agent" "$agent.previous-$(date +%s)-$$"
fi
progress "Installing the executable..."
run_as_root mkdir -p /usr/local/bin
agent_stage=$(run_as_root mktemp /usr/local/bin/.zadig-agent-install-XXXXXX)
run_as_root install -m 755 "$agent_file" "$agent_stage"
run_as_root mv -f "$agent_stage" "$agent"
agent_stage=
set -- install --server-url "$server_url" --token "$token"
if [ -n "$workspace" ]; then set -- "$@" --work-dir "$workspace"; fi
progress "Running agent setup..."
run_as_root "$agent" "$@"
progress "Installer finished in $(($(date +%s) - started))s."
