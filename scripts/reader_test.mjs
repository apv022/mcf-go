// Runs testdata/evaluation.json against the evaluator that exported pages use.
// The Go tests run the same file, so both must agree.
// Usage: node scripts/reader_test.mjs
import fs from 'node:fs';
import vm from 'node:vm';

const read = (name) => fs.readFileSync(new URL('../' + name, import.meta.url), 'utf8');
const context = vm.createContext({});
vm.runInContext(read('reader/evaluate.js'), context);

let passed = 0;
let failed = 0;
for (const { name, question, cases } of JSON.parse(read('testdata/evaluation.json'))) {
  for (const { response, complete, correct, earned, extra = {} } of cases) {
    const got = context.mcf.evaluate(question, response);
    const shown = ['options', 'premises', 'responses', 'items'].flatMap((list) =>
      (question[list] ?? [])
        .filter((entry) => entry.feedback)
        .map((entry) => `${list.slice(0, -1)}/${entry.id}`)
        .filter((id) => got.selected.includes(id)));
    const same =
      got.complete === complete && got.correct === correct &&
      (earned === null ? got.earned === null : Math.abs(got.earned - earned) < 1e-12) &&
      ['words', 'sentences', 'keywords'].every((key) => extra[key] === undefined || got[key] === extra[key]) &&
      (extra.feedback === undefined || JSON.stringify(shown) === JSON.stringify(extra.feedback));
    if (same) passed++;
    else {
      failed++;
      console.error(`FAIL ${name}: ${JSON.stringify(response)} gave ${JSON.stringify(got)}`);
    }
  }
}
// What the Go library says about the cases of MCF 1.2 (TestPageCases).
const pageCases = JSON.parse(read('testdata/page-cases.json'));
const near = (a, b) => (a === null || a === undefined ? b === null || Number.isNaN(b) : Math.abs(a - b) <= 1e-12 + 1e-9 * Math.abs(a));
for (const { name, question, response, checks, invalid = false, complete, correct, earned, selected = [], expression } of pageCases) {
  let same, got;
  if (expression) {
    try {
      got = context.mcf.compile(expression.source, expression.names)(expression.values);
      same = !invalid && near(expression.want, got);
    } catch (error) {
      got = error.message;
      same = invalid && !(error instanceof TypeError);
    }
  } else {
    got = context.mcf.evaluate(question, response, (_, i) => checks[i]);
    same = invalid ? got.problem !== undefined : got.problem === undefined &&
      got.complete === complete && got.correct === correct && (earned === null ? got.earned === null : near(earned, got.earned)) &&
      JSON.stringify(got.selected.filter((id) => /^(case|check)/.test(id))) === JSON.stringify(selected);
  }
  if (same) passed++;
  else {
    failed++;
    console.error(`FAIL ${name}: ${JSON.stringify(response ?? expression)} gave ${JSON.stringify(got)}, not ${JSON.stringify({ invalid, complete, correct, earned, selected })}`);
  }
}
console.log(`${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
