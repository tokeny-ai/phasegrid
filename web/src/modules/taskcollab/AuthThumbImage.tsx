import React, { useEffect, useState } from 'react';
import { Image as ImageIcon } from 'lucide-react';
import { getAccessToken } from '../../store/apiClient';

interface AuthThumbImageProps {
  src: string;
  alt: string;
  className?: string;
}

/**
 * Renders an attachment thumbnail cleanly under both cookie-based sessions and in-memory Bearer JWTs.
 */
export const AuthThumbImage: React.FC<AuthThumbImageProps> = ({ src, alt, className = '' }) => {
  const token = getAccessToken();
  const [blobUrl, setBlobUrl] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    setFailed(false);
    if (!token) {
      setBlobUrl(null);
      return;
    }
    let cancelled = false;
    let createdUrl: string | null = null;
    const ctrl = new AbortController();

    fetch(src, {
      headers: { Authorization: `Bearer ${token}` },
      credentials: 'same-origin',
      signal: ctrl.signal,
    })
      .then((res) => {
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        return res.blob();
      })
      .then((blob) => {
        if (cancelled) return;
        createdUrl = URL.createObjectURL(blob);
        setBlobUrl(createdUrl);
      })
      .catch(() => {
        if (!cancelled) setFailed(true);
      });

    return () => {
      cancelled = true;
      ctrl.abort();
      if (createdUrl) URL.revokeObjectURL(createdUrl);
    };
  }, [src, token]);

  if (failed) {
    return (
      <span
        className={`flex items-center justify-center bg-slate-100 text-slate-400 ${className}`}
        aria-label={alt}
      >
        <ImageIcon className="h-4 w-4" />
      </span>
    );
  }

  const effectiveSrc = token ? blobUrl : src;
  if (!effectiveSrc) {
    return (
      <span
        className={`flex items-center justify-center bg-slate-100 text-slate-300 ${className}`}
        aria-label={alt}
      >
        <ImageIcon className="h-4 w-4" />
      </span>
    );
  }

  return (
    <img
      src={effectiveSrc}
      alt={alt}
      loading="lazy"
      onError={() => setFailed(true)}
      className={className}
    />
  );
};
