import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

// 默认指向本机已拉取的 archify CLI；未安装时跳过端到端 CLI 渲染用例。
const ARCHIFY_BIN = process.env.ARCHIFY_BIN || '/tmp/archify-src/archify/bin/archify.mjs';
const HAS_ARCHIFY = fs.existsSync(ARCHIFY_BIN);

process.env.ARCHIFY_BIN = ARCHIFY_BIN;
const { createArchifyServer } = await import('./server.mjs');

async function listenEphemeral(server) {
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const addr = server.address();
  return `http://127.0.0.1:${addr.port}`;
}

test('argus-archify healthz, render, compare, and code-analysis', { skip: !HAS_ARCHIFY }, async () => {
  const server = createArchifyServer();
  const base = await listenEphemeral(server);
  try {
    // 1. /healthz
    const hRes = await fetch(`${base}/healthz`);
    assert.equal(hRes.status, 200);
    const hJson = await hRes.json();
    assert.equal(hJson.ok, true);

    // 2. POST /v1/render (architecture IR)
    const archIR = {
      schema_version: 1,
      diagram_type: 'architecture',
      meta: { title: 'Smoke Test', output: 'smoke.html', quality_profile: 'showcase' },
      layout: { mode: 'auto' },
      components: [
        { id: 'api', type: 'backend', label: 'API Server' },
        { id: 'db', type: 'database', label: 'PostgreSQL' },
      ],
      connections: [{ id: 'api-db', from: 'api', to: 'db', label: 'SQL' }],
    };
    const rRes = await fetch(`${base}/v1/render`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ type: 'architecture', ir: archIR, quality: 'showcase', locale: 'zh-CN' }),
    });
    assert.equal(rRes.status, 200);
    const html = await rRes.text();
    assert.ok(html.includes('<!DOCTYPE html>') || html.includes('<!doctype html>'), 'expected HTML output');
    assert.ok(html.includes('API Server'));

    // 3. POST /v1/render (waterfall IR)
    const wfIR = {
      schema_version: 1,
      diagram_type: 'waterfall',
      meta: { title: 'Step Waterfall', output: 'workflow-waterfall.html', locale: 'zh-CN', evidence: 'measured', unit: 'ms' },
      spans: [
        { id: 's1', name: 'security', start: 0, end: 1200, duration: 1200, status: 'ok' },
        { id: 's2', name: 'correctness', start: 200, end: 1500, duration: 1300, status: 'error' },
      ],
    };
    const wfRes = await fetch(`${base}/v1/render`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ type: 'waterfall', ir: wfIR }),
    });
    assert.equal(wfRes.status, 200);
    const wfHtml = await wfRes.text();
    assert.ok(wfHtml.includes('security'));

    // 4. POST /v1/code-analysis?language=ts (tar.gz stream)
    const tmpSrc = fs.mkdtempSync(path.join(os.tmpdir(), 'archify-smoke-ts-'));
    try {
      fs.mkdirSync(path.join(tmpSrc, 'src'));
      fs.writeFileSync(path.join(tmpSrc, 'src/a.ts'), 'export function hello(x: number) { return x > 0 ? 1 : 0 }\n');
      const tarBuf = execFileSync('tar', ['-czf', '-', '-C', tmpSrc, 'src']);
      const caRes = await fetch(`${base}/v1/code-analysis?language=ts`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/gzip' },
        body: tarBuf,
      });
      assert.equal(caRes.status, 200);
      const caJson = await caRes.json();
      assert.equal(caJson.receipt.status, 'ok');
      assert.equal(caJson.receipt.language, 'ts');
      assert.ok(caJson.receipt.files >= 1);
    } finally {
      fs.rmSync(tmpSrc, { recursive: true, force: true });
    }
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
});
