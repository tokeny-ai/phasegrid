import React from 'react';
import { createRoot } from 'react-dom/client';
import { ThemeProvider } from '@tokeny/ui';
import App from './App';
import { usePhaseGridTheme } from './shared/theme';
import './index.css';
import './tokeny-shell.css';

// Feature modules self-register their extension points (src/modules/registry.ts) before first render.
import.meta.glob('./modules/*/register.{ts,tsx}', { eager: true });

const RootApp: React.FC = () => {
  const { theme } = usePhaseGridTheme();
  return (
    <ThemeProvider theme={theme} size="md" syncDocument>
      <div className="phg-dark-scope h-full w-full">
        <App />
      </div>
    </ThemeProvider>
  );
};

const rootEl = document.getElementById('root');
if (rootEl) {
  createRoot(rootEl).render(
    <React.StrictMode>
      <RootApp />
    </React.StrictMode>
  );
}
