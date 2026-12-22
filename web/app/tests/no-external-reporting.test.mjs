// Run after `pnpm build`: node --test tests/no-external-reporting.test.mjs
// (APP_DIST_DIR=<dir> checks another build output, e.g. one copied out of an image.)
//
// The front end must not send visitors' data to third parties: the upstream
// build reported errors and session replays to the vendor's Sentry and loaded
// a hidden 0x0 vendor image on every page.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const distDir = process.env.APP_DIST_DIR || path.join(appDir, 'dist');

const FORBIDDEN = [
  'sentry.baizhi.cloud', // vendor Sentry host (DSN and source map upload)
  'sentry_key=', // Sentry envelope auth
  'release.baizhi.cloud/panda-wiki/icon.png', // hidden footer image
];

function* files(dir, skip = new Set()) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (skip.has(entry.name)) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) yield* files(full, skip);
    else if (/\.(c|m)?js$|\.json$|\.html$/.test(entry.name)) yield full;
  }
}

function findForbidden(dirs) {
  const hits = [];
  for (const dir of dirs) {
    for (const file of files(dir, new Set(['cache', 'node_modules']))) {
      const text = fs.readFileSync(file, 'utf8');
      for (const needle of FORBIDDEN) {
        if (text.includes(needle))
          hits.push(`${path.relative(distDir, file)}: ${needle}`);
      }
    }
  }
  return hits;
}

test('build output exists', () => {
  assert.ok(
    fs.existsSync(path.join(distDir, 'BUILD_ID')),
    `no build output in ${distDir}; run pnpm build first`,
  );
});

test('browser and server bundles contain no external reporting', () => {
  const dirs = [path.join(distDir, 'static'), path.join(distDir, 'server')];
  // the standalone output (what the image ships) has its own copy of server/
  const standalone = path.join(distDir, 'standalone', 'app', 'dist');
  if (fs.existsSync(standalone)) dirs.push(standalone);
  const hits = findForbidden(dirs.filter(d => fs.existsSync(d)));
  assert.deepEqual(hits, []);
});

test('no Sentry tunnel route', () => {
  const manifest = fs.readFileSync(
    path.join(distDir, 'routes-manifest.json'),
    'utf8',
  );
  assert.ok(
    !manifest.includes('/monitoring'),
    'routes-manifest has /monitoring',
  );
});

test('sources do not use the Sentry SDK', () => {
  const pkg = JSON.parse(
    fs.readFileSync(path.join(appDir, 'package.json'), 'utf8'),
  );
  const deps = { ...pkg.dependencies, ...pkg.devDependencies };
  assert.deepEqual(
    Object.keys(deps).filter(name => name.startsWith('@sentry/')),
    [],
  );
  const users = [];
  const roots = ['src', 'next.config.ts'].map(p => path.join(appDir, p));
  const walk = p => {
    if (fs.statSync(p).isDirectory())
      fs.readdirSync(p).forEach(n => walk(path.join(p, n)));
    else if (
      /\.(t|j)sx?$/.test(p) &&
      /@sentry\//.test(fs.readFileSync(p, 'utf8'))
    )
      users.push(path.relative(appDir, p));
  };
  roots.forEach(walk);
  assert.deepEqual(users, []);
});
