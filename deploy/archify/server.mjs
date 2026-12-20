#!/usr/bin/env node
/**
 * argus-archify —— 独立无状态 Archify 渲染与静态结构诊断 HTTP 服务（#226 / #229 / #230）。
 *
 * 端点：
 *   GET  /healthz           存活检查
 *   POST /v1/render         { type, ir, quality?, locale? } → 自包含交互 HTML
 *   POST /v1/compare        { base_ir, head_ir, locale? }   → Architecture Delta HTML
 *   POST /v1/code-analysis?language=ts|py|java|go
 *                           Body: application/gzip (tar.gz of source tree) → { receipt }
 *
 * 安全与隔离纪律：
 *   - 纯 Node 标准库（零额外 npm 运行时依赖），所有外部调用走 execFile/spawn 参数数组（零 shell 注入）；
 *   - 请求体大小硬上限（默认 4 MiB IR / 20 MiB tar.gz）+ 有界并发信号量（默认 4）；
 *   - 每次请求使用独立 mkdtemp 临时目录并在 finally 彻底清理，无状态无持久卷。
 */

import http from 'node:http';
import { execFile, spawn } from 'node:child_process';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { pipeline } from 'node:stream/promises';
import { createWriteStream } from 'node:fs';

const PORT = Number(process.env.ARCHIFY_PORT || 3100);
const HOST = process.env.ARCHIFY_HOST || '0.0.0.0';
const ARCHIFY_BIN = process.env.ARCHIFY_BIN || '/opt/archify/bin/archify.mjs';
const ARCHIFY_VERSION = process.env.ARCHIFY_VERSION || '3.3.5';
const NODE_BIN = process.execPath;
const MAX_CONCURRENCY = Math.max(1, Number(process.env.ARCHIFY_MAX_CONCURRENCY || 4));
const MAX_IR_BYTES = Math.max(64 * 1024, Number(process.env.ARCHIFY_MAX_IR_BYTES || 4 * 1024 * 1024));
const MAX_TAR_BYTES = Math.max(512 * 1024, Number(process.env.ARCHIFY_MAX_TAR_BYTES || 20 * 1024 * 1024));
const EXEC_TIMEOUT_MS = Math.max(5000, Number(process.env.ARCHIFY_EXEC_TIMEOUT_MS || 60000));
const MAX_EXEC_OUTPUT = 16 * 1024 * 1024;

const ALLOWED_TYPES = new Set([
  'architecture',
  'workflow',
  'sequence',
  'dataflow',
  'lifecycle',
  'erd',
  'class',
  'tree',
  'timeline',
  'waterfall',
]);

const ALLOWED_LANGS = new Set(['ts', 'py', 'java', 'go', 'rust', 'c', 'cpp']);

let activeJobs = 0;
const waitQueue = [];

function acquireSlot() {
  if (activeJobs < MAX_CONCURRENCY) {
    activeJobs += 1;
    return Promise.resolve();
  }
  return new Promise((resolve) => waitQueue.push(resolve));
}

function releaseSlot() {
  const next = waitQueue.shift();
  if (next) {
    next();
  } else {
    activeJobs = Math.max(0, activeJobs - 1);
  }
}

function runArchifyCli(args, timeoutMs = EXEC_TIMEOUT_MS) {
  // 独立进程组 + 超时整组 SIGKILL：archify.mjs 会再派生子渲染进程，仅杀父
  // 进程会留下孤儿渲染器持续占 CPU（43 实弹：一次超时后容器越跑越慢）。
  return new Promise((resolve, reject) => {
    const child = spawn(NODE_BIN, [ARCHIFY_BIN, ...args], {
      detached: true,
      stdio: ['ignore', 'pipe', 'pipe'],
      env: {
        ...process.env,
        ARCHIFY_UPDATE_CHECK_DISABLED: '1',
        ARCHIFY_UPDATE_NOTICE_DISABLED: '1',
      },
    });
    let stdout = '';
    let stderr = '';
    let settled = false;
    let timedOut = false;
    let overflow = false;
    let timer = null;
    const killGroup = () => {
      try {
        if (child.pid) process.kill(-child.pid, 'SIGKILL');
      } catch {
        // 进程组已退出
      }
      try {
        child.kill('SIGKILL');
      } catch {
        // 忽略
      }
    };
    const finish = (err) => {
      if (settled) return;
      settled = true;
      if (timer) clearTimeout(timer);
      if (err) {
        reject(err);
        return;
      }
      resolve({ stdout, stderr });
    };
    timer = setTimeout(() => {
      timedOut = true;
      killGroup();
    }, timeoutMs);
    const append = (chunk, which) => {
      if (overflow) return;
      const text = chunk.toString('utf8');
      if (which === 'out') stdout += text;
      else stderr += text;
      if (stdout.length + stderr.length > MAX_EXEC_OUTPUT) {
        overflow = true;
        killGroup();
      }
    };
    child.stdout.on('data', (d) => append(d, 'out'));
    child.stderr.on('data', (d) => append(d, 'err'));
    child.on('error', (err) => finish(err));
    child.on('close', (code, signal) => {
      if (timedOut) {
        finish(new Error(`archify timed out after ${timeoutMs}ms`));
        return;
      }
      if (overflow) {
        finish(new Error('archify output exceeded limit'));
        return;
      }
      if (code !== 0) {
        const msg = (stderr || stdout || `archify exited ${code}${signal ? ` (${signal})` : ''}`).trim();
        finish(new Error(msg));
        return;
      }
      finish(null);
    });
  });
}

