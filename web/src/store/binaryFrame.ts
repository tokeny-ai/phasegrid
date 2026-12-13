// Fixed 48 Bytes ArrayBuffer Binary Transient Frame Codec (D04 §5.2 & D07 §5.2.2)
// Layout (Big-Endian):
// [0]      Magic = 0x50 ('P')
// [1]      OpType & DragMod (0x11 move, 0x12 resizeLeft, 0x13 resizeRight, 0x20 release)
// [2..3]   PeerSlot (Uint16 BE; client sends 0, server stamps authoritative peerSlot)
// [4..19]  ActorID Raw 100-bit (16 Bytes BE; "usr_" + 20 Crockford-Base32 chars)
// [20..35] TaskID Raw 100-bit  (16 Bytes BE; "tsk_" + 20 Crockford-Base32 chars)
// [36..39] PreviewStartSlot (Int32 BE)
// [40..43] PreviewEndSlot   (Int32 BE)
// [44..47] ClientTransientSeq (Uint32 BE)

export const TRANSIENT_FRAME_MAGIC = 0x50;
export const TRANSIENT_FRAME_BYTE_LENGTH = 48;

export const TRANSIENT_OP_MOVE = 0x11;
export const TRANSIENT_OP_RESIZE_LEFT = 0x12;
export const TRANSIENT_OP_RESIZE_RIGHT = 0x13;
export const TRANSIENT_OP_RELEASE = 0x20;

const CROCKFORD_ALPHABET = '0123456789abcdefghjkmnpqrstvwxyz';
const CROCKFORD_LOOKUP = new Int8Array(128).fill(-1);
for (let i = 0; i < CROCKFORD_ALPHABET.length; i++) {
  const ch = CROCKFORD_ALPHABET.charCodeAt(i);
  CROCKFORD_LOOKUP[ch] = i;
  CROCKFORD_LOOKUP[CROCKFORD_ALPHABET[i].toUpperCase().charCodeAt(0)] = i;
}

export interface TransientDragFrame {
  opAndMod: number;
  peerSlot: number;
  actorId: string;
  taskId: string;
  previewStartSlot: number;
  previewEndSlot: number;
  seq: number;
}

export function writeId100BitBE(view: DataView, byteOffset: number, fullId: string): void {
  if (!fullId || fullId.length !== 24 || fullId[3] !== '_') {
    view.setBigUint64(byteOffset, 0n, false);
    view.setBigUint64(byteOffset + 8, 0n, false);
    return;
  }
  let acc = 0n;
  for (let i = 4; i < 24; i++) {
    const code = fullId.charCodeAt(i);
    const val = code < 128 ? CROCKFORD_LOOKUP[code] : -1;
    acc = (acc << 5n) | BigInt(val < 0 ? 0 : val);
  }
  view.setBigUint64(byteOffset, acc >> 64n, false);
  view.setBigUint64(byteOffset + 8, acc & 0xffffffffffffffffn, false);
}

export function readId100BitBE(view: DataView, byteOffset: number, prefix: string): string {
  const hi = view.getBigUint64(byteOffset, false);
  const lo = view.getBigUint64(byteOffset + 8, false);
  if (hi === 0n && lo === 0n) return '';
  const acc = ((hi & 0xfffffffffn) << 64n) | lo; // Low 100 bits
  let out = `${prefix}_`;
  for (let i = 19; i >= 0; i--) {
    const idx = Number((acc >> BigInt(i * 5)) & 31n);
    out += CROCKFORD_ALPHABET[idx];
  }
  return out;
}

export function encodeTransientFrame48B(
  frame: Omit<TransientDragFrame, 'peerSlot' | 'actorId'> & {
    peerSlot?: number;
    actorId?: string;
  },
  targetBuffer?: ArrayBuffer
): ArrayBuffer {
  const buf =
    targetBuffer && targetBuffer.byteLength === TRANSIENT_FRAME_BYTE_LENGTH
      ? targetBuffer
      : new ArrayBuffer(TRANSIENT_FRAME_BYTE_LENGTH);
  new Uint8Array(buf).fill(0);
  const view = new DataView(buf);

  view.setUint8(0, TRANSIENT_FRAME_MAGIC);
  view.setUint8(1, frame.opAndMod & 0xff);
  view.setUint16(2, (frame.peerSlot ?? 0) & 0xffff, false);
  if (frame.actorId && frame.actorId.length === 24) {
    writeId100BitBE(view, 4, frame.actorId);
  }
  if (frame.taskId && frame.taskId.length === 24) {
    writeId100BitBE(view, 20, frame.taskId);
  }
  view.setInt32(36, frame.previewStartSlot | 0, false);
  view.setInt32(40, frame.previewEndSlot | 0, false);
  view.setUint32(44, frame.seq >>> 0, false);
  return buf;
}

export function decodeTransientFrame48B(buf: ArrayBuffer): TransientDragFrame | null {
  if (!buf || buf.byteLength !== TRANSIENT_FRAME_BYTE_LENGTH) return null;
  const view = new DataView(buf);
  if (view.getUint8(0) !== TRANSIENT_FRAME_MAGIC) return null;

  const opAndMod = view.getUint8(1);
  const peerSlot = view.getUint16(2, false);
  const actorId = readId100BitBE(view, 4, 'usr');
  const taskId = readId100BitBE(view, 20, 'tsk');
  const previewStartSlot = view.getInt32(36, false);
  const previewEndSlot = view.getInt32(40, false);
  const seq = view.getUint32(44, false);

  if (!taskId) return null;
  return {
    opAndMod,
    peerSlot,
    actorId,
    taskId,
    previewStartSlot,
    previewEndSlot,
    seq,
  };
}
