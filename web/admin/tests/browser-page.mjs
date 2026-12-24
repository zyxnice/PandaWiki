// Bundles a test page from tests/pages/ (React components from src/ with
// their dependencies) into one script, to run in a blank browser page with
// evaluateInChrome. Uses the esbuild that is installed with Vite.
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const require = createRequire(path.join(root, 'package.json'));
const esbuild = createRequire(require.resolve('vite'))('esbuild');
// the editor's own Markdown parser, for pages that read an export with it
const marked = ['@ctzhian/tiptap', '@tiptap/markdown', 'marked'].reduce(
  (from, name) => createRequire(from).resolve(name),
  path.join(root, 'package.json'),
);

/**
 * @param name file in tests/pages/, e.g. 'version-diff.tsx'
 * @param stubs import path (as written in a file of src/) to the source of
 *   the module used instead
 * @param dir package the page belongs to (the reader app has pages too)
 * @param alias more modules to replace everywhere: name -> file
 */
export async function bundlePage(
  name,
  stubs = {},
  { dir = root, alias = {} } = {},
) {
  const { outputFiles } = await esbuild.build({
    entryPoints: [path.join(dir, 'tests/pages', name)],
    bundle: true,
    write: false,
    format: 'iife',
    platform: 'browser',
    jsx: 'automatic',
    alias: { '@': path.join(dir, 'src'), marked, ...alias },
    define: {
      'process.env.NODE_ENV': '"production"',
      'import.meta.env': '{}',
    },
    plugins: [
      {
        name: 'stubs',
        setup(build) {
          build.onResolve({ filter: /.*/ }, ({ path: to, importer }) =>
            Object.hasOwn(stubs, to) &&
            importer.startsWith(path.join(dir, 'src'))
              ? { path: to, namespace: 'stub' }
              : undefined,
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
          // also packages that export a style as "swiper/css"
          build.onResolve({ filter: /\.css$|^swiper\/css/ }, () => ({
            path: 'css',
            namespace: 'no-css',
          }));
          build.onLoad({ filter: /.*/, namespace: 'no-css' }, () => ({
            contents: '',
          }));
        },
      },
      {
        // these packages are CommonJS with exports.default: read them the
        // way Vite does (esbuild follows Node here, as the admin package is
        // an ES module package)
        name: 'cjs-default',
        setup(build) {
          build.onResolve(
            { filter: /^(react-diff-viewer|lottie-react)$/ },
            ({ path }) => ({ path, namespace: 'cjs-default' }),
          );
          build.onLoad({ filter: /.*/, namespace: 'cjs-default' }, args => ({
            contents: `import m from ${JSON.stringify(require.resolve(args.path))}; export default m.default || m;`,
            resolveDir: root,
          }));
        },
      },
    ],
    loader: {
      '.svg': 'dataurl',
      '.png': 'dataurl',
      '.otf': 'dataurl',
      '.woff': 'empty',
      '.woff2': 'empty',
      '.ttf': 'empty',
    },
  });
  return outputFiles[0].text;
}
