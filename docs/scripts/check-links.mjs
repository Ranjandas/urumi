// Checks every link inside the built docs site: the page must exist, and so must the heading a #fragment points at.
// Run after `astro build`. Redirect pages count as pages, so old addresses keep working.
import { readFileSync, readdirSync, statSync, existsSync } from 'node:fs';
import { join, dirname, relative } from 'node:path';
import { fileURLToPath } from 'node:url';

const dist = join(dirname(fileURLToPath(import.meta.url)), '..', 'dist');
const base = '/';

function htmlFiles(dir) {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) return htmlFiles(path);
    return name.endsWith('.html') ? [path] : [];
  });
}

const ids = new Map();
function idsOf(file) {
  if (!ids.has(file)) {
    const html = readFileSync(file, 'utf8');
    ids.set(file, new Set([...html.matchAll(/\sid="([^"]+)"/g)].map((m) => m[1])));
  }
  return ids.get(file);
}

function target(pathname) {
  const rel = pathname.slice(base.length).replace(/\/$/, '');
  for (const candidate of [join(dist, rel, 'index.html'), join(dist, rel)]) {
    if (existsSync(candidate) && statSync(candidate).isFile()) return candidate;
  }
  return null;
}

const problems = [];
for (const file of htmlFiles(dist)) {
  const html = readFileSync(file, 'utf8');
  for (const [, href] of html.matchAll(/\shref="([^"]+)"/g)) {
    if (!href.startsWith(base) || href.startsWith('//') || href.startsWith(base + '_astro/')) continue;
    const [pathname, fragment] = href.split('#');
    if (/\.(svg|png|jpg|xml|txt|sh|ps1|json|webmanifest)$/.test(pathname)) continue;
    const page = target(pathname);
    const from = relative(dist, file);
    if (!page) {
      problems.push(`${from}: ${href} goes to a page that doesn't exist`);
    } else if (fragment && !idsOf(page).has(decodeURIComponent(fragment))) {
      problems.push(`${from}: ${href} goes to a heading that doesn't exist`);
    }
  }
}

if (problems.length) {
  console.error([...new Set(problems)].join('\n'));
  process.exit(1);
}
console.log('Every link in the docs goes somewhere.');
