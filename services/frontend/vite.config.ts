import { defineConfig, loadEnv } from 'vite'
import react from '@vitejs/plugin-react'

export default defineConfig(({ mode }) => {
  const { VITE_PROXY_TARGET = 'http://localhost:8080' } = loadEnv(mode, process.cwd())
  return {
    plugins: [react()],
    server: {
      port: 3000,
      strictPort: true,
      proxy: {
        '/api': VITE_PROXY_TARGET,
        '/media': VITE_PROXY_TARGET,
        '/ws': { target: VITE_PROXY_TARGET, ws: true },
      },
    },
  }
})
