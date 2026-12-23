// Bundles a test page from tests/pages/ (React components from src/ with
// their dependencies) into one script, to run in a blank browser page with
// evaluateInChrome. Uses the esbuild that is installed with Vite.
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const require = createRequire(path.join(root, 'package.json'));
const esbuild = createRequire(require.resolve('vite'))('esbuild');

/**
 * @param name file in tests/pages/, e.g. 'version-diff.tsx'
 * @param dir package the page belongs to (the reader app has pages too)
 * @param alias more modules to replace: name -> file
 */
export async function bundlePage(name, dir = root, alias = {}) {
  const { outputFiles } = await esbuild.build({
    entryPoints: [path.join(dir, 'tests/pages', name)],
    bundle: true,
    write: false,
    format: 'iife',
    platform: 'browser',
    jsx: 'automatic',
    alias: { '@': path.join(dir, 'src'), ...alias },
    define: { 'process.env.NODE_ENV': '"production"' },
    plugins: [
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
      {
        // this package is CommonJS with exports.default: read it the way
        // Vite does (esbuild follows Node here, as the admin package is an
        // ES module package)
        name: 'cjs-default',
        setup(build) {
          build.onResolve({ filter: /^react-diff-viewer$/ }, () => ({
            path: 'react-diff-viewer',
            namespace: 'cjs-default',
          }));
          build.onLoad({ filter: /.*/, namespace: 'cjs-default' }, () => ({
            contents: `import m from ${JSON.stringify(require.resolve('react-diff-viewer'))}; export default m.default || m;`,
            resolveDir: root,
          }));
        },
      },
    ],
    loader: {
      '.svg': 'dataurl',
      '.png': 'dataurl',
      '.woff': 'empty',
      '.woff2': 'empty',
      '.ttf': 'empty',
    },
  });
  return outputFiles[0].text;
}
