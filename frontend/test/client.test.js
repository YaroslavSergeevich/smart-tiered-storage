import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ApiError, request } from '../src/api/client.ts';

test('запрос использует относительный API и принимает ответ без тела', async (t) => {
  const fetch = t.mock.method(globalThis, 'fetch', async () => new Response(null, { status: 204 }));
  assert.equal(await request('/auth/logout', { method: 'POST' }), undefined);
  const [url, options] = fetch.mock.calls[0].arguments;
  assert.equal(url, '/api/v1/auth/logout');
  assert.equal(options.credentials, 'same-origin');
  assert.equal(options.method, 'POST');
});

test('код API сохраняется, а ответ прокси без JSON получает безопасное сообщение', async (t) => {
  const fetch = t.mock.method(globalThis, 'fetch', async () => Response.json(
    { error: { code: 'SESSION_EXPIRED', message: 'Срок действия сессии истёк' } },
    { status: 401 },
  ));
  await assert.rejects(request('/profile'), (error) =>
    error instanceof ApiError && error.status === 401 && error.code === 'SESSION_EXPIRED');

  fetch.mock.mockImplementation(async () => new Response('<html>502</html>', { status: 502 }));
  await assert.rejects(request('/profile'), {
    status: 502,
    message: 'Сервер не выполнил запрос. Повторите попытку.',
  });
});
