import { describe, expect, it } from 'vitest';
import { createSSEDecoder, type SSEMessage } from './copilotSSE';

function decode(chunks: (string | Uint8Array)[]): SSEMessage[] {
  const out: SSEMessage[] = [];
  const dec = createSSEDecoder((m) => out.push(m));
  const enc = new TextEncoder();
  for (const c of chunks) dec.push(typeof c === 'string' ? enc.encode(c) : c);
  dec.end();
  return out;
}

describe('createSSEDecoder', () => {
  it('splits events and keeps their names', () => {
    expect(decode(['event: ai.delta\ndata: {"text":"a"}\n\nevent: ai.done\ndata: {}\n\n'])).toEqual([
      { event: 'ai.delta', data: '{"text":"a"}' },
      { event: 'ai.done', data: '{}' },
    ]);
  });

  it('reassembles lines and events split across chunks', () => {
    expect(decode(['eve', 'nt: ai.step\nda', 'ta: {"stage":', '"react_think"}\n', '\n'])).toEqual([
      { event: 'ai.step', data: '{"stage":"react_think"}' },
    ]);
  });

  it('keeps a multi-byte character split between chunks intact', () => {
    const bytes = new TextEncoder().encode('data: {"text":"序格"}\n\n');
    const cut = bytes.indexOf(0xe5) + 1; // inside the first character
    expect(decode([bytes.slice(0, cut), bytes.slice(cut)])).toEqual([{ event: 'message', data: '{"text":"序格"}' }]);
  });

  it('accepts CRLF, including a CR and LF in different chunks', () => {
    expect(decode(['event: a\r', '\ndata: 1\r\n\r', '\nevent: b\rdata: 2\r\r'])).toEqual([
      { event: 'a', data: '1' },
      { event: 'b', data: '2' },
    ]);
  });

  it('joins multi-line data, skips comments and flushes an unterminated last event', () => {
    expect(decode([': keepalive\n\ndata: line1\ndata: line2\n\ndata: tail'])).toEqual([
      { event: 'message', data: 'line1\nline2' },
      { event: 'message', data: 'tail' },
    ]);
  });
});
