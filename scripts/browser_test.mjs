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
function extract(name, directory) {
  let file;
  for (const line of fs.readFileSync(path.join(root, 'testdata', name), 'utf8').split('\n')) {
    const start = /^-- (.*) --$/.exec(line);
    if (start) {
      file = path.join(directory, start[1]);
      fs.mkdirSync(path.dirname(file), { recursive: true });
      fs.writeFileSync(file, '');
    } else if (file) fs.appendFileSync(file, line + '\n');
  }
}
const course = path.join(work, 'course');
extract('export.txt', course);
execFileSync(binary, ['export', course, '-o', path.join(work, 'one.html')]);
execFileSync(binary, ['export', course, '-o', path.join(work, 'site')]);

const candidate = path.join(work, 'candidate');
extract('export-1.2.txt', candidate);
execFileSync(binary, ['export', candidate, '-o', path.join(work, 'new.html')], { stdio: 'pipe' });
execFileSync(binary, ['export', candidate, '-o', path.join(work, 'new')], { stdio: 'pipe' });
const hasRuntime = fs.existsSync(path.join(work, 'new/reader/figures.js'));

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

// Figures, a worked example and the question types of MCF 1.2.
async function newBlocks(page, name) {
  const at = (id) => page.locator(`[id="lesson-new.${id}"]`);
  const result = (id) => at(id).locator('.result').first();
  check(await page.locator('.mcf-figure').first().getAttribute('data-figure').then((text) => JSON.parse(text).id), 'line', name + ': mount point');
  check(await at('steps.solve').locator('.step:visible').count(), 0, name + ': steps start closed');
  await at('steps.solve').locator('.next-step').click();
  check(await at('steps.solve').locator('.step:visible').count(), 1, name + ': one step at a time');
  await page.reload();
  await at('steps.solve').locator('.all-steps').click();
  check(await at('steps.solve').locator('.step:visible, .conclusion:visible').count(), 3, name + ': all steps');
  await at('double').locator('.response').fill('x + x');
  await at('double').locator('.check').click();
  check((await result('double').textContent()).startsWith('Correct'), true, name + ': a check in a step');

  await at('formula').locator('.response').fill('x\u00b2');
  await at('formula').locator('.check').click();
  check((await result('formula').textContent()).startsWith('This cannot be read.'), true, name + ': an invalid expression is not wrong');
  await at('formula').locator('.response').fill('2');
  await at('formula').locator('.check').click();
  check(await at('formula').getByText('That is the derivative.').isVisible(), true, name + ': a feedback case');
  await at('formula').locator('.response').fill('x(x) + C');
  await at('formula').locator('.check').click();
  check((await result('formula').textContent()).startsWith('Correct'), true, name + ': up to a constant');

  const cells = at('grid').locator('input');
  check(await cells.count(), 4, name + ': a grid of inputs');
  for (const [i, text] of ['0.5', '0', '1', '1/2'].entries()) await cells.nth(i).fill(text);
  await at('grid').locator('.check').click();
  check(await result('grid').textContent(), 'Partly correct, 3 of 4 points.', name + ': partial credit for a matrix');

  await at('measure').locator('input').first().fill('120');
  await at('measure').locator('.check').click();
  check(await result('measure').textContent(), 'Complete.', name + ': an observation');
  await at('program').locator('.check').click();
  check(await result('program').textContent(), 'Not complete yet.', name + ': the starter is no answer');
  await at('program').locator('.response').fill('def add(a, b):\n    return a + b');
  await at('program').locator('.check').click();
  check((await result('program').textContent()).startsWith('Complete.'), true, name + ': code');

  if (!hasRuntime) {
    check(await page.locator('.mcf-figure img').first().evaluate((image) => image.naturalWidth > 0), true, name + ': the figure is drawn');
    for (const id of ['steep', 'record']) {
      check(await at(id).locator('.needs-figure').isVisible(), true, name + ': a question without its figure says so');
      check(await at(id).locator('button').count(), 0, name + ': and has no dead buttons');
    }
    return;
  }
  check(await at('steep').locator('.needs-figure').isVisible(), false, name + ': the figure works');
  await at('steep').locator('.check').click();
  check(await at('steep').getByText('Look at the height at 3.').isVisible(), true, name + ': feedback of a check');
  await at('steps.solve').locator('.show-figure').click();
  await at('steep').locator('.check').click();
  check((await result('steep').textContent()).startsWith('Correct'), true, name + ': a step sets the figure, which answers the question');
  await at('record').locator('.record-row').click();
  check(await at('record').locator('input').first().inputValue(), '2', name + ': a row recorded from the figure');
  await page.reload();
  check((await result('steep').textContent()).startsWith('Correct'), true, name + ': the answer is kept');
}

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

  for (const [name, address] of [['new, one file', 'new.html'], ['new, site', 'new/lesson-new.html']]) {
    for (const width of [1200, 320]) {
      const page = await open(pathToFileURL(path.join(work, address)).href + (address === 'new.html' ? '#lesson-new' : ''), { viewport: { width, height: 800 } });
      await newBlocks(page, name);
      check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, name + ': no sideways scrolling');
      if (shots) await page.screenshot({ path: path.join(shots, `${address.split('/')[0]}-${width}.png`), fullPage: true });
      check(page.problems, [], name + ': no errors and no network');
    }
  }
  const still = await open(pathToFileURL(path.join(work, 'new.html')).href, { javaScriptEnabled: false });
  check(await still.locator('.step:visible').count(), 2, 'no script: every step is shown');
  check(await still.locator('.mcf-figure img:visible').count(), 1, 'no script: the figure is drawn');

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
