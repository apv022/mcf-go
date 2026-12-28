// Drives exported pages in a real browser through file:// addresses.
// Usage: CHROME=/path/to/chrome NODE_PATH=DIR_WITH_PLAYWRIGHT_CORE \
//   node scripts/browser_test.mjs MCF_GO_BINARY [SCREENSHOT_DIR]
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const { chromium } = createRequire(path.join(process.env.NODE_PATH ?? '.', 'x.js'))('playwright-core');
const [binary, shots] = process.argv.slice(2);
const root = fileURLToPath(new URL('..', import.meta.url));
const work = fs.mkdtempSync(path.join(os.tmpdir(), 'mcf-browser-'));
const course = path.join(work, 'course');
let file;
for (const line of fs.readFileSync(path.join(root, 'testdata/export.txt'), 'utf8').split('\n')) {
  const start = /^-- (.*) --$/.exec(line);
  if (start) {
    file = path.join(course, start[1]);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, '');
  } else if (file) fs.appendFileSync(file, line + '\n');
}
execFileSync(binary, ['export', course, '-o', path.join(work, 'one.html')]);
execFileSync(binary, ['export', course, '-o', path.join(work, 'site')]);

const browser = await chromium.launch({ executablePath: process.env.CHROME, args: ['--no-sandbox', '--headless=new'] });
let checks = 0;
const check = (actual, expected, what) => {
  assert.deepEqual(actual, expected, what);
  checks++;
};

async function open(address, options = {}) {
  const context = await browser.newContext({ viewport: { width: 1200, height: 900 }, ...options });
  const page = await context.newPage();
  page.problems = [];
  page.on('console', (message) => message.type() === 'error' && page.problems.push(message.text()));
  page.on('pageerror', (error) => page.problems.push(String(error)));
  page.on('request', (request) => /^https?:/.test(request.url()) && page.problems.push('requested ' + request.url()));
  await page.goto(address);
  return page;
}

async function lessonOne(page, name) {
  await page.locator('#lesson-one .katex').first().waitFor();
  check(await page.locator('.katex').count() >= 3, true, name + ': math is rendered');
  check(await page.locator('.katex-error').count(), 0, name + ': no TeX errors');
  check(await page.evaluate(() => window.pwned), undefined, name + ': packaged scripts do not run');
  check(await page.evaluate(async () => (await document.fonts.load('16px KaTeX_Main')).length > 0), true, name + ': fonts load');
  check(await page.locator('img').first().evaluate((image) => image.naturalWidth > 0), true, name + ': images load');
  const quiz = page.locator('[id="lesson-one.quiz"]');
  check(await quiz.locator('.question').count(), 2, name + ': two of three questions are drawn');
  const order = await quiz.locator('.question').evaluateAll((list) => list.map((item) => item.id));
  await page.reload();
  check(await quiz.locator('.question').evaluateAll((list) => list.map((item) => item.id)), order, name + ': the draw is kept');
  for (const id of order) {
    const question = page.locator(`[id="${id}"]`);
    if (id.endsWith('.mc')) await question.locator('input[value="a"]').check();
    if (id.endsWith('.number')) await question.locator('.response').fill('9.85 kg');
    if (id.endsWith('.match')) {
      await question.locator('select').nth(0).selectOption('b');
      await question.locator('select').nth(1).selectOption('a');
    }
  }
  check(await quiz.locator('.solution:visible').count(), 0, name + ': answers are hidden before submitting');
  await quiz.locator('.submit').click();
  check(await quiz.locator('.score').textContent(), '2 of 2 points (100%). Passed.', name + ': score');
  await page.reload();
  check(await quiz.locator('.score').textContent(), '2 of 2 points (100%). Passed.', name + ': the score survives a reload');
}

async function lessonTwo(page, name) {
  const question = (id) => page.locator(`[id="lesson-two.${id}"]`);
  const result = (id) => question(id).locator('.result').textContent();
  await question('order').locator('.check').click();
  check(await result('order'), 'Not correct.', name + ': order as given');
  await question('order').getByRole('button', { name: 'Move down: Item one' }).press('Enter');
  await question('order').locator('.check').click();
  check(await result('order'), 'Correct, 1 of 1 point.', name + ': reordered by keyboard');
  await question('many').locator('input[value="a"]').check();
  await question('many').locator('.check').click();
  check(await result('many'), 'Partly correct, 0.5 of 1 point.', name + ': partial credit');
  await question('truth').locator('.check').click();
  check(await result('truth'), 'Answer first.', name + ': unanswered');
  await question('truth').locator('input[value="false"]').check();
  await question('truth').locator('.check').click();
  check(await result('truth'), 'Correct, 1 of 1 point.', name + ': true or false');
  await question('short').locator('.response').fill(' modular curriculum format');
  await question('short').locator('.check').click();
  check(await result('short'), 'Correct, 1 of 1 point.', name + ': short answer');
  await question('open').locator('.response').fill('Alpha is one two.');
  await question('open').locator('.check').click();
  check(await result('open'), 'Not complete yet: 4 words, 1 sentence, 1 listed keyword.', name + ': completion');
  await question('essay').locator('.response').fill('Some text.');
  await question('essay').locator('.check').click();
  check(await result('essay'), 'Saved: 2 words, 1 sentence. A person has to evaluate this answer.', name + ': essay');
}

const single = pathToFileURL(path.join(work, 'one.html')).href;
const site = pathToFileURL(path.join(work, 'site')).href;
try {
  const one = await open(single);
  check(await one.locator('[data-section]:visible').count(), 1, 'one file: one section at a time');
  await one.getByRole('link', { name: 'Lesson one' }).first().click();
  await lessonOne(one, 'one file');
  if (shots) await one.screenshot({ path: path.join(shots, 'one-light.png'), fullPage: true });
  await one.locator('#lesson-one [data-section], #lesson-one a', { hasText: 'Next lesson' }).click();
  await one.locator('#lesson-two').waitFor(); // the page changes section after the click has returned
  check(await one.locator('#lesson-one').isVisible(), false, 'one file: a link to a lesson opens it');
  await lessonTwo(one, 'one file');
  await one.selectOption('#theme', 'dark');
  if (shots) await one.screenshot({ path: path.join(shots, 'one-dark.png'), fullPage: true });
  check(one.problems, [], 'one file: no errors and no network');

  const first = await open(site + '/lesson-one.html');
  await lessonOne(first, 'site');
  await first.getByRole('link', { name: 'Next: Lesson two' }).click();
  await lessonTwo(first, 'site');
  await first.getByRole('link', { name: 'Overview' }).click();
  check(await first.locator('h1').textContent(), 'Everything', 'site: overview');
  if (shots) await first.screenshot({ path: path.join(shots, 'site-overview.png'), fullPage: true });
  check(first.problems, [], 'site: no errors and no network');

  const plain = await open(single, { javaScriptEnabled: false });
  check(await plain.locator('[data-section]:visible').count(), 3, 'no script: everything is shown');
  check(await plain.locator('.check:visible').count(), 0, 'no script: no dead buttons');

  const phone = await open(site + '/lesson-one.html', { viewport: { width: 360, height: 740 } });
  check(await phone.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, 'phone: no sideways scrolling');
  if (shots) await phone.screenshot({ path: path.join(shots, 'phone.png'), fullPage: true });
  const printed = await open(single);
  await printed.pdf({ path: path.join(shots ?? work, 'print.pdf') });
  checks++;
} finally {
  await browser.close();
  fs.rmSync(work, { recursive: true, force: true });
}
console.log(`${checks} checks passed`);
