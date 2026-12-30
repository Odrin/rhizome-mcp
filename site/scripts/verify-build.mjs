import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const siteRoot = path.resolve(__dirname, '..');
const distDir = path.join(siteRoot, 'dist');

const BASE_PATH = '/rhizome-mcp';
const BASE_ORIGIN = 'https://odrin.github.io/rhizome-mcp/';

const contentPages = [
  { file: 'index.html', canonical: BASE_ORIGIN },
  { file: 'quick-start/index.html', canonical: `${BASE_ORIGIN}quick-start/` },
  { file: 'board/index.html', canonical: `${BASE_ORIGIN}board/` },
  { file: 'workflow/index.html', canonical: `${BASE_ORIGIN}workflow/` },
  { file: 'project-routing/index.html', canonical: `${BASE_ORIGIN}project-routing/` },
  { file: 'cli/index.html', canonical: `${BASE_ORIGIN}cli/` },
  { file: 'compare/index.html', canonical: `${BASE_ORIGIN}compare/` },
  { file: 'why-agents-need-leases/index.html', canonical: `${BASE_ORIGIN}why-agents-need-leases/` },
];

const requiredFiles = [
  ...contentPages.map((p) => p.file),
  '404.html',
  'sitemap-index.xml',
  'sitemap-0.xml',
  'robots.txt',
  'llms.txt',
  '.nojekyll',
  'assets/rhizome-mcp-logo.png',
  'assets/social-preview.png',
  'assets/articles/rhizome-1-0-to-1-10/agent-handoff.png',
  'assets/articles/rhizome-1-0-to-1-10/cover.png',
  'assets/articles/rhizome-1-0-to-1-10/cover.svg',
  'assets/articles/rhizome-1-0-to-1-10/lease-retry.png',
  'assets/articles/rhizome-1-0-to-1-10/lease-retry.svg',
  'assets/articles/rhizome-1-0-to-1-10/catalog-size.png',
  'assets/articles/rhizome-1-0-to-1-10/catalog-size.svg',
  'assets/demo/lease-expiry.gif',
  'assets/demo/review-superseded.gif',
  'assets/demo/reservation-conflict.gif',
  'assets/demo/board.png',
  'assets/demo/board-ui.png',
  'assets/demo/board-ui-dark.png',
  'assets/demo/board-graph.png',
  'assets/demo/board-graph-dark.png',
  'favicon/site.webmanifest',
  'favicon/favicon.ico',
];

const errors = [];

function fail(msg) {
  errors.push(msg);
}

for (const rel of requiredFiles) {
  const fullPath = path.join(distDir, rel);
  if (!fs.existsSync(fullPath)) {
    fail(`Missing required build file: dist/${rel}`);
  }
}

const sitemapPath = path.join(distDir, 'sitemap-0.xml');
if (fs.existsSync(sitemapPath)) {
  const sitemapContent = fs.readFileSync(sitemapPath, 'utf8');
  for (const page of contentPages) {
    if (!sitemapContent.includes(`<loc>${page.canonical}</loc>`)) {
      fail(`sitemap-0.xml is missing canonical URL: ${page.canonical}`);
    }
  }
}

const seenTitles = new Map();
const seenDescriptions = new Map();