function readBody(req, maxBytes) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let total = 0;
    req.on('data', (chunk) => {
      total += chunk.length;
      if (total > maxBytes) {
        reject(Object.assign(new Error('payload too large'), { statusCode: 413 }));
        req.destroy();
        return;
      }
      chunks.push(chunk);
    });
    req.on('end', () => resolve(Buffer.concat(chunks)));
    req.on('error', reject);
  });
}

async function streamBodyToFile(req, dstPath, maxBytes) {
  return new Promise((resolve, reject) => {
    let total = 0;
    let aborted = false;
    const ws = createWriteStream(dstPath);
    req.on('data', (chunk) => {
      total += chunk.length;
      if (total > maxBytes && !aborted) {
        aborted = true;
        ws.destroy();
        reject(Object.assign(new Error('archive too large'), { statusCode: 413 }));
        req.destroy();
      }
    });
    req.on('error', (err) => {
      if (!aborted) reject(err);
    });
    ws.on('finish', () => {
      if (!aborted) resolve();
    });
    ws.on('error', (err) => {
      if (!aborted) reject(err);
    });
    pipeline(req, ws).catch((err) => {
      if (!aborted && err?.code !== 'ERR_STREAM_PREMATURE_CLOSE') reject(err);
    });
  });
}

function runTar(args, timeout = 20000) {
  return new Promise((resolve, reject) => {
    execFile(
      'tar',
      args,
      { timeout, maxBuffer: 4 * 1024 * 1024, env: { ...process.env, LC_ALL: 'C' } },
      (err, stdout, stderr) => {
        if (err) {
          reject(new Error(`tar ${args[0]} failed: ${(stderr || err.message).trim()}`));
          return;
        }
        resolve(stdout);
      },
    );
  });
}

// validateTarEntries 仅允许普通文件/目录条目：symlink/hardlink/设备等类型
// 可在解包后被用于逃逸临时目录。路径本身由 validateTarPaths 单独校验。
function validateTarEntries(verboseList) {
  for (const line of String(verboseList).split(/\r?\n/)) {
    if (!line.trim()) continue;
    const type = line[0];
    if (type !== '-' && type !== 'd') {
      throw Object.assign(new Error(`archive contains unsupported entry type: ${line.slice(0, 120)}`), { statusCode: 400 });
    }
  }
}

function validateTarPaths(pathList) {
  for (const raw of String(pathList).split(/\r?\n/)) {
    const name = raw.trim();
    if (!name) continue;
    if (name.startsWith('/') || name.startsWith('\\')) {
      throw Object.assign(new Error(`archive contains absolute path: ${name.slice(0, 120)}`), { statusCode: 400 });
    }
    const parts = name.split(/[\\/]+/);
    if (parts.includes('..')) {
      throw Object.assign(new Error(`archive contains path traversal: ${name.slice(0, 120)}`), { statusCode: 400 });
    }
  }
}

async function extractSafeTarGz(archivePath, destDir) {
  // 先校验归档条目再解包：拒绝路径穿越/绝对路径/链接或设备条目。
  const [verbose, names] = await Promise.all([
    runTar(['-tvzf', archivePath]),
    runTar(['-tzf', archivePath]),
  ]);
  validateTarEntries(verbose);
  validateTarPaths(names);
  await runTar(['-xzf', archivePath, '-C', destDir, '--no-same-owner', '--no-same-permissions']);
}

function sendJSON(res, status, obj) {
  const payload = JSON.stringify(obj);
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Content-Length': Buffer.byteLength(payload),
  });
  res.end(payload);
}

function sendText(res, status, contentType, body) {
  const buf = Buffer.from(body, 'utf8');
  res.writeHead(status, {
    'Content-Type': contentType,
    'Content-Length': buf.length,
  });
  res.end(buf);
}

