#!/usr/bin/env bash
set -euo pipefail

# Idempotent local configuration setup for pm2 (invoked via `pnpm run run:setup`).
# Only prepares ~/.config/pm2 and tmp/config symlink; never installs binaries or
# starts services.

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APP_CONFIG_DIR="${HOME}/.config/pm2"

mkdir -p "${APP_CONFIG_DIR}/logs" "${APP_CONFIG_DIR}/tasks" "${REPO_ROOT}/tmp"
chmod 700 "${APP_CONFIG_DIR}"

if [ ! -f "${APP_CONFIG_DIR}/settings.json" ] && [ -f "${REPO_ROOT}/config/example/settings.example.json" ]; then
    cp "${REPO_ROOT}/config/example/settings.example.json" "${APP_CONFIG_DIR}/settings.json"
    chmod 644 "${APP_CONFIG_DIR}/settings.json"
fi

if [ ! -f "${APP_CONFIG_DIR}/.env" ] && [ -f "${REPO_ROOT}/config/example/.env.example" ]; then
    cp "${REPO_ROOT}/config/example/.env.example" "${APP_CONFIG_DIR}/.env"
    chmod 600 "${APP_CONFIG_DIR}/.env"
fi

ln -sfn "${APP_CONFIG_DIR}" "${REPO_ROOT}/tmp/config"
echo "pm2 config ready at ${APP_CONFIG_DIR} (linked at tmp/config)"
