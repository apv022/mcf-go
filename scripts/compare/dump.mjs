// Prints one JSON line per package or answer: what mcf-npm makes of it.
//   node dump.mjs MCF_NPM_DIR packages < LIST       one path per line
//   node dump.mjs MCF_NPM_DIR answers < QUESTIONS   one {"question", "response"} per line
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const [checkout, what] = process.argv.slice(2);
const load = (name) => import(pathToFileURL(path.resolve(checkout, 'dist/src', name)));
const input = fs.readFileSync(0, 'utf8').split('\n').filter(Boolean);
const out = [];
if (what === 'answers') {
  const { evaluateQuestion, earnedPoints, responseComplete } = await load('reader/questions.js');
  const { evaluateEssay } = await load('reader/essays.js');
  for (const text of input) {
    const { question, response } = JSON.parse(text);
    if (question.type === 'essay' || question.type === 'open_response') {
      const { complete, words, sentences, keywords } = evaluateEssay(String(response ?? ''), question);
      out.push({ answer: { complete, words, sentences, keywords } });
    } else {
      const complete = responseComplete(question, response);
      out.push({ answer: { complete, correct: evaluateQuestion(question, response), earned: earnedPoints(question, response) } });
    }
  }
} else {
  const { validatePackage } = await load('package.js');
  for (const name of input) {
    const line = { input: name };
    try {
      const result = await validatePackage(name);
      const errors = result.diagnostics.filter((item) => item.severity === 'error');
      line.valid = result.valid;
      line.codes = errors.map((item) => item.code);
      line.shown = errors.map((item) => `${item.file}:${item.location?.line ?? ''}: ${item.code}: ${item.message}`);
      if (result.valid) {
        const { root, sourceType, diagnostics, ...model } = result.package;
        line.model = model;
      }
    } catch (error) {
      line.crash = String(error);
    }
    out.push(line);
  }
}
for (const line of out) process.stdout.write(JSON.stringify(line) + '\n');
// mcf-npm's archive reader can leave handles open.
process.stdout.write('', () => process.exit(0));
