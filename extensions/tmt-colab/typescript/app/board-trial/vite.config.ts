// The local trial of the whiteboard (#9466). See README.md.
import { defineConfig, type ViteDevServer } from 'vite-plus';
import base from '../vite.config.ts';
// @ts-expect-error a plain module that serve.mjs shares
import { bridge } from './bridge.mjs';

export default defineConfig(async (env) => {
  const own = await (base as (env: unknown) => Promise<{ plugins?: unknown[]; build?: object }>)(
    env,
  );
  const page = 'board-trial/index.html';
  return {
    ...own,
    base: '/',
    cacheDir: 'node_modules/.vite-board-trial',
    server: { host: '127.0.0.1', port: Number(process.env.BOARD_PORT ?? 5131), strictPort: true },
    build: { ...own.build, outDir: 'node_modules/.board-trial', rolldownOptions: { input: page } },
    plugins: [
      {
        name: 'board-trial',
        configureServer: (server: ViteDevServer) => {
          server.middlewares.use((request, response, next) => {
            if (bridge(request, response)) return;
            // The frames stand where the shipped server has them.
            if (/^\/colab\/(mockup-)?renderer/.test(request.url!))
              request.url = request.url!.slice(6);
            next();
          });
        },
      },
      ...(own.plugins ?? []),
    ],
  } as never;
});
