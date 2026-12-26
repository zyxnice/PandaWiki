// Bundles a test page from tests/pages/ (components from src/ with their
// dependencies) into one script, to run in a blank browser page with
// evaluateInChrome. The app builds with Next.js, which has no bundler to
// call: this uses the esbuild installed with the admin app's Vite (the same
// pnpm workspace). Modules named in stubs are replaced by the given source.
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const adminRequire = createRequire(path.join(root, '../admin/package.json'));
const esbuild = createRequire(adminRequire.resolve('vite'))('esbuild');

/**
 * @param name file in tests/pages/
 * @param stubs import path (as written in a file of the app) to the source
 *   of the module used instead
 * @param split what is imported when needed stays in files of its own: returns
 *   all files by name, to load as modules; the first is the page
 */
export async function bundlePage(name, stubs = {}, split = false) {
  const filter = new RegExp(
    `^(${Object.keys(stubs)
      .map(s => s.replace(/[.*+?^${}()|[\]\\/]/g, '\\$&'))
      .join('|')})$`,
  );
  const { outputFiles } = await esbuild.build({
    entryPoints: [path.join(root, 'tests/pages', name)],
    bundle: true,
    write: false,
    ...(split
      ? { format: 'esm', splitting: true, outdir: '/' }
      : { format: 'iife' }),
    platform: 'browser',
    jsx: 'automatic',
    alias: { '@': path.join(root, 'src') },
    define: { 'process.env.NODE_ENV': '"production"' },
    plugins: [
      {
        name: 'stubs',
        setup(build) {
          if (!Object.keys(stubs).length) return;
          // only imports from the app's own files, not from packages
          build.onResolve({ filter }, args =>
            args.importer.includes('/node_modules/')
              ? undefined
              : { path: args.path, namespace: 'stub' },
          );
          build.onLoad({ filter: /.*/, namespace: 'stub' }, args => ({
            contents: stubs[args.path],
            loader: 'tsx',
            resolveDir: path.join(root, 'tests/pages'),
          }));
        },
      },
      {
        // styles are not needed to read the text
        name: 'no-css',
        setup(build) {
          build.onResolve({ filter: /\.css$/ }, () => ({
            path: 'css',
            namespace: 'no-css',
          }));
          build.onLoad({ filter: /.*/, namespace: 'no-css' }, () => ({
            contents: '',
          }));
        },
      },
    ],
    loader: {
      '.svg': 'dataurl',
      '.png': 'dataurl',
      '.gif': 'dataurl',
      '.woff': 'empty',
      '.woff2': 'empty',
      '.ttf': 'empty',
    },
  });
  if (split)
    return Object.fromEntries(
      outputFiles.map(it => [path.basename(it.path), it.text]),
    );
  return outputFiles[0].text;
}
