// @ts-check
import { defineConfig } from 'astro/config';
import tailwindcss from '@tailwindcss/vite';
import react from '@astrojs/react';
import node from '@astrojs/node';
import vercel from '@astrojs/vercel';

const isVercel = process.env.VERCEL === '1' || process.env.VERCEL_ENV !== undefined;

export default defineConfig({
  output: 'server',
  adapter: isVercel ? vercel({ runtime: 'nodejs20.x' }) : node({ mode: 'standalone' }),
  vite: {
    plugins: [tailwindcss()],
    server: {
      proxy: {
        '/api': 'http://localhost:8280',
        '/admin/auth': 'http://localhost:8280',
        '/admin/me': 'http://localhost:8280',
        '/admin/documents': 'http://localhost:8280',
        '/admin/analytics': 'http://localhost:8280',
        '/admin/queries': 'http://localhost:8280',
        '/admin/prompts': 'http://localhost:8280',
        '/admin/suggestions': 'http://localhost:8280',
        '/admin/models': 'http://localhost:8280',
        '/admin/audit': 'http://localhost:8280',
      },
    },
    ssr: {
      noExternal: ['motion'],
    },
  },
  integrations: [react()],
});
