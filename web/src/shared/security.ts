// Security primitives: URL guard (no javascript:/data:/Bidi/control chars), OWASP CSV escape,
// zero-HTML Markdown AST tokenizer, and 100-bit Crockford-Base32 ID generator.

const CROCKFORD_LOWER = '0123456789abcdefghjkmnpqrstvwxyz';

// Matches ASCII control chars (0x00..0x1F, 0x7F) and Unicode Bidi override/isolate chars
const UNSAFE_CONTROL_OR_BIDI_RE =
  /[\u0000-\u001F\u007F\u061C\u200E\u200F\u202A-\u202E\u2066-\u2069]/;

export function stripUnsafeControlAndBidi(input: string): string {
  return input.replace(/[\u0000-\u001F\u007F\u061C\u200E\u200F\u202A-\u202E\u2066-\u2069]/g, '');
}

/**
 * Validates deliverable external URLs per D06/D07 W-02:
 * - Rejects control characters and Unicode Bidi RTLO spoofing characters
 * - Enforces length 10..512
 * - Enforces strict http: or https: protocol with non-empty hostname
 */
export function toSafeExternalHref(rawUrl: string): string | null {
  if (!rawUrl || typeof rawUrl !== 'string') return null;
  const trimmed = rawUrl.trim();
  if (trimmed.length < 10 || trimmed.length > 512) return null;
  if (UNSAFE_CONTROL_OR_BIDI_RE.test(trimmed)) return null;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') {
      return null;
    }
    if (!parsed.hostname) return null;
    if (parsed.href.length < 10 || parsed.href.length > 512) return null;
    return parsed.href;
  } catch {
    return null;
  }
}

/**
 * OWASP CSV Formula Injection Defense (R7):
 * Cells starting with =, +, -, @, \t, \r are prefixed with a single quote.
 */