for (const page of contentPages) {
  const fullPath = path.join(distDir, page.file);
  if (!fs.existsSync(fullPath)) continue;
  const html = fs.readFileSync(fullPath, 'utf8');

  const titleMatch = html.match(/<title>([^<]+)<\/title>/i);
  if (!titleMatch || !titleMatch[1].trim()) {
    fail(`${page.file}: missing or empty <title>`);
  } else {
    const title = titleMatch[1].trim();
    if (seenTitles.has(title)) {
      fail(`${page.file}: duplicate <title> "${title}" (already used on ${seenTitles.get(title)})`);
    }
    seenTitles.set(title, page.file);
  }

  const descMatch = html.match(/<meta\s+name=["']description["']\s+content=["']([^"']*)["']/i)
    || html.match(/<meta\s+content=["']([^"']*)["']\s+name=["']description["']/i);
  if (!descMatch || !descMatch[1].trim()) {
    fail(`${page.file}: missing or empty meta description`);
  } else {
    const desc = descMatch[1].trim();
    if (seenDescriptions.has(desc)) {
      fail(`${page.file}: duplicate meta description (already used on ${seenDescriptions.get(desc)})`);
    }
    seenDescriptions.set(desc, page.file);
  }

  if (!html.includes(`rel="canonical" href="${page.canonical}"`) && !html.includes(`rel='canonical' href='${page.canonical}'`)) {
    fail(`${page.file}: missing canonical link for ${page.canonical}`);
  }

  if (!html.includes('property="og:title"')) {
    fail(`${page.file}: missing og:title`);
  }
  if (!html.includes('property="og:description"')) {
    fail(`${page.file}: missing og:description`);
  }
  if (!html.includes(`property="og:image" content="${BASE_ORIGIN}assets/social-preview.png"`)) {
    fail(`${page.file}: missing og:image pointing to ${BASE_ORIGIN}assets/social-preview.png`);
  }
  if (!html.includes('type="application/ld+json"')) {
    fail(`${page.file}: missing JSON-LD structured data`);
  }

  const mainMatch = html.match(/<main\b[^>]*>([\s\S]*?)<\/main>/i);
  if (!mainMatch) {
    fail(`${page.file}: missing <main> element`);
  } else {
    const plainText = mainMatch[1]
      .replace(/<script[\s\S]*?<\/script>/gi, ' ')
      .replace(/<style[\s\S]*?<\/style>/gi, ' ')
      .replace(/<[^>]+>/g, ' ')
      .replace(/\s+/g, ' ')
      .trim();
    if (plainText.length <= 500) {
      fail(`${page.file}: <main> plain text length is too short (${plainText.length} <= 500 chars)`);
    }
  }

  if (/docsify/i.test(html)) {
    fail(`${page.file}: unexpected "docsify" reference found`);
  }
  if (html.includes('../docs/')) {
    fail(`${page.file}: broken relative "../docs/" reference found`);
  }
}

const indexHtmlPath = path.join(distDir, 'index.html');
if (fs.existsSync(indexHtmlPath)) {
  const indexHtml = fs.readFileSync(indexHtmlPath, 'utf8');
  if (!indexHtml.includes('name="google-site-verification" content="nd1qjvvsFIeYlYTlcIvBC4xr6vWr19OBGwmZiPB9GCE"')) {
    fail('index.html: missing google-site-verification meta tag');
  }
  const redirectMatch = indexHtml.match(/<script>((?:\(function \(\) \{[\s\S]*?\}\)\(\);))<\/script>/);
  if (!redirectMatch) {
    fail('index.html: missing valid legacy Docsify hash-router redirect script');
  } else {
    try {
      new Function(redirectMatch[1]);
    } catch (err) {
      fail(`index.html: legacy redirect script syntax error: ${err.message}`);
    }
  }
}

function collectHtmlFiles(dir) {
  const out = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      out.push(...collectHtmlFiles(full));
    } else if (entry.isFile() && entry.name.endsWith('.html')) {
      out.push(full);
    }
  }
  return out;
}

const allHtmlFiles = fs.existsSync(distDir) ? collectHtmlFiles(distDir) : [];
const htmlCache = new Map();
function readCachedHtml(filePath) {
  if (!htmlCache.has(filePath)) {
    htmlCache.set(filePath, fs.readFileSync(filePath, 'utf8'));
  }
  return htmlCache.get(filePath);
}

const attrRegex = /\b(href|src)=["']([^"']+)["']/gi;

for (const htmlFile of allHtmlFiles) {
  const relHtml = path.relative(distDir, htmlFile);
  const html = readCachedHtml(htmlFile);
  let match;
  while ((match = attrRegex.exec(html)) !== null) {
    const attrName = match[1].toLowerCase();
    const target = match[2];
    if (
      target.startsWith('http://') ||
      target.startsWith('https://') ||
      target.startsWith('mailto:') ||
      target.startsWith('vscode:') ||
      target.startsWith('data:') ||
      target.startsWith('//')
    ) {
      continue;
    }

    if (target.startsWith('#')) {
      if (attrName === 'href' && target.length > 1 && target !== '#_top') {
        const frag = decodeURIComponent(target.slice(1));
        if (!html.includes(`id="${frag}"`) && !html.includes(`id='${frag}'`)) {
          fail(`${relHtml}: broken same-page anchor ${target}`);
        }
      }
      continue;
    }

    if (target.includes('../docs/')) {
      fail(`${relHtml}: forbidden relative link containing "../docs/": ${target}`);
      continue;
    }

    if (target.startsWith('/')) {
      if (target !== BASE_PATH && !target.startsWith(`${BASE_PATH}/`)) {
        fail(`${relHtml}: root-relative URL missing base "${BASE_PATH}/": ${target}`);
        continue;
      }
      const hashIdx = target.indexOf('#');
      const frag = hashIdx !== -1 ? decodeURIComponent(target.slice(hashIdx + 1)) : '';
      const cleanPath = target.split('#')[0].split('?')[0];
      const subPath = cleanPath.slice(BASE_PATH.length).replace(/^\/+/, '');
      const candidates = subPath === ''
        ? [path.join(distDir, 'index.html')]
        : [
            path.join(distDir, subPath),
            path.join(distDir, subPath, 'index.html'),
            path.join(distDir, `${subPath}.html`),
          ];
      const existing = candidates.find((candidate) => fs.existsSync(candidate));
      if (!existing) {
        fail(`${relHtml}: broken internal target ${target}`);
      } else if (attrName === 'href' && frag && frag !== '_top' && existing.endsWith('.html')) {
        const targetHtml = readCachedHtml(existing);
        if (!targetHtml.includes(`id="${frag}"`) && !targetHtml.includes(`id='${frag}'`)) {
          fail(`${relHtml}: broken anchor target ${target}`);
        }
      }
    }
  }
}

if (errors.length > 0) {
  console.error('Build verification FAILED:');
  for (const err of errors) {
    console.error(`  - ${err}`);
  }
  process.exit(1);
}

console.log(
  `Build verification PASSED: ${contentPages.length} content pages, ${allHtmlFiles.length} HTML files, 0 broken links or SEO errors.`
);
