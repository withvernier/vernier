#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
export PATH="$HOME/.local/bin:/opt/homebrew/bin:/opt/homebrew/opt/postgresql@17/bin:/usr/local/bin:$PATH"
port=8791
args=(-port "$port" -project -repo "$PWD")
if [[ "${1:-}" == "--demo" ]]; then
    port=8792
    args=(-port "$port")
fi
url="http://127.0.0.1:$port"
ready() {
    curl -fsS --noproxy '*' --max-time 2 -H 'X-VRN-Desk: 1' "$url/api/state" 2>/dev/null | grep -q '"project":'
}
mkdir -p bin
go build -o bin/vrn-agent ./cmd/vrn-agent
go build -o bin/vrn ./cmd/vrn
if ready; then
    open "$url/"
    exit
fi
go build -o bin/vrn-desk ./cmd/vrn-desk
./bin/vrn-desk "${args[@]}" &
pid=$!
trap 'kill -TERM "$pid" 2>/dev/null || true' INT TERM HUP
for ((i=0;i<100;i++)); do
    if ready; then
        open "$url/"
        break
    fi
    if ! kill -0 "$pid" 2>/dev/null; then break; fi
    sleep 0.2
done
wait "$pid"
