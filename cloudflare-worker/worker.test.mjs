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

test('raw bytes are uploaded as base64 without UTF-8 decoding', async (t) => {
  const calls = installFetch(t);
  const raw = 'Subject: hello\r\nContent-Type: text/plain\r\n\r\nbody text';
  const message = makeMessage(readerFromChunks([new TextEncoder().encode(raw)]));

  await worker.email(message, env, {});

  assert.deepEqual(message.rejected, []);
  assert.equal(calls.length, 1);

  const payload = JSON.parse(calls[0].init.body);
  assert.equal(payload.raw_email, undefined, 'raw_email must not be sent by the new worker');
  assert.equal(payload.raw_email_encoding, 'base64');
  assert.equal(Buffer.from(payload.raw_email_base64, 'base64').toString('utf8'), raw);
  assert.equal(payload.body, '');
  assert.equal(payload.html_body, '');
  assert.equal(payload.subject, '=?UTF-8?Q?hello?=');
  assert.equal(payload.from, 'sender@example.com');
  assert.equal(payload.to, 'receiver@example.com');
});

test('success log does not include raw message or response body', async (t) => {
  const logs = [];
  const originalLog = console.log;
  console.log = (...args) => logs.push(args.map((v) => (typeof v === 'string' ? v : JSON.stringify(v))).join(' '));
  t.after(() => {
    console.log = originalLog;
  });
  const originalFetch = globalThis.fetch;
  globalThis.fetch = async () => ({
    ok: true,
    status: 201,
    async text() {
      return JSON.stringify({ message: 'Email received successfully', email: { id: 7, raw_email: 'SECRET-RAW-ATTACHMENT-BYTES' } });
    }
  });
  t.after(() => {
    globalThis.fetch = originalFetch;
  });

  const raw = 'Subject: hello\r\nContent-Type: text/plain\r\n\r\nSECRET-BODY';
  const message = makeMessage(readerFromChunks([new TextEncoder().encode(raw)]));
  await worker.email(message, env, {});

  const combined = logs.join('\n');
  assert.match(combined, /"id":7/, 'success log should include the accepted email id');
  assert.ok(!combined.includes('SECRET-RAW-ATTACHMENT-BYTES'), 'success log must not include raw response body');
  assert.ok(!combined.includes('SECRET-BODY'), 'success log must not include raw message content');
});

test('non-UTF-8 8bit raw bytes survive base64 transport', async (t) => {
  const calls = installFetch(t);
  // GBK 编码的“你好”：C4 E3 BA C3。经 UTF-8 TextDecoder 会变成替换字符。
  const rawBytes = Uint8Array.from([
    0x43, 0x6f, 0x6e, 0x74, 0x65, 0x6e, 0x74, 0x2d, 0x54, 0x79, 0x70, 0x65, 0x3a, 0x20, // "Content-Type: "
    0x74, 0x65, 0x78, 0x74, 0x2f, 0x70, 0x6c, 0x61, 0x69, 0x6e, 0x0d, 0x0a, 0x0d, 0x0a, // "text/plain\r\n\r\n"
    0xc4, 0xe3, 0xba, 0xc3
  ]);
  const message = makeMessage(readerFromChunks([rawBytes]));

  await worker.email(message, env, {});

  assert.deepEqual(message.rejected, []);
  const payload = JSON.parse(calls[0].init.body);
  const uploaded = Buffer.from(payload.raw_email_base64, 'base64');
  assert.deepEqual(Array.from(uploaded), Array.from(rawBytes));
  assert.ok(!uploaded.includes(Buffer.from([0xef, 0xbf, 0xbd])), 'raw bytes must not contain UTF-8 replacement characters');
});
