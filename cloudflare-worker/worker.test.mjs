import test from 'node:test';
import assert from 'node:assert/strict';

import worker from './worker.js';

const env = { API_ENDPOINT: 'https://api.example.com', API_TOKEN: 'secret' };

function makeMessage(reader) {
  const rejected = [];
  return {
    from: 'sender@example.com',
    to: 'receiver@example.com',
    headers: new Map([
      ['subject', '=?UTF-8?Q?hello?='],
      ['content-type', 'text/plain']
    ]),
    raw: { getReader: () => reader },
    rejected,
    setReject(reason) {
      rejected.push(reason);
    }
  };
}

function readerFromChunks(chunks) {
  let index = 0;
  return {
    async read() {
      if (index < chunks.length) {
        return { value: chunks[index++], done: false };
      }
      return { value: undefined, done: true };
    }
  };
}

function installFetch(t) {
  const calls = [];
  const original = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    calls.push({ url, init });
    return {
      ok: true,
      status: 201,
      async text() {
        return '{"message":"ok"}';
      }
    };
  };
  t.after(() => {
    globalThis.fetch = original;
  });
  return calls;
}

test('read failure rejects the email without calling the API', async (t) => {
  const calls = installFetch(t);
  const message = makeMessage({
    async read() {
      throw new Error('stream broken');
    }
  });

  await worker.email(message, env, {});

  assert.equal(calls.length, 0, 'fetch must not be called');
  assert.equal(message.rejected.length, 1, 'email must be rejected');
  assert.match(message.rejected[0], /raw/i);
});

test('empty raw stream rejects the email without calling the API', async (t) => {
  const calls = installFetch(t);
  const message = makeMessage(readerFromChunks([]));

  await worker.email(message, env, {});

  assert.equal(calls.length, 0, 'fetch must not be called');
  assert.equal(message.rejected.length, 1, 'email must be rejected');
  assert.match(message.rejected[0], /raw/i);
});

test('raw stream is uploaded as raw_email only', async (t) => {
  const calls = installFetch(t);
  const raw = 'Subject: hello\r\nContent-Type: text/plain\r\n\r\nbody text';
  const message = makeMessage(readerFromChunks([new TextEncoder().encode(raw)]));

  await worker.email(message, env, {});

  assert.deepEqual(message.rejected, []);
  assert.equal(calls.length, 1);

  const payload = JSON.parse(calls[0].init.body);
  assert.equal(payload.raw_email, raw);
  assert.equal(payload.body, '');
  assert.equal(payload.html_body, '');
  assert.equal(payload.subject, '=?UTF-8?Q?hello?=');
  assert.equal(payload.from, 'sender@example.com');
  assert.equal(payload.to, 'receiver@example.com');
});
