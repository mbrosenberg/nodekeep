import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vitest/config'

// Started with: go run ./test/dev
const backend = 'http://127.0.0.1:8080'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    proxy: { '/api': backend, '/auth': backend, '/healthz': backend },
  },
  test: {
    include: ['src/**/*.test.{ts,tsx}'],
  },
})
