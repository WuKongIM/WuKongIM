/**
 * Zero-dependency OpenAI-compatible SSE stream parser and built-in local
 * simulator for the full-stack AI streaming quickstart.
 */

function waitAbortable(ms, signal) {
  return new Promise((resolve) => {
    if (signal?.aborted) {
      resolve();
      return;
    }
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    const onAbort = () => {
      clearTimeout(timer);
      resolve();
    };
    signal?.addEventListener('abort', onAbort, { once: true });
  });
}

/**
 * Parses an OpenAI-compatible `text/event-stream` (`ReadableStream<Uint8Array>`
 * or `AsyncIterable<Uint8Array | string>`) and yields incremental content tokens.
 */
export async function* parseOpenAISSEStream(body) {
  if (!body) return;
  const decoder = new TextDecoder();
  let buffer = '';

  const processLines = function* (rawChunk) {
    buffer += rawChunk;
    const lines = buffer.split(/\r?\n/);
    buffer = lines.pop() ?? '';
    for (const line of lines) {
      const trimmed = line.trim();
      if (!trimmed || trimmed.startsWith(':')) continue;
      if (!trimmed.startsWith('data:')) continue;
      const payload = trimmed.slice(5).trim();
      if (payload === '[DONE]') return 'done';
      try {
        const parsed = JSON.parse(payload);
        const delta = parsed?.choices?.[0]?.delta?.content;
        if (typeof delta === 'string' && delta.length > 0) {
          yield delta;
        }
      } catch {
        // Ignore malformed/keepalive JSON lines.
      }
    }
    return 'continue';
  };

  if (typeof body.getReader === 'function') {
    const reader = body.getReader();
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        const text = typeof value === 'string' ? value : decoder.decode(value, { stream: true });
        const gen = processLines(text);
        let step = gen.next();
        while (!step.done) {
          yield step.value;
          step = gen.next();
        }
        if (step.value === 'done') return;
      }
      const tail = decoder.decode();
      if (tail) {
        for (const token of processLines(tail + '\n')) {
          yield token;
        }
      }
    } finally {
      reader.releaseLock();
    }
    return;
  }

  for await (const chunk of body) {
    const text = typeof chunk === 'string' ? chunk : decoder.decode(chunk, { stream: true });
    const gen = processLines(text);
    let step = gen.next();
    while (!step.done) {
      yield step.value;
      step = gen.next();
    }
    if (step.value === 'done') return;
  }
}

/**
 * Streams a reply from an OpenAI-compatible `/v1/chat/completions` endpoint.
 */
export async function* createOpenAIModelStream(
  prompt,
  signal,
  {
    apiKey = process.env.OPENAI_API_KEY ?? '',
    baseUrl = process.env.OPENAI_BASE_URL ?? 'https://api.openai.com/v1',
    model = process.env.OPENAI_MODEL ?? 'gpt-4o-mini',
  } = {},
) {
  const endpoint = baseUrl.replace(/\/+$/, '').endsWith('/chat/completions')
    ? baseUrl.replace(/\/+$/, '')
    : `${baseUrl.replace(/\/+$/, '')}/chat/completions`;
  const res = await fetch(endpoint, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${apiKey}`,
    },
    body: JSON.stringify({
      model,
      stream: true,
      messages: [
        { role: 'system', content: 'You are a concise, helpful engineering assistant.' },
        { role: 'user', content: prompt },
      ],
    }),
    signal,
  });
  if (!res.ok) {
    const errText = await res.text().catch(() => '');
    throw new Error(`Model API returned HTTP ${res.status}: ${errText.slice(0, 300)}`);
  }
  yield* parseOpenAISSEStream(res.body);
}

/**
 * Built-in deterministic streaming simulator so developers and AI coding agents
 * can verify live streaming, Stop Generating, and reload recovery with zero API keys.
 */
export async function* createSimulatedTokenStream(prompt, signal, { delayMs = 45 } = {}) {
  const cleanPrompt = String(prompt ?? '').trim().slice(0, 120);
  const tokens = [
    `[WuKongIM v3 Durable Stream] Answering "${cleanPrompt || 'your prompt'}":\n\n`,
    '1. Your browser connects directly to the WuKongIM WebSocket Gateway via easyjssdk.\n',
    '2. This trusted BFF streams tokens through WuKongBackendClient.pipeTextStream (setting=2 + 40 ms delta micro-batching).\n',
    '3. Click "Stop Generating" mid-stream to trigger AbortController -> stream.cancel -> stream.finish.\n',
    '4. Reload this page at any time: /api/chat/history hydrates the exact committed snapshot via /channel/messagesync.\n',
  ];
  for (const sentence of tokens) {
    for (const piece of sentence.match(/\S+\s*|\n+/g) ?? [sentence]) {
      if (signal?.aborted) return;
      yield piece;
      await waitAbortable(delayMs, signal);
    }
  }
}

export function createDefaultModelStreamFactory() {
  if (process.env.OPENAI_API_KEY) {
    return (prompt, signal) => createOpenAIModelStream(prompt, signal);
  }
  return (prompt, signal) => createSimulatedTokenStream(prompt, signal);
}