export function createArchifyServer() {
  return http.createServer(async (req, res) => {
    try {
      const url = new URL(req.url || '/', `http://${req.headers.host || 'localhost'}`);
      const pathname = url.pathname;

      if (req.method === 'GET' && pathname === '/healthz') {
        sendJSON(res, 200, { ok: true, service: 'argus-archify', version: ARCHIFY_VERSION, active: activeJobs });
        return;
      }

      if (req.method === 'POST' && pathname === '/v1/render') {
        const raw = await readBody(req, MAX_IR_BYTES);
        let body;
        try {
          body = JSON.parse(raw.toString('utf8'));
        } catch {
          sendJSON(res, 400, { error: 'invalid JSON body' });
          return;
        }
        const type = String(body.type || '').trim();
        if (!ALLOWED_TYPES.has(type)) {
          sendJSON(res, 400, { error: `unsupported diagram type: ${type}` });
          return;
        }
        if (!body.ir || typeof body.ir !== 'object') {
          sendJSON(res, 400, { error: 'missing ir object' });
          return;
        }
        const quality = body.quality === 'standard' ? 'standard' : 'showcase';
        const irObj = { ...body.ir };
        if (irObj.meta && typeof irObj.meta === 'object') {
          irObj.meta = { ...irObj.meta };
          if (body.locale) irObj.meta.locale = String(body.locale);
          if (!irObj.meta.output) irObj.meta.output = `${type}-view.html`;
        }

        await acquireSlot();
        const tmpDir = await mkdtemp(path.join(os.tmpdir(), 'argus-archify-render-'));
        try {
          const irPath = path.join(tmpDir, 'diagram.json');
          const outPath = path.join(tmpDir, 'diagram.html');
          await writeFile(irPath, JSON.stringify(irObj), 'utf8');
          await runArchifyCli([
            'deliver',
            type,
            irPath,
            outPath,
            '--quality',
            quality,
            '--no-update-notice',
            '--json',
          ]);
          const html = await readFile(outPath, 'utf8');
          sendText(res, 200, 'text/html; charset=utf-8', html);
        } catch (err) {
          sendJSON(res, 422, { error: err.message || 'render failed' });
        } finally {
          await rm(tmpDir, { recursive: true, force: true }).catch(() => {});
          releaseSlot();
        }
        return;
      }

      if (req.method === 'POST' && pathname === '/v1/compare') {
        const raw = await readBody(req, MAX_IR_BYTES);
        let body;
        try {
          body = JSON.parse(raw.toString('utf8'));
        } catch {
          sendJSON(res, 400, { error: 'invalid JSON body' });
          return;
        }
        if (!body.base_ir || !body.head_ir || typeof body.base_ir !== 'object' || typeof body.head_ir !== 'object') {
          sendJSON(res, 400, { error: 'missing base_ir or head_ir object' });
          return;
        }
        await acquireSlot();
        const tmpDir = await mkdtemp(path.join(os.tmpdir(), 'argus-archify-compare-'));
        try {
          const basePath = path.join(tmpDir, 'base.json');
          const headPath = path.join(tmpDir, 'head.json');
          const outPath = path.join(tmpDir, 'delta.html');
          await writeFile(basePath, JSON.stringify(body.base_ir), 'utf8');
          await writeFile(headPath, JSON.stringify(body.head_ir), 'utf8');
          await runArchifyCli(['compare', 'architecture', basePath, headPath, outPath, '--json']);
          const html = await readFile(outPath, 'utf8');
          sendText(res, 200, 'text/html; charset=utf-8', html);
        } catch (err) {
          sendJSON(res, 422, { error: err.message || 'compare failed' });
        } finally {
          await rm(tmpDir, { recursive: true, force: true }).catch(() => {});
          releaseSlot();
        }
        return;
      }

      if (req.method === 'POST' && pathname === '/v1/code-analysis') {
        const lang = String(url.searchParams.get('language') || '').trim();
        if (!ALLOWED_LANGS.has(lang)) {
          sendJSON(res, 400, { error: `unsupported language: ${lang}` });
          return;
        }
        await acquireSlot();
        const tmpDir = await mkdtemp(path.join(os.tmpdir(), 'argus-archify-analysis-'));
        try {
          const archivePath = path.join(tmpDir, 'src.tar.gz');
          const srcDir = path.join(tmpDir, 'src');
          const outDir = path.join(tmpDir, 'out');
          await import('node:fs/promises').then((fsp) => fsp.mkdir(srcDir));
          await streamBodyToFile(req, archivePath, MAX_TAR_BYTES);
          await extractSafeTarGz(archivePath, srcDir);
          const { stdout } = await runArchifyCli([
            'code-analysis',
            'check',
            srcDir,
            '--language',
            lang,
            '--fail-on',
            'never',
            '--out',
            outDir,
            '--json',
          ]);
          const receipt = JSON.parse(stdout);
          sendJSON(res, 200, { receipt });
        } catch (err) {
          const code = err.statusCode || 422;
          sendJSON(res, code, { error: err.message || 'code-analysis failed' });
        } finally {
          await rm(tmpDir, { recursive: true, force: true }).catch(() => {});
          releaseSlot();
        }
        return;
      }

      sendJSON(res, 404, { error: 'not found' });
    } catch (err) {
      const status = err?.statusCode || 500;
      if (!res.headersSent) {
        sendJSON(res, status, { error: err?.message || 'internal error' });
      }
    }
  });
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const server = createArchifyServer();
  server.listen(PORT, HOST, () => {
    process.stderr.write(`argus-archify listening on http://${HOST}:${PORT} (bin=${ARCHIFY_BIN})\n`);
  });
  const shutdown = () => server.close(() => process.exit(0));
  process.on('SIGTERM', shutdown);
  process.on('SIGINT', shutdown);
}
