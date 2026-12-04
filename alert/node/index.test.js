'use strict';
const test = require('node:test');
const assert = require('node:assert');
const net = require('node:net');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const alert = require('./index.js');

// A fake daemon: records the one request, answers with reply.
function fakeDaemon(reply) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'pa-'));
  const sock = path.join(dir, 's.sock');
  const got = [];
  const srv = net.createServer((c) => {
    let buf = '';
    c.on('data', (d) => {
      buf += d;
      if (buf.includes('\n')) {
        got.push(JSON.parse(buf));
        c.end(JSON.stringify(reply) + '\n');
      }
    });
  });
  return new Promise((r) => srv.listen(sock, () => r({ sock, got, close: () => srv.close() })));
}

test('sends the wire contract with identity from env', async () => {
  const d = await fakeDaemon({ ok: true });
  process.env.PM2_TASK = 'default:job';
  process.env.PM2_RUN_ID = 'run-1';
  try {
    await alert.send({ message: 'disk full', title: 'disk', severity: 'critical' }, { socket: d.sock });
    assert.deepStrictEqual(d.got.at(-1), {
      command: 'alert',
      payload: { task: 'default:job', severity: 'critical', title: 'disk', message: 'disk full', run_id: 'run-1' },
    });
  } finally {
    delete process.env.PM2_TASK;
    delete process.env.PM2_RUN_ID;
    d.close();
  }
});

test('a daemon rejection is an error', async () => {
  const d = await fakeDaemon({ ok: false, error: 'alert message is empty' });
  try {
    await assert.rejects(alert.send({ task: 't', message: 'x' }, { socket: d.sock }), /rejected the alert: alert message is empty/);
  } finally {
    d.close();
  }
});

test('refuses an alert with no task or an unknown severity before dialing', async () => {
  delete process.env.PM2_TASK;
  await assert.rejects(alert.send('hello', { socket: '/nonexistent' }), /no task/);
  await assert.rejects(alert.send({ task: 't', message: 'x', severity: 'loud' }), /unknown severity/);
});
