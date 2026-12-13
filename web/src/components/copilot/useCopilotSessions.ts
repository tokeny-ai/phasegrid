import { useCallback, useEffect, useRef, useState } from 'react';
import { loadBucket, saveBucket, type SessionBucket } from '../../lib/copilotSessions';

const SAVE_DELAY_MS = 500;

interface ScopedBucket {
  key: string;
  bucket: SessionBucket;
}

/**
 * Conversations of the project scope `scopeKey`, persisted to localStorage (debounced, flushed on
 * scope switch, unmount and page unload).
 */
export function useCopilotSessions(scopeKey: string): {
  bucket: SessionBucket;
  /** Scope the bucket belongs to. */
  bucketKey: string;
  update: (fn: (b: SessionBucket) => SessionBucket) => void;
} {
  const [scoped, setScoped] = useState<ScopedBucket>(() => ({ key: scopeKey, bucket: loadBucket(localStorage, scopeKey) }));
  const pendingRef = useRef<ScopedBucket | null>(null);
  const timerRef = useRef<number | null>(null);

  let current = scoped;
  if (scoped.key !== scopeKey) {
    current = { key: scopeKey, bucket: loadBucket(localStorage, scopeKey) };
    setScoped(current);
  }

  const flush = useCallback(() => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    const pending = pendingRef.current;
    pendingRef.current = null;
    if (pending) saveBucket(localStorage, pending.key, pending.bucket);
  }, []);

  useEffect(() => {
    if (pendingRef.current && pendingRef.current.key !== scoped.key) flush();
    pendingRef.current = scoped;
    if (timerRef.current === null) timerRef.current = window.setTimeout(flush, SAVE_DELAY_MS);
  }, [scoped, flush]);

  useEffect(() => {
    window.addEventListener('beforeunload', flush);
    return () => {
      window.removeEventListener('beforeunload', flush);
      flush();
    };
  }, [flush]);

  const update = useCallback((fn: (b: SessionBucket) => SessionBucket) => {
    setScoped((s) => {
      const bucket = fn(s.bucket);
      return bucket === s.bucket ? s : { ...s, bucket };
    });
  }, []);

  return { bucket: current.bucket, bucketKey: current.key, update };
}
