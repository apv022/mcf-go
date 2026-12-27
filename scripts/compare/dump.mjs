// Prints one JSON line per package: what mcf-npm makes of it.
// Usage: node dump.mjs MCF_NPM_DIR PACKAGE...
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const [checkout, ...inputs] = process.argv.slice(2);
const { validatePackage } = await import(
  pathToFileURL(path.resolve(checkout, 'dist/src/package.js'))
);
for (const input of inputs) {
  const line = { input };
  try {
    const result = await validatePackage(input);
    line.valid = result.valid;
    line.codes = result.diagnostics.map((item) => item.code);
    if (result.valid) {
      const { root, sourceType, diagnostics, ...model } = result.package;
      line.model = model;
    }
  } catch (error) {
    line.crash = String(error);
  }
  console.log(JSON.stringify(line));
}
// mcf-npm's archive reader can leave handles open.
process.exit(0);