export function escapeCsvCell(val: string | number | boolean | null | undefined): string {
  if (val === null || val === undefined) return '';
  let str = String(val);
  if (str.length > 0 && /^[=+\-@\t\r]/.test(str)) {
    str = `'${str}`;
  }
  if (/[",\r\n]/.test(str)) {
    return `"${str.replace(/"/g, '""')}"`;
  }
  return str;
}

/**
 * Escapes Markdown link/HTML meta-characters in untrusted task/milestone titles
 * before assembling AI/client weekly reports (D06 §5.2.4 X-02).
 */
export function escapeMarkdownTaskName(name: string): string {
  return stripUnsafeControlAndBidi(name).replace(/([\\[\]()<>])/g, '\\$1');
}

export type SafeInlineToken =
  | { type: 'text'; text: string }
  | { type: 'bold'; text: string }
  | { type: 'code'; text: string }
  | { type: 'link'; label: string; href: string };

export type SafeMarkdownBlock =
  | { type: 'h1' | 'h2' | 'h3'; tokens: SafeInlineToken[] }
  | { type: 'ul'; items: SafeInlineToken[][] }
  | { type: 'table'; headers: string[]; rows: string[][] }
  | { type: 'p'; tokens: SafeInlineToken[] };

/**
 * Zero-HTML safe inline tokenizer (W-01 & X-02):
 * - Escaped \[label\]\(url\) stays literal text (never turns into <a>)
 * - Raw HTML like <script> stays literal text (rendered by React text nodes, zero DOM injection)
 * - Links [label](url) only become 'link' tokens if toSafeExternalHref(url) passes
 */
export function tokenizeSafeInline(line: string): SafeInlineToken[] {
  const out: SafeInlineToken[] = [];
  let i = 0;
  let buf = '';

  const flush = () => {
    if (buf.length > 0) {
      out.push({ type: 'text', text: buf });
      buf = '';
    }
  };

  while (i < line.length) {
    // Handle backslash escape (e.g., \[ or \] or \( or \))
    if (line[i] === '\\' && i + 1 < line.length) {
      buf += line[i + 1];
      i += 2;
      continue;
    }

    // Inline code `...`
    if (line[i] === '`') {
      const end = line.indexOf('`', i + 1);
      if (end > i + 1) {
        flush();
        out.push({ type: 'code', text: line.slice(i + 1, end) });
        i = end + 1;
        continue;
      }
    }

    // Bold **...**
    if (line[i] === '*' && line[i + 1] === '*') {
      const end = line.indexOf('**', i + 2);
      if (end > i + 2) {
        flush();
        out.push({ type: 'bold', text: line.slice(i + 2, end) });
        i = end + 2;
        continue;
      }
    }

    // Unescaped Markdown link [label](url)
    if (line[i] === '[') {
      const closeBracket = line.indexOf(']', i + 1);
      if (
        closeBracket > i &&
        line[closeBracket - 1] !== '\\' &&
        line[closeBracket + 1] === '('
      ) {
        const closeParen = line.indexOf(')', closeBracket + 2);
        if (closeParen > closeBracket + 2 && line[closeParen - 1] !== '\\') {
          const label = line.slice(i + 1, closeBracket);
          const rawHref = line.slice(closeBracket + 2, closeParen);
          const safeHref = toSafeExternalHref(rawHref);
          flush();
          if (safeHref) {
            out.push({ type: 'link', label, href: safeHref });
          } else {
            out.push({ type: 'text', text: `${label} (${rawHref})` });
          }
          i = closeParen + 1;
          continue;
        }
      }
    }

    buf += line[i];
    i++;
  }
  flush();
  return out;
}

export function parseSafeMarkdownAST(md: string): SafeMarkdownBlock[] {
  const lines = md.replace(/\r\n/g, '\n').split('\n');
  const blocks: SafeMarkdownBlock[] = [];
  let idx = 0;

  while (idx < lines.length) {
    const raw = lines[idx].trim();
    if (!raw) {
      idx++;
      continue;
    }
    if (raw.startsWith('### ')) {
      blocks.push({ type: 'h3', tokens: tokenizeSafeInline(raw.slice(4)) });
      idx++;
      continue;
    }
    if (raw.startsWith('## ')) {
      blocks.push({ type: 'h2', tokens: tokenizeSafeInline(raw.slice(3)) });
      idx++;
      continue;
    }
    if (raw.startsWith('# ')) {
      blocks.push({ type: 'h1', tokens: tokenizeSafeInline(raw.slice(2)) });
      idx++;
      continue;
    }
    if (raw.startsWith('- ') || raw.startsWith('* ')) {
      const items: SafeInlineToken[][] = [];
      while (idx < lines.length) {
        const l = lines[idx].trim();
        if (l.startsWith('- ') || l.startsWith('* ')) {
          items.push(tokenizeSafeInline(l.slice(2)));
          idx++;
        } else {
          break;
        }
      }
      blocks.push({ type: 'ul', items });
      continue;
    }
    if (raw.startsWith('|') && raw.endsWith('|')) {
      const tableLines: string[] = [];
      while (idx < lines.length && lines[idx].trim().startsWith('|')) {
        tableLines.push(lines[idx].trim());
        idx++;
      }
      if (tableLines.length >= 2) {
        const splitCells = (row: string) =>
          row
            .slice(1, -1)
            .split('|')
            .map((c) => c.trim());
        const headers = splitCells(tableLines[0]);
        const bodyStart = /^[\s|:-]+$/.test(tableLines[1]) ? 2 : 1;
        const rows = tableLines.slice(bodyStart).map(splitCells);
        blocks.push({ type: 'table', headers, rows });
        continue;
      }
    }
    blocks.push({ type: 'p', tokens: tokenizeSafeInline(raw) });
    idx++;
  }

  return blocks;
}

let lastGeneratedMs = 0;
let monotonicCounter = 0;

/**
 * Generates exact 100-bit monotonic Crockford-Base32 IDs matching
 * ^(tnt|usr|wsp|prj|cal|mls|tsk|dep|bsl|shr|key|tpl|prp|aud)_[0-9a-hjkmnp-tv-z]{20}$
 */
export function generatePhaseGridId(
  prefix:
    | 'tnt'
    | 'usr'
    | 'wsp'
    | 'prj'
    | 'cal'
    | 'mls'
    | 'tsk'
    | 'dep'
    | 'bsl'
    | 'shr'
    | 'key'
    | 'tpl'
    | 'prp'
    | 'aud'
): string {
  let nowMs = Date.now();
  if (nowMs > lastGeneratedMs) {
    lastGeneratedMs = nowMs;
    const randBuf = new Uint32Array(2);
    if (typeof crypto !== 'undefined' && crypto.getRandomValues) {
      crypto.getRandomValues(randBuf);
    } else {
      randBuf[0] = Math.floor(Math.random() * 0xffffffff);
      randBuf[1] = Math.floor(Math.random() * 0xffffffff);
    }
    monotonicCounter = randBuf[0] & 0x7ffff;
  } else {
    nowMs = lastGeneratedMs;
    monotonicCounter = (monotonicCounter + 1) & 0xfffff;
  }

  const ts48 = BigInt(nowMs) & ((1n << 48n) - 1n);
  const randLow =
    (BigInt(monotonicCounter) << 32n) | BigInt(Math.floor(Math.random() * 0xffffffff));
  const r52 = randLow & ((1n << 52n) - 1n);
  const full100 = (ts48 << 52n) | r52;

  let chars = '';
  for (let i = 19; i >= 0; i--) {
    const idx = Number((full100 >> BigInt(i * 5)) & 31n);
    chars += CROCKFORD_LOWER[idx];
  }
  return `${prefix}_${chars}`;
}
