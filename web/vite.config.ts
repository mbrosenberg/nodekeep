import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    // The logo mark is imported from the repository-level assets directory.
    fs: { allow: ['.', '../assets'] },
  },
})
