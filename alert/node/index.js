'use strict';
// Node.js client for pm2 task alerts. Zero dependencies: it speaks the
// daemon's wire contract directly — one JSON line over $PM2_SOCKET,
// one JSON line back — exactly as the Go package github.com/bizshuk/pm2/alert
// and `pm2 alert` do. The daemon validates and normalizes; this client
// only fills in the identity pm2 gave the process.

const net = require('node:net');
const os = require('node:os');
const path = require('node:path');

const SEVERITIES = ['info', 'warning', 'critical'];
const DEFAULT_TIMEOUT_MS = 5000;

function socketPath() {
  return process.env.PM2_SOCKET || path.join(os.homedir(), '.config', 'pm2', 'run', 'pm2.sock');
}

/**
 * Send one alert to the local pm2 daemon. Resolves once the daemon has
 * accepted it; forwarding to Slack / Alertmanager / Loki happens after.
 *
 * @param {object|string} alert  message string, or { message, title, severity, task, runId }
 * @param {object} [opts]        { socket, timeoutMs }
 * @returns {Promise<void>}
 */
function send(alert, opts = {}) {
  const a = typeof alert === 'string' ? { message: alert } : { ...alert };
  const severity = (a.severity || 'warning').toLowerCase();
  if (!SEVERITIES.includes(severity)) {
    return Promise.reject(new Error(`unknown severity "${a.severity}" (want info, warning or critical)`));
  }
  const payload = {
    task: a.task || process.env.PM2_TASK || '',
    severity,
    title: a.title || '',
    message: a.message || '',
    run_id: a.runId || process.env.PM2_RUN_ID || '',
  };
  if (!payload.task) return Promise.reject(new Error('alert has no task (set $PM2_TASK or pass task)'));
  if (!payload.message.trim()) return Promise.reject(new Error('alert message is empty'));

  const target = opts.socket || socketPath();
  const timeoutMs = opts.timeoutMs || DEFAULT_TIMEOUT_MS;
  return new Promise((resolve, reject) => {
    const conn = net.createConnection(target);
    let buf = '';
    let settled = false;
    const done = (err) => {
      if (settled) return;
      settled = true;
      conn.destroy();
      if (err) reject(err);
      else resolve();
    };
    conn.setTimeout(timeoutMs, () => done(new Error(`pm2 daemon did not answer within ${timeoutMs}ms`)));
    conn.on('error', (err) => done(new Error(`pm2 daemon not reachable at ${target}: ${err.message}`)));
    conn.on('connect', () => conn.write(JSON.stringify({ command: 'alert', payload }) + '\n'));
    conn.on('data', (chunk) => {
      buf += chunk;
      const nl = buf.indexOf('\n');
      if (nl < 0) return;
      let resp;
      try {
        resp = JSON.parse(buf.slice(0, nl));
      } catch (err) {
        return done(new Error(`read alert response: ${err.message}`));
      }
      done(resp.ok ? null : new Error(`pm2 daemon rejected the alert: ${resp.error || 'unknown error'}`));
    });
    conn.on('end', () => done(new Error('pm2 daemon closed the connection without answering')));
  });
}

const info = (message, extra) => send({ ...extra, message, severity: 'info' });
const warning = (message, extra) => send({ ...extra, message, severity: 'warning' });
const critical = (message, extra) => send({ ...extra, message, severity: 'critical' });

module.exports = { send, info, warning, critical, socketPath };
