import { readFile, readdir, writeFile } from 'node:fs/promises';

const dist = new URL('../dist/', import.meta.url);
const snapshot = new URL('../src/styles/snapshot.css', import.meta.url);
const expected = ['board.css', 'board.js', 'snapshot.css'];

// Vite empties dist before building. Copy the standalone snapshot stylesheet
// independently of the application bundle.
await writeFile(new URL('snapshot.css', dist),
  (await readFile(snapshot, 'utf8')).replace(/\r\n?/g, '\n'), 'utf8');

const entries = await readdir(dist, { withFileTypes: true });
if (entries.some(entry => !entry.isFile()) ||
    entries.map(entry => entry.name).sort().join('\n') !== expected.join('\n')) {
  throw new Error('Unexpected board build outputs');
}

for (const [file, delimiter] of [
  ['board.js', /<\/script/i],
  ['board.css', /<\/style/i],
  ['snapshot.css', /<\/style/i],
]) {
  if (delimiter.test(await readFile(new URL(file, dist), 'utf8'))) {
    throw new Error(`Unsafe inline delimiter in ${file}`);
  }
}
