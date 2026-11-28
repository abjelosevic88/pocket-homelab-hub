import { defineConfig, type Plugin } from 'vite'
import react from '@vitejs/plugin-react'
import { readFileSync, writeFileSync } from 'node:fs'
import { createHash } from 'node:crypto'
import { fileURLToPath } from 'node:url'

const api = 'http://localhost:8080'

// Vite empties dist/ on every build; the repo keeps the folder through dist/.gitkeep.
const keep: Plugin = { name: 'keep-gitkeep', closeBundle() { writeFileSync(fileURLToPath(new URL('./dist/.gitkeep', import.meta.url)), '') } }

// The service worker: sw.template.js with this build's files to keep on the
// device, named after a hash of them, so every deploy is a new worker.
const sw: Plugin = {
  name: 'pocket-hub-sw',
  apply: 'build',
  generateBundle(_, bundle) {
    const built = Object.keys(bundle).filter(f => !f.endsWith('.map') && f !== 'index.html').map(f => '/' + f)
    const shell = ['/', '/manifest.webmanifest', '/pocket-box-favicon.png', '/apple-touch-icon.png', '/icon-192.png', '/icon-512.png', ...built]
    const version = createHash('sha256').update(shell.join('\n') + JSON.stringify(Object.values(bundle).map(b => b.type === 'chunk' ? b.code.length : 0))).digest('hex').slice(0, 12)
    const source = readFileSync(fileURLToPath(new URL('./sw.template.js', import.meta.url)), 'utf8').replace('__VERSION__', version).replace('__ASSETS__', JSON.stringify(shell))
    this.emitFile({ type: 'asset', fileName: 'sw.js', source })
  },
}

export default defineConfig({
  plugins: [react(), keep, sw],
  build: { chunkSizeWarningLimit: 1500 },
  server: { proxy: { '/api': api } },
})
