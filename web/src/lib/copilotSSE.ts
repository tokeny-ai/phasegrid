/** One dispatched server-sent event. */
export interface SSEMessage {
  event: string;
  data: string;
}

/**
 * Incremental `text/event-stream` decoder (WHATWG SSE framing): tolerates chunk boundaries inside
 * lines, events and multi-byte UTF-8 sequences, accepts LF / CRLF / CR line endings (including a
 * CRLF split across chunks), joins multi-line `data:` fields with `\n`, and dispatches a trailing
 * event that was not terminated by a blank line when the stream ends.
 */
export function createSSEDecoder(onMessage: (msg: SSEMessage) => void): {
  push: (chunk: Uint8Array) => void;
  end: () => void;
} {
  const decoder = new TextDecoder('utf-8');
  let partialLine = '';
  let skipLeadingLF = false;
  let eventName = '';
  let dataLines: string[] = [];

  const dispatch = () => {
    if (dataLines.length > 0) {
      onMessage({ event: eventName || 'message', data: dataLines.join('\n') });
    }
    eventName = '';
    dataLines = [];
  };

  const processLine = (line: string) => {
    if (line === '') {
      dispatch();
      return;
    }
    if (line.charCodeAt(0) === 58 /* ':' comment */) return;
    const colon = line.indexOf(':');
    const field = colon < 0 ? line : line.slice(0, colon);
    let value = colon < 0 ? '' : line.slice(colon + 1);
    if (value.charCodeAt(0) === 32) value = value.slice(1);
    if (field === 'event') eventName = value;
    else if (field === 'data') dataLines.push(value);
  };

  const pushText = (text: string) => {
    let pos = 0;
    if (skipLeadingLF && text.length > 0) {
      skipLeadingLF = false;
      if (text.charCodeAt(0) === 10) pos = 1;
    }
    while (pos < text.length) {
      let end = pos;
      while (end < text.length) {
        const c = text.charCodeAt(end);
        if (c === 10 || c === 13) break;
        end++;
      }
      if (end === text.length) {
        partialLine += text.slice(pos);
        return;
      }
      const line = partialLine ? partialLine + text.slice(pos, end) : text.slice(pos, end);
      partialLine = '';
      processLine(line);
      if (text.charCodeAt(end) === 13) {
        if (end + 1 === text.length) skipLeadingLF = true;
        else if (text.charCodeAt(end + 1) === 10) end++;
      }
      pos = end + 1;
    }
  };

  return {
    push: (chunk) => pushText(decoder.decode(chunk, { stream: true })),
    end: () => {
      pushText(decoder.decode());
      if (partialLine) {
        const line = partialLine;
        partialLine = '';
        processLine(line);
      }
      dispatch();
    },
  };
}

/** Reads an SSE response body to its end, dispatching every event; cancels the body if a handler throws. */
export async function readSSEStream(
  body: ReadableStream<Uint8Array>,
  onMessage: (msg: SSEMessage) => void,
): Promise<void> {
  const sse = createSSEDecoder(onMessage);
  const reader = body.getReader();
  let fullyRead = false;
  try {
    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      if (value) sse.push(value);
    }
    fullyRead = true;
    sse.end();
  } finally {
    if (!fullyRead) void reader.cancel().catch(() => {});
  }
}
