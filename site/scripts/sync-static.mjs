import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const siteRoot = path.resolve(__dirname, '..');
const publicDir = path.join(siteRoot, 'public');

const mappings = [
  {
    src: path.join(siteRoot, 'assets'),
    dest: path.join(publicDir, 'assets'),
    filter: (sourcePath) => path.basename(sourcePath) !== 'theme.css',
  },
  {
    src: path.join(siteRoot, 'favicon'),
    dest: path.join(publicDir, 'favicon'),
    filter: () => true,
  },
];

fs.mkdirSync(publicDir, { recursive: true });

for (const { src, dest, filter } of mappings) {
  if (!fs.existsSync(src)) {
    throw new Error(`Missing source asset directory: ${src}`);
  }
  fs.rmSync(dest, { recursive: true, force: true });
  fs.cpSync(src, dest, { recursive: true, filter });
}

console.log('Synced site/assets and site/favicon into site/public/.');
