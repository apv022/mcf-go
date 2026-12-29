// Answers one JSON request per line about MCF 1.2-rc.1 with mcf-npm; see compare12.py.
//   node dump12.mjs MCF_NPM_DIR
import fs from 'node:fs';
import path from 'node:path';
import readline from 'node:readline';
import { pathToFileURL } from 'node:url';

const load = (name) => import(pathToFileURL(path.resolve(process.argv[2], 'dist/src', name)));
const { validatePackage } = await load('package.js');
const { packageFeatures, lessonsOf } = await load('features.js');
const { evaluateResponse } = await load('evaluate.js');
const { downlevel, writePackage } = await load('downlevel.js');
const { evaluateExpression, ExpressionError } = await load('interactive/expression.js');
const { parseCsv } = await load('interactive/model.js');

const parsed = new Map();
async function parse(name) {
  if (!parsed.has(name)) parsed.set(name, await validatePackage(name));
  return parsed.get(name);
}

async function answer(r) {
  switch (r.op) {
    case 'package': {
      const result = await parse(r.package);
      const errors = result.diagnostics.filter((item) => item.severity === 'error');
      const out = { valid: result.valid, codes: errors.map((item) => item.code), shown: errors.map((item) => `${item.code}: ${item.message}`) };
      if (result.valid) {
        const { question_types, features } = packageFeatures(result.package);
        out.features = [question_types, features];
      }
      return out;
    }
    case 'judge': {
      const { package: found } = await parse(r.package);
      const candidates = [...(found.questions ?? []).map((question) => [question, []])];
      for (const lesson of lessonsOf(found)) {
        const figures = lesson.activities.flatMap((a) => (a.blocks ?? []).flatMap((b) => (b.kind === 'figure' ? [b.figure] : [])));
        for (const activity of lesson.activities) candidates.push(...activity.questions.map((question) => [question, figures]));
      }
      const [question, figures] = candidates.find(([item]) => item.id === r.question);
      const figure = figures.find((item) => item.id === question.figure);
      const rows = {};
      for (const data of figure?.datasets ?? []) {
        if (data.source) rows[data.id] = parseCsv(fs.readFileSync(path.join(found.root, data.source), 'utf8'), data.columns);
      }
      const { status, fraction, feedback, message } = evaluateResponse(question, r.response, figure ? { figure, rows } : {});
      return { status, fraction, feedback, shown: message };
    }
    case 'expression':
      try {
        return { value: evaluateExpression(r.source, { values: r.values, learner: r.learner }) };
      } catch (error) {
        if (!(error instanceof ExpressionError)) throw error;
        return { error: error.code === 'MCF_FIGURE_LIMIT_EXCEEDED' ? 'limit' : 'invalid', shown: error.message };
      }
    default: {
      const { files, report } = await downlevel(r.package);
      await writePackage(files, r.output);
      return { report };
    }
  }
}

for await (const line of readline.createInterface({ input: process.stdin })) {
  let reply;
  try {
    reply = await answer(JSON.parse(line));
  } catch (error) {
    reply = { crash: String(error).slice(0, 300) };
  }
  process.stdout.write(JSON.stringify(reply) + '\n');
}
process.stdout.write('', () => process.exit(0));
