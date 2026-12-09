import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// In development the API runs on :8080 (go run ./cmd/jclaw). Set
// JCLAW_API to develop against a running compose stack instead.
export default defineConfig({
  plugins: [react()],
  server: { proxy: { '/api': process.env.JCLAW_API ?? 'http://localhost:8080' } },
  test: { environment: 'jsdom' },
})
