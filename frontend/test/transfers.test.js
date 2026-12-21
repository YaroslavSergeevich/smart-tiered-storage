import assert from 'node:assert/strict';
import { registerHooks } from 'node:module';
import { test } from 'node:test';
import { ApiError } from '../src/api/client.ts';
import { hashFile } from '../src/utils/hash.ts';

const hooks = registerHooks({
  resolve(specifier, context, next) {
    return next(context.parentURL?.endsWith('/api/transfers.ts') && specifier === './client'
      ? './client.ts' : specifier, context);
  },
});
const { checkFile, uploadFile, downloadFile } = await import('../src/api/transfers.ts');
hooks.deregister();

const file = new File(['abc'], 'пример.txt');
const metadata = { name: file.name, size_bytes: '3', folder_id: null, hash: 'a'.repeat(64) };
const entry = { kind: 'file', file_id: '00000000-0000-4000-8000-000000000001', name: file.name, size_bytes: '3' };

function replaceGlobal(t, name, value) {
  const previous = Object.getOwnPropertyDescriptor(globalThis, name);
  Object.defineProperty(globalThis, name, { configurable: true, writable: true, value });
  t.after(() => {
    if (previous) Object.defineProperty(globalThis, name, previous);
    else delete globalThis[name];
  });
}

function captureTransfer(t) {
  let xhr;
  replaceGlobal(t, 'XMLHttpRequest', class {
    upload = {};

    constructor() { xhr = this; }
    open(method, url) { Object.assign(this, { method, url }); }
    send(body) { this.body = body; this.sent = true; }
    abort() { this.onabort(); }
    getResponseHeader(name) { return this.headers?.[name] ?? null; }

    complete(status, response, headers) {
      Object.assign(this, { status, response, headers });
      this.onload();
    }
  });
  return () => xhr;
}

test('check отправляет JSON, принимает дубликат и сохраняет ошибку сессии', async (t) => {
  const result = { duplicate: true, file: entry };
  const fetch = t.mock.method(globalThis, 'fetch', async () => Response.json({ data: result }, { status: 201 }));
  const { signal } = new AbortController();
  assert.deepEqual(await checkFile(metadata, signal), result);
  const [url, options] = fetch.mock.calls[0].arguments;
  assert.equal(url, '/api/v1/files/check');
  assert.equal(options.method, 'POST');
  assert.equal(options.credentials, 'same-origin');
  assert.equal(options.signal, signal);
  assert.equal(options.headers['Content-Type'], 'application/json');
  assert.deepEqual(JSON.parse(options.body), metadata);

  fetch.mock.mockImplementation(async () => Response.json(
    { error: { code: 'SESSION_EXPIRED', message: 'Срок действия сессии истёк' } }, { status: 401 },
  ));
  await assert.rejects(checkFile(metadata, signal), (error) =>
    error instanceof ApiError && error.status === 401 && error.code === 'SESSION_EXPIRED');
});

test('upload передаёт multipart с metadata первой частью и ждёт ответа сервера', async (t) => {
  const current = captureTransfer(t);
  const progress = [];
  const { signal } = new AbortController();
  const result = uploadFile(file, metadata, 'SSD', 'high', (percent) => progress.push(percent), signal);
  const xhr = current();
  assert.equal(xhr.method, 'POST');
  assert.equal(xhr.url, '/api/v1/files/upload');
  assert.deepEqual([...xhr.body.keys()], ['metadata', 'file']);
  assert.deepEqual(JSON.parse(xhr.body.get('metadata')), { ...metadata, storage: 'SSD', priority: 'high' });
  assert.equal(xhr.body.get('file').name, file.name);
  assert.equal(await xhr.body.get('file').text(), 'abc');
  xhr.upload.onprogress({ loaded: 20, total: 100, lengthComputable: true });
  xhr.upload.onprogress({ loaded: 100, total: 100, lengthComputable: true });
  assert.deepEqual(progress, [20, 99]);
  xhr.complete(201, JSON.stringify({ data: { duplicate: false, file: entry } }));
  assert.deepEqual(await result, { duplicate: false, file: entry });
});

test('upload возвращает отмену, сетевую ошибку и точный код отказа хранилища', async (t) => {
  const current = captureTransfer(t);
  const start = (signal) => uploadFile(file, metadata, 'HDD', 'low', () => {}, signal);
  const controller = new AbortController();
  const aborted = start(controller.signal);
  controller.abort();
  await assert.rejects(aborted, { name: 'AbortError' });
  await assert.rejects(start(controller.signal), { name: 'AbortError' });
  assert.equal(current().sent, undefined);

  const { signal } = new AbortController();
  const disconnected = start(signal);
  current().onerror();
  await assert.rejects(disconnected, /Связь с сервером прервана/);
  const declined = start(signal);
  current().complete(409, JSON.stringify({ error: { code: 'NO_SPACE', message: 'Недостаточно свободного места' } }));
  await assert.rejects(declined, (error) => error instanceof ApiError && error.code === 'NO_SPACE');
});

