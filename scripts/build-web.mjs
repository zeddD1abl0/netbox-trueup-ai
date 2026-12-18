// Bundles the web UI's JavaScript and CSS with esbuild.
//
// Usage: node scripts/build-web.mjs [--outdir DIR]
//
// The output is committed under internal/web/assets/dist and embedded in the
// binary. `make generate-check` runs this into a temporary directory and
// compares the result with the tree.
import { build } from 'esbuild';
import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');

// The esbuild version is pinned in both mise.toml (the CLI) and package.json
// (the API this script uses). They must agree, or a build could use one
// version and a check another.
function checkVersions() {
  const pkg = JSON.parse(readFileSync(resolve(root, 'package.json'), 'utf8'));
  const pinned = pkg.devDependencies?.esbuild;
  const mise = readFileSync(resolve(root, 'mise.toml'), 'utf8');
  const match = mise.match(/^\s*"npm:esbuild"\s*=\s*"([^"]+)"/m);
  if (!match) {
    throw new Error('mise.toml does not pin "npm:esbuild"');
  }
  if (match[1] !== pinned) {
    throw new Error(
      `esbuild is pinned to ${match[1]} in mise.toml but ${pinned} in package.json: keep them the same`,
    );
  }
}

function outdir() {
  const i = process.argv.indexOf('--outdir');
  if (i === -1) {
    return resolve(root, 'internal/web/assets/dist');
  }
  if (i + 1 >= process.argv.length) {
    throw new Error('--outdir needs a directory');
  }
  return resolve(process.argv[i + 1]);
}

checkVersions();

await build({
  absWorkingDir: root,
  entryPoints: [
    'internal/web/assets/src/app.js',
    'internal/web/assets/src/app.css',
  ],
  outdir: outdir(),
  bundle: true,
  minify: true,
  target: 'es2020',
  format: 'iife',
  legalComments: 'eof',
  logLevel: 'info',
});
