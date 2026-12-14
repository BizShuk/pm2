#!/usr/bin/env bash
set -euo pipefail

# Manage the local pm2 daemon lifecycle (start | stop | restart).
# Invoked via pnpm scripts (`pnpm run run:daemon:{start,stop,restart}`,
# `pnpm run deploy`, `pnpm run destroy`).

PM2_BIN="${PM2_BIN:-pm2}"
PM2_HOME="${HOME}/.config/pm2"
PM2_SOCK="${PM2_HOME}/run/pm2.sock"

is_running() {
    "$PM2_BIN" daemon status 2>/dev/null | grep -q "status:[[:space:]]*running"
}

wait_until_stopped() {
    local attempts=50
    while [ "$attempts" -gt 0 ]; do
        if ! is_running; then
            return 0
        fi
        sleep 0.1
        attempts=$((attempts - 1))
    done
    echo "pm2 daemon did not stop within 5s" >&2
    return 1
}

cmd_start() {
    "$PM2_BIN" daemon start
}

cmd_stop() {
    "$PM2_BIN" daemon stop
    wait_until_stopped
}

cmd_restart() {
    if is_running; then
        cmd_stop
    fi
    cmd_start
}

usage() {
    echo "Usage: $0 {start|stop|restart}" >&2
    exit 2
}

case "${1:-}" in
    start)   cmd_start ;;
    stop)    cmd_stop ;;
    restart) cmd_restart ;;
    *)       usage ;;
esac