test('upload не считает передачу успешной без 201 и идентификатора файла', async (t) => {
  const current = captureTransfer(t);
  const { signal } = new AbortController();
  for (const [status, data] of [[200, { duplicate: false, file: entry }], [201, { duplicate: false }]]) {
    const result = uploadFile(file, metadata, 'HDD', 'low', () => {}, signal);
    current().complete(status, JSON.stringify({ data }));
    await assert.rejects(result, /Сервер вернул неожиданный ответ/);
  }
});

test('download сохраняет Blob с прогрессом и освобождает временный URL', async (t) => {
  const current = captureTransfer(t);
  const order = [];
  const link = { click: () => order.push('click'), remove: () => order.push('remove') };
  replaceGlobal(t, 'document', {
    createElement(tag) { assert.equal(tag, 'a'); return link; },
    body: { append(element) { assert.equal(element, link); order.push('append'); } },
  });
  const pending = [];
  replaceGlobal(t, 'window', { setTimeout(callback) { pending.push(callback); } });
  const blob = new Blob(['abc']);
  const create = t.mock.method(URL, 'createObjectURL', () => 'blob:test');
  const revoke = t.mock.method(URL, 'revokeObjectURL', () => {});
  const progress = [];
  const result = downloadFile(entry.file_id, file.name, (percent) => progress.push(percent));
  const xhr = current();
  assert.equal(xhr.method, 'GET');
  assert.equal(xhr.url, `/api/v1/files/${entry.file_id}/download`);
  assert.equal(xhr.responseType, 'blob');
  xhr.onprogress({ loaded: 1, total: 3, lengthComputable: true });
  xhr.complete(200, blob, { 'Content-Type': 'application/octet-stream', 'Content-Length': '3' });
  await result;
  assert.deepEqual(create.mock.calls[0].arguments, [blob]);
  assert.deepEqual(order, ['append', 'click', 'remove']);
  assert.deepEqual(progress, [33, 100]);
  assert.equal(link.href, 'blob:test');
  assert.equal(link.download, file.name);
  assert.equal(revoke.mock.callCount(), 0);
  assert.equal(pending.length, 1);
  pending[0]();
  assert.deepEqual(revoke.mock.calls[0].arguments, ['blob:test']);

  progress.length = 0;
  const empty = downloadFile(entry.file_id, file.name, (percent) => progress.push(percent));
  current().complete(200, new Blob(), { 'Content-Type': 'application/octet-stream', 'Content-Length': '0' });
  await empty;
  assert.equal(create.mock.calls[1].arguments[0].size, 0);
  assert.deepEqual(progress, [100]);
  pending[1]();
  assert.equal(revoke.mock.callCount(), 2);
});

test('download не сохраняет неполный файл и распознаёт HTTP-ошибку из Blob', async (t) => {
  const current = captureTransfer(t);
  const create = t.mock.method(URL, 'createObjectURL');
  const start = () => downloadFile(entry.file_id, file.name, () => {});
  const truncated = start();
  current().complete(200, new Blob(['a']), { 'Content-Type': 'application/octet-stream', 'Content-Length': '3' });
  await assert.rejects(truncated, /Файл получен не полностью/);
  const wrongType = start();
  current().complete(200, new Blob(['abc']), { 'Content-Type': 'text/html', 'Content-Length': '3' });
  await assert.rejects(wrongType, /Сервер вернул неожиданный ответ/);
  const missing = start();
  current().complete(404, new Blob([JSON.stringify({ error: { code: 'FILE_NOT_FOUND', message: 'Файл не найден' } })]));
  await assert.rejects(missing, (error) => error instanceof ApiError && error.code === 'FILE_NOT_FOUND');
  assert.equal(create.mock.callCount(), 0);
});

test('хеширование проверяет SHA-256, сообщает об ошибке чтения и игнорирует поздний digest', async (t) => {
  const { signal } = new AbortController();
  assert.equal(await hashFile(file, signal), 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad');
  await assert.rejects(hashFile({ arrayBuffer: () => Promise.reject(new Error('Ошибка диска')) }, signal),
    /Не удалось прочитать файл/);

  const controller = new AbortController();
  let started;
  let finish;
  const ready = new Promise((resolve) => { started = resolve; });
  const digest = t.mock.method(crypto.subtle, 'digest', () => {
    started();
    return new Promise((resolve) => { finish = resolve; });
  });
  const result = hashFile(file, controller.signal);
  await ready;
  controller.abort();
  finish(new ArrayBuffer(32));
  await assert.rejects(result, { name: 'AbortError' });
  assert.equal(digest.mock.callCount(), 1);
});
