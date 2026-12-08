import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig(({ mode }) => ({
  base: mode === 'demo' ? './' : '/',
  plugins: [
    tailwindcss(),
    svelte(),
    ...(mode === 'demo'
      ? [
          {
            name: 'demo-relative-theme',
            transformIndexHtml: (html: string) => html.replace('src="/theme.js"', 'src="./theme.js"'),
          },
        ]
      : []),
  ],
  server: {
    allowedHosts: true,
    proxy: {
      // changeOrigin stays false: the admin compares Origin with Host for
      // cookie-authenticated writes, so rewriting Host would 403 every POST.
      '/api': { target: process.env.RP_DEV_TARGET ?? 'https://localhost:8443', changeOrigin: false, secure: false },
    },
  },
}))
