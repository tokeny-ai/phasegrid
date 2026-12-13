import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:8092',
        changeOrigin: true,
      },
      '/ws': {
        target: 'ws://127.0.0.1:8092',
        ws: true,
        changeOrigin: true,
      },
      '/mcp': {
        target: 'http://127.0.0.1:8092',
        changeOrigin: true,
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    target: 'es2022',
    sourcemap: false,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (id.includes('node_modules/react') || id.includes('node_modules/scheduler')) {
            return 'vendor-react';
          }
          if (id.includes('node_modules/lucide-react')) {
            return 'vendor-icons';
          }
          if (id.includes('/src/views/gantt/')) {
            return 'gantt-canvas';
          }
          if (id.includes('/src/pages/LandingPage')) {
            return 'app-landing';
          }
          if (id.includes('/src/pages/WorkspacePage')) {
            return 'app-workspace';
          }
        },
      },
    },
  },
});
