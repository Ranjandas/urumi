// Checks that the urumi.yaml reference page lists every field in the
// scenario, pack and collection JSON schemas, and nothing that isn't in them.
//
// The page marks each table with a comment that names the part of the schema
// it describes, such as {/* schema: root */} or {/* schema: target */}. The
// first column of each row under it holds a field path relative to that part,
// in backticks, such as `metadata.id` or `transport.type`.
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const here = (p) => fileURLToPath(new URL(p, import.meta.url));
const schema = JSON.parse(readFileSync(here('../../pkg/schema/scenario.v1beta1.schema.json'), 'utf8'));
const packSchema = JSON.parse(readFileSync(here('../../pkg/schema/pack.v1beta1.schema.json'), 'utf8'));
const collectionSchema = JSON.parse(
  readFileSync(here('../../pkg/schema/collection.v1beta1.schema.json'), 'utf8'),
);
const page = readFileSync(here('../src/content/docs/reference/urumi-yaml.mdx'), 'utf8');

// Every field path in the schema, grouped by part: "root" or a $defs name.
// A field with its own properties is described by its children, not itself.
function walk(node, prefix, out) {
  for (const [name, child] of Object.entries(node.properties ?? {})) {
    const path = prefix ? `${prefix}.${name}` : name;
    const items = child.type === 'array' ? child.items ?? {} : null;
    if (child.properties) {
      walk(child, path, out);
    } else if (items?.properties) {
      walk(items, `${path}[]`, out);
    } else {
      out.add(path);
    }
  }
  return out;
}

const expected = new Map([['root', walk(schema, '', new Set())]]);
for (const [name, def] of Object.entries(schema.$defs ?? {})) {
  expected.set(name, walk(def, '', new Set()));
}
// The pack's fields are under {/* schema: pack.root */}.
expected.set('pack.root', walk(packSchema, '', new Set()));
// The collection's fields are under {/* schema: collection.root */}.
expected.set('collection.root', walk(collectionSchema, '', new Set()));

const documented = new Map();
let part = null;
for (const line of page.split('\n')) {
  const marker = line.match(/\{\/\*\s*schema:\s*([\w.-]+)\s*\*\/\}/);
  if (marker) {
    part = marker[1];
    if (!documented.has(part)) documented.set(part, new Set());
    continue;
  }
  if (/^#{1,6}\s/.test(line)) part = null;
  const row = line.match(/^\|\s*`([^`]+)`/);
  if (part && row) documented.get(part).add(row[1]);
}

const problems = [];
for (const [name, fields] of expected) {
  const doc = documented.get(name) ?? new Set();
  for (const f of fields) if (!doc.has(f)) problems.push(`missing from the page: ${name}: ${f}`);
}
for (const [name, fields] of documented) {
  const want = expected.get(name);
  if (!want) {
    problems.push(`the page names an unknown schema part: ${name}`);
    continue;
  }
  for (const f of fields) if (!want.has(f)) problems.push(`not in the schema: ${name}: ${f}`);
}

if (problems.length) {
  console.error('reference/urumi-yaml.mdx is out of step with the schemas in pkg/schema:');
  for (const p of problems) console.error(`  ${p}`);
  process.exit(1);
}
const total = [...expected.values()].reduce((n, s) => n + s.size, 0);
console.log(`urumi.yaml reference covers all ${total} schema fields.`);
