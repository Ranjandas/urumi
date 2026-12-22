// Takes a scenario from start to report in a real browser, with a built urumi and the UI inside it: works in the
// terminal and the editor, answers a question, submits, and reads the report. Any script error, failed request or
// content security policy violation fails it.
//
//   node web/e2e/scenario.mjs <urumi program>
//
// It uses the Chrome on this computer, and a throwaway home folder. If it fails, it leaves a picture of the page in
// $E2E_OUTPUT, or in the temporary folder. See scripts/test-release.sh for the checks that also run on Windows.
import { spawn } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright-core';

const program = process.argv[2];
if (!program) {
  console.error('usage: node web/e2e/scenario.mjs <urumi program>');
  process.exit(2);
}
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const outputDir = process.env.E2E_OUTPUT || tmpdir();
const home = mkdtempSync(path.join(tmpdir(), 'urumi-e2e-'));
const MARKER = 'urumi-smoke-verified';

/** Hides the sign-in token, because the output of CI is public. */
const mask = (text) => text.replace(/#(boot|token)=[^\s)]*/g, '#$1=...');

/** Starts urumi, and returns it with the link that opens and signs in to its page. */
async function startUrumi() {
  const urumi = spawn(
    path.resolve(program),
    ['ui', '--no-open', '--db', path.join(home, 'urumi.db'), '--pack-dir', path.join(root, 'packs')],
    { env: { ...process.env, HOME: home, URUMI_NO_DEFAULT_CATALOG: '1' }, stdio: ['ignore', 'pipe', 'pipe'] },
  );
  let output = '';
  const link = new Promise((resolve, reject) => {
    const read = (data) => {
      output += data;
      const found = /^Open browser: *(\S+)\s/m.exec(output);
      if (found) resolve(found[1]);
    };
    urumi.stdout.on('data', read);
    urumi.stderr.on('data', read);
    urumi.on('error', reject);
    urumi.on('exit', (code) => reject(new Error(`urumi ended with ${code}:\n${mask(output)}`)));
    setTimeout(() => reject(new Error(`urumi didn't start:\n${mask(output)}`)), 30_000).unref();
  });
  return { urumi, link: await link };
}

/** Collects everything the browser reports as an error. */
function watchForErrors(page) {
  const errors = [];
  page.on('pageerror', (err) => errors.push(`script error: ${err.stack ?? err.message}`));
  page.on('crash', () => errors.push('the page crashed'));
  page.on('console', (message) => {
    if (message.type() !== 'error') return;
    const { url } = message.location();
    // Starting a scenario that isn't trusted yet is refused, and that opens the trust question.
    if (/status of 409/.test(message.text()) && new URL(url).pathname === '/api/sessions') return;
    errors.push(`console: ${message.text()} (${url})`);
  });
  return errors;
}

async function takeScenario(page, link) {
  const step = (name) => console.log(`ok: ${name}`);
  const button = (name) => page.getByRole('button', { name, exact: true });

  await page.goto(link);
  await page.getByRole('button', { name: /Urumi CI Smoke Trial/ }).click();
  await button('exec (exec)').click();
  await button('Start').click();
  await button('Trust and start').click();
  await button('Enter practice').click({ timeout: 60_000 });
  const question = page.getByRole('region', { name: 'Question' });
  await question.getByRole('heading', { name: 'Create Verified Smoke Artifact' }).waitFor();
  step('started a scenario');

  // The terminal draws on a canvas, so the file it writes is the proof that it works.
  const files = page.getByRole('region', { name: 'Files' });
  const artifact = files.getByRole('button', { name: 'artifact.txt', exact: true });
  await page.getByRole('textbox', { name: 'Terminal input' }).first().focus();
  await page.waitForTimeout(1000); // keys typed before the shell is connected are lost
  await page.keyboard.type('echo from-the-terminal > artifact.txt\n');
  for (let tries = 0; !(await artifact.isVisible()); tries++) {
    if (tries === 20) throw new Error('the command typed in the terminal did not make artifact.txt');
    await page.waitForTimeout(500);
    await files.getByRole('button', { name: 'Refresh files' }).click();
  }
  step('ran a command in the terminal');

  await artifact.click();
  await files.locator('.monaco-editor').getByText('from-the-terminal').click();
  await page.keyboard.press('ControlOrMeta+A');
  await page.keyboard.type(MARKER);
  await page.keyboard.press('ControlOrMeta+S');
  await question.getByRole('button', { name: 'Run check' }).click();
  await question.getByText('artifact.txt exists and matches expected marker').waitFor();
  step('edited and saved a file, and checked it');

  await question.getByRole('button', { name: 'Next' }).click();
  await question.getByRole('heading', { name: 'Grader Isolation Guarantee' }).waitFor();
  const answer = (pressed) => question.getByRole('button', { name: /stay strictly on the host engine/, pressed });
  await answer(false).click();
  await answer(true).waitFor();
  await question.getByLabel(/Private notes/).fill('typed in the browser');
  await question.getByText('Saved', { exact: true }).waitFor();
  await page.reload();
  await page.getByTitle(/^Q2:/).click();
  await answer(true).waitFor();
  if ((await question.getByLabel(/Private notes/).inputValue()) !== 'typed in the browser') {
    throw new Error('the notes were not saved');
  }
  step('answered a question, and the answer was still there after a reload');

  await button('Submit').click();
  await button('Confirm submit').click();
  await page.getByRole('heading', { name: 'Passed with 100%' }).waitFor({ timeout: 60_000 });
  step('submitted, and the report says 100%');
}

let failed = false;
let urumi;
let browser;
try {
  const started = await startUrumi();
  urumi = started.urumi;
  browser = await chromium.launch({ channel: 'chrome' });
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  page.setDefaultTimeout(20_000);
  const errors = watchForErrors(page);
  try {
    await takeScenario(page, started.link);
    if (errors.length > 0) throw new Error('the page had errors');
    console.log('ok: no script errors, failed requests or policy violations');
  } catch (err) {
    mkdirSync(outputDir, { recursive: true });
    const picture = path.join(outputDir, 'urumi-e2e-failure.png');
    await page.screenshot({ path: picture }).catch(() => undefined);
    console.error(`${mask(errors.join('\n'))}\nA picture of the page: ${picture}`);
    throw err;
  }
} catch (err) {
  failed = true;
  console.error('FAIL:', mask(String(err?.stack ?? err)));
} finally {
  await browser?.close();
  if (urumi && urumi.exitCode === null) {
    const ended = new Promise((resolve) => urumi.once('exit', resolve));
    urumi.kill('SIGINT');
    await ended;
  }
  rmSync(home, { recursive: true, force: true, maxRetries: 5 });
}
process.exit(failed ? 1 : 0);
