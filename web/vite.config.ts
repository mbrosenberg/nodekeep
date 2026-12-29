import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vitest/config'

// nodekeep-server started with: go run ./cmd/nodekeep-server --demo --insecure-cookies
const backend = 'http://127.0.0.1:8080'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    // The logo mark is imported from the repository-level assets directory.
    fs: { allow: ['.', '../assets'] },
    proxy: { '/api': backend, '/auth': backend, '/healthz': backend },
  },
  test: {
    environment: 'jsdom',
    setupFiles: './src/test-setup.ts',
    restoreMocks: true,
    unstubGlobals: true,
  },
})
