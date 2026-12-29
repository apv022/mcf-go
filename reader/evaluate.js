// Judges responses in the page. It follows evaluate.go rule for rule, and
// scripts/reader_test.mjs runs both against testdata/evaluation.json.
"use strict";
var mcf = (() => {
  // Exact decimal arithmetic on numbers as written, as [integer, exponent].
  const decimal = (value) => {
    const [, sign, whole, part = "", power = "0"] = /^(-?)(\d+)(?:\.(\d+))?(?:e([+-]?\d+))?$/.exec(String(value));
    return [BigInt(sign + whole + part), Number(power) - part.length];
  };
  const align = (a, b) => {
    const low = Math.min(a[1], b[1]);
    return [a[0] * 10n ** BigInt(a[1] - low), b[0] * 10n ** BigInt(b[1] - low), low];
  };
  const magnitude = (a) => (a < 0n ? -a : a);
  const atMost = (a, b) => {
    const [x, y] = align(a, b);
    return x <= y;
  };

  // Section 32.3 for numbers that are defined.
  function within(value, expected, { absolute = 0, relative = 0 }) {
    if (value === expected) return true;
    const answer = decimal(expected);
    const [x, y, power] = align(decimal(value), answer);
    const difference = [magnitude(x - y), power];
    if (atMost(difference, decimal(absolute))) return true;
    const share = decimal(relative);
    return atMost(difference, [share[0] * magnitude(answer[0]), share[1] + answer[1]]);
  }
  const tolerances = (tolerance) =>
    tolerance === undefined || tolerance === null ? {} : typeof tolerance === "object" ? tolerance : { absolute: tolerance };
  const withinTolerance = (q, value) => within(value, q.answer, tolerances(q.tolerance));

  // "12.5 m/s" to { value: 12.5, unit: "m/s" }, or null. Text after the number
  // is a unit only when the question has one.
  function parseNumber(text, expectedUnit) {
    const match = /^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?/i.exec(text.trim());
    if (!match || !Number.isFinite(Number(match[0]))) return null;
    const unit = text.trim().slice(match[0].length);
    if (/^[.,\d]/.test(unit) || (unit !== "" && expectedUnit === "")) return null;
    return { value: Number(match[0]), unit: unit.trim() };
  }

  const fold = (text) => text.toUpperCase().toLowerCase();

  function normalize(q, text) {
    const rules = q.normalization ?? {};
    const form = rules.unicode ?? "NFC";
    const apply = (s) => (form === "none" ? s : s.normalize(form));
    text = apply(text);
    if (rules.trim ?? true) text = text.trim();
    if (rules.collapse_whitespace) text = text.replace(/\s+/gu, " ");
    if (!rules.case_sensitive) text = apply(fold(text));
    return text;
  }

  const splitWords = (text) => fold(text).split(/[\p{White_Space}\p{P}]+/u).filter(Boolean);

  function countText(q, text) {
    const written = text.trim() !== "";
    text = text.normalize("NFC").replace(/[\\`*_~#>[\]()|]/g, " ");
    const words = splitWords(text);
    const runs = text.split(/[.!?]/).slice(0, -1);
    const sentences = runs.filter((run) => run.trim() !== "").length;
    const contains = (phrase) =>
      phrase.length > 0 && words.some((_, i) => phrase.every((word, j) => words[i + j] === word));
    const phrases = new Map((q.keywords ?? []).map((keyword) => {
      const phrase = splitWords(keyword.normalize("NFC"));
      return [phrase.join(" "), phrase];
    }));
    const keywords = [...phrases.values()].filter(contains).length;
    const complete =
      written &&
      words.length >= (q.minimum_words ?? 0) &&
      sentences >= (q.minimum_sentences ?? 0) &&
      keywords >= (q.minimum_keywords ?? q.keywords?.length ?? 0);
    return { complete, words: words.length, sentences, keywords };
  }

  // Expressions that learners type (MCF 1.2-rc.1 sections 27 and 32.4). It reads
  // what expr/parse.go reads in learner mode and computes what expr/expr.go
  // computes. An undefined value is NaN.
  const limits = { characters: 2000, nodes: 500, parentheses: 64, terms: 10000, operations: 1e6, name: 32 };
  const roundAway = (x) => (Math.abs(x - Math.trunc(x)) >= 0.5 ? Math.trunc(x) + Math.sign(x) : Math.trunc(x));
  const modulo = (a, b) => {
    const r = a % b;
    return r !== 0 && r < 0 !== b < 0 ? r + b : r;
  };
  const one = {
    sin: Math.sin, cos: Math.cos, tan: Math.tan, asin: Math.asin, acos: Math.acos, atan: Math.atan,
    sinh: Math.sinh, cosh: Math.cosh, tanh: Math.tanh,
    sec: (x) => 1 / Math.cos(x), csc: (x) => 1 / Math.sin(x), cot: (x) => Math.cos(x) / Math.sin(x),
    exp: Math.exp, ln: Math.log, log10: Math.log10, log2: Math.log2, sqrt: Math.sqrt, cbrt: Math.cbrt,
    abs: Math.abs, sign: Math.sign, floor: Math.floor, ceil: Math.ceil, trunc: Math.trunc, round: roundAway,
  };
  const two = { atan2: Math.atan2, mod: modulo, hypot: Math.hypot, min: Math.min, max: Math.max };
  const known = (table, name) => Object.prototype.hasOwnProperty.call(table, name);
  const constants = { pi: Math.PI, e: Math.E, true: true, false: false };
  const forms = ["if", "sum", "product", "count", "cell"];
  const words = ["and", "or", "not"];
  const isFunction = (name) => known(one, name) || known(two, name) || name === "clamp";
  const isReserved = (name) => isFunction(name) || known(constants, name) || forms.includes(name) || words.includes(name);
  const finite = (x) => (Number.isFinite(x) ? x : NaN);
  const apply = (f, a, b) => (Number.isNaN(a) || Number.isNaN(b) ? NaN : finite(f(a, b)));

  // compile returns a function from the values of the names, in their order, to
  // a number. It throws an Error whose message is for the learner.
  function compile(source, names) {
    const fail = (message) => { throw new Error(message); };
    if ([...source].length > limits.characters) fail(`The expression has more than ${limits.characters} characters.`);
    source = source.replace(/\u2212/g, "-").replace(/[\u00d7\u00b7\u22c5]/g, "*").replace(/\u00f7/g, "/").replace(/\u03c0/g, " pi ");
    const pattern = /[ \t\r\n]*(?:((?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?)|([A-Za-z][A-Za-z0-9_]*)|(<=|>=|==|!=|[-+*\/^(),<>])|$)/y;
    let token, nodes = 0, open = 0, left = 0;
    const stack = [];
    const next = () => {
      const start = pattern.lastIndex;
      const match = pattern.exec(source);
      if (!match) {
        const character = [...source.slice(start).trimStart()][0];
        fail({ "=": 'Compare with "==".', "\\": "TeX is not understood here. Write sqrt(x), x/2 or x^2.", "|": "Write abs(x) for an absolute value." }[character] ??
          `The character "${character}" is not part of the language.`);
      }
      const [, number, name, sign] = match;
      token = { number, name, sign, text: number ?? name ?? sign };
      if (name?.length > limits.name) fail(`A name has at most ${limits.name} characters.`);
      if (number !== undefined && !Number.isFinite(Number(number))) fail(`The number ${number} is too large.`);
    };
    const described = () => (token.text === undefined ? "the end" : `"${token.text}"`);
    const expect = (sign) => (token.sign === sign ? next() : fail(`Expected "${sign}", found ${described()}.`));
    // A node is [type, function]. Each evaluation of one costs an operation.
    const node = (type, run) => {
      if (++nodes > limits.nodes) fail(`The expression has more than ${limits.nodes} parts.`);
      return [type, () => (--left < 0 ? NaN : run())];
    };
    const want = ([type, run], wanted) => (type === wanted ? run : fail(`A ${wanted} is needed here, not a ${type}.`));
    const binary = (type, operands, a, read, run) => {
      const first = want(a, operands);
      next();
      const second = want(read(), operands);
      return node(type, () => run(first, second));
    };
    const relations = {
      "<": (a, b) => a < b, "<=": (a, b) => a <= b, ">": (a, b) => a > b, ">=": (a, b) => a >= b,
      "==": (a, b) => a === b, "!=": (a, b) => a < b || a > b,
    };
    const expression = () => {
      let n = conjunction();
      while (token.name === "or") n = binary("boolean", "boolean", n, conjunction, (a, b) => a() === true || b());
      return n;
    };
    const conjunction = () => {
      let n = negation();
      while (token.name === "and") n = binary("boolean", "boolean", n, negation, (a, b) => a() === true && b());
      return n;
    };
    const negation = () => {
      if (token.name !== "not") return comparison();
      next();
      const operand = want(negation(), "boolean");
      return node("boolean", () => !operand());
    };
    const comparison = () => {
      const n = additive();
      const relation = known(relations, token.sign) ? relations[token.sign] : null;
      return relation ? binary("boolean", "number", n, additive, (a, b) => relation(a(), b())) : n;
    };
    const additive = () => {
      let n = term();
      for (;;) {
        if (token.sign === "+") n = binary("number", "number", n, term, (a, b) => finite(a() + b()));
        else if (token.sign === "-") n = binary("number", "number", n, term, (a, b) => finite(a() - b()));
        else return n;
      }
    };
    const term = () => {
      let n = signed(power);
      for (;;) {
        if (token.sign === "*") n = binary("number", "number", n, () => signed(power), (a, b) => finite(a() * b()));
        else if (token.sign === "/") n = binary("number", "number", n, () => signed(power), (a, b) => finite(a() / b()));
        else if (token.sign === "(" || (token.name !== undefined && !words.includes(token.name))) {
          const a = want(n, "number"), b = want(power(), "number");
          n = node("number", () => finite(a() * b()));
        } else return n;
      }
    };
    const signed = (operand) => {
      if (token.sign !== "+" && token.sign !== "-") return operand();
      const negative = token.sign === "-";
      next();
      const value = want(signed(operand), "number");
      return node("number", () => (negative ? -value() : value()));
    };
    const power = () => {
      const n = primary();
      return token.sign === "^" ? binary("number", "number", n, () => signed(power), (a, b) => apply(Math.pow, a(), b())) : n;
    };
    const parenthesis = () => {
      if (++open > limits.parentheses) fail(`More than ${limits.parentheses} parentheses are open.`);
      expect("(");
    };
    const close = () => {
      expect(")");
      open--;
    };
    const primary = () => {
      if (token.number !== undefined) {
        const value = Number(token.number);
        next();
        return node("number", () => value);
      }
      if (token.sign === "(") {
        parenthesis();
        const n = expression();
        close();
        return n;
      }
      return token.name === undefined ? fail(`Expected a value, found ${described()}.`) : named();
    };
    const find = (name) => {
      const local = stack.findLast((entry) => entry.name === name);
      if (local) return () => local.value;
      const index = names.indexOf(name);
      return index < 0 ? null : () => values[index];
    };
    let values = [];
    const named = () => {
      const name = token.name;
      next();
      const read = find(name);
      if (read) return node("number", read);
      if (known(constants, name)) return node(typeof constants[name], () => constants[name]);
      if (token.sign === "(" && (isFunction(name) || forms.includes(name))) return call(name);
      if (isFunction(name)) fail(`The function ${name} needs its arguments in parentheses.`);
      if (isReserved(name)) fail(`The word "${name}" cannot stand here.`);
      if (name === "log") fail("log is not defined, because its base differs between fields. Write ln or log10.");
      return fail(`The name "${name}" does not exist here.` + (name.length > 1 ? " Write a product as x*y or x y." : ""));
    };
    const call = (name) => {
      parenthesis();
      if (name === "if") {
        const condition = want(expression(), "boolean");
        expect(",");
        const [type, yes] = expression();
        expect(",");
        const no = want(expression(), type);
        close();
        return node(type, () => (condition() === true ? yes() : no()));
      }
      if (name === "count" || name === "cell") fail(`There is no dataset here, so ${name} cannot be used.`);
      if (name === "sum" || name === "product") {
        const index = token.name;
        if (index === undefined || isReserved(index)) fail(`${described()} cannot be used as an index.`);
        next();
        expect(",");
        const from = want(expression(), "number");
        expect(",");
        const to = want(expression(), "number");
        expect(",");
        const entry = { name: index, value: 0 };
        stack.push(entry);
        const body = want(expression(), "number");
        stack.pop();
        close();
        return node("number", () => {
          const first = from(), last = to();
          if (![first, last].every((v) => Number.isInteger(v) && Math.abs(v) <= 2 ** 53)) return NaN;
          if (last - first >= limits.terms) return NaN;
          let total = name === "sum" ? 0 : 1;
          const terms = last - first + 1; // at 2^53 a number plus 1 may be itself
          for (let i = 0; i < terms && !Number.isNaN(total); i++) {
            entry.value = first + i;
            total = finite(name === "sum" ? total + body() : total * body());
          }
          return total;
        });
      }
      const list = [want(expression(), "number")];
      while (token.sign === ",") {
        next();
        list.push(want(expression(), "number"));
      }
      close();
      const count = name === "clamp" ? 3 : known(one, name) ? 1 : 2;
      if (name === "min" || name === "max" ? list.length < 2 : list.length !== count) fail(`${name} takes ${count} argument${count === 1 ? "" : "s"}.`);
      if (known(one, name)) return node("number", () => finite(one[name](list[0]())));
      if (name === "clamp") return node("number", () => {
        const [x, low, high] = list.map((read) => read());
        return apply(Math.min, apply(Math.max, x, low), high);
      });
      return node("number", () => list.map((read) => read()).reduce((a, b) => apply(two[name], a, b)));
    };
    next();
    if (token.text === undefined) fail("The expression is empty.");
    const root = expression();
    if (token.text !== undefined) {
      if (token.sign === ")") fail("A closing parenthesis has no opening one.");
      if (token.sign === ",") fail('Write a decimal point as ".".');
      if (known(relations, token.sign)) fail('Comparisons cannot be chained. Join two with "and".');
      fail(`An operator is missing before ${described()}.`);
    }
    const run = want(root, "number");
    return (given) => {
      values = given;
      left = limits.operations;
      const value = run();
      return left < 0 ? NaN : value;
    };
  }

  // Section 32.3 with the default for computed answers.
  const close = (r, a, tolerance) =>
    Number.isFinite(r) && Number.isFinite(a) &&
    within(r, a, tolerance === undefined || tolerance === null ? { absolute: 1e-9, relative: 1e-6 } : tolerances(tolerance));

  // The compiler lists the points at which the answer is defined, and its values.
  function sameExpression(q, response, answer, tolerance) {
    let shift = 0, first = q.equivalence === "constant";
    return answer.length > 0 && answer.every((a, i) => {
      const r = response[i];
      if (a === null) return true;
      if (Number.isNaN(r)) return false;
      if (first) {
        shift = r - a;
        first = false;
      }
      return close(r - shift, a, tolerance);
    });
  }

  const blank = (value) => value === null || value === undefined || (typeof value === "string" && value.trim() === "");

  // Returns { complete, correct, earned, selected }. correct is null when it
  // does not apply; selected names the parts whose feedback may be shown,
  // as "option/ID", "premise/ID", "response/ID", "item/ID", "case/INDEX" or
  // "check/INDEX". An invalid response has a problem in place of a judgement.
  // satisfied tells whether a check of a manipulative question is met.
  function evaluate(q, response, satisfied) {
    const none = { complete: false, correct: null, earned: 0, selected: [] };
    const all = (correct) => ({ correct, earned: correct ? q.points : 0 });
    const parts = (right, total) =>
      q.scoring === "partial" && right < total
        ? { correct: false, earned: (right / total) * q.points }
        : all(right === total);
    if (q.type === "essay" || q.type === "open_response") {
      const counts = countText(q, response ?? "");
      const earned = q.evaluation === "completion" ? (counts.complete ? q.points : 0) : null;
      return { ...none, ...counts, earned };
    }
    // The first feedback case that would accept the response.
    const typical = (result, accepts) => {
      const at = result.correct ? -1 : (q.cases ?? []).findIndex((item) => accepts(item, item.tolerance ?? q.tolerance));
      return { ...result, selected: at < 0 ? [] : ["case/" + at] };
    };
    if (q.type === "code" || q.type === "observation") {
      const text = String(response ?? "");
      const rows = Array.isArray(response) ? response : [];
      const filled = (row) => q.columns.every(({ id, type }) => (type === "text" ? !blank(row[id]) : Number.isFinite(row[id])));
      const complete = q.type === "code"
        ? !blank(text) && (q.evaluation === "manual" || text.trimEnd() !== (q.starter ?? "").trimEnd())
        : rows.filter(filled).length >= Math.max(1, q.minimum_rows ?? 1);
      return { ...none, complete, earned: q.evaluation === "completion" ? (complete ? q.points : 0) : null };
    }
    if (response === null || response === undefined || response === "") return none;
    switch (q.type) {
      case "multiple_choice": {
        const option = q.options.find((item) => item.id === response);
        const result = all(response === q.answer);
        if (option.weight !== undefined) result.earned = option.weight * q.points;
        return { complete: true, ...result, selected: ["option/" + response] };
      }
      case "multiple_select": {
        if (response.length === 0) return none;
        const right = response.filter((id) => q.answer.includes(id)).length;
        const wrong = response.length - right;
        const others = q.options.length - q.answer.length;
        let result = all(wrong === 0 && right === q.answer.length);
        if (q.scoring === "partial" && !result.correct) {
          const share = right / q.answer.length - (others > 0 ? wrong / others : 0);
          result = { correct: false, earned: Math.max(0, share) * q.points };
        }
        return { complete: true, ...result, selected: response.map((id) => "option/" + id) };
      }
      case "true_false":
        return { complete: true, ...all(String(response) === String(q.answer)), selected: [] };
      case "numeric": {
        const unit = (q.unit ?? "").trim();
        const parsed = parseNumber(String(response), unit);
        if (!parsed) return none;
        const unitFits = parsed.unit === "" || parsed.unit === unit;
        const result = { complete: true, ...all(unitFits && withinTolerance(q, parsed.value)), selected: [] };
        return unitFits ? typical(result, ({ answer }, tolerance) => withinTolerance({ answer, tolerance }, parsed.value)) : result;
      }
      case "short_answer": {
        if (response.trim() === "") return none;
        const accepted = q.answers ?? [q.answer];
        const given = normalize(q, response);
        return typical({ complete: true, ...all(accepted.some((text) => normalize(q, text) === given)) }, ({ answer }) => normalize(q, answer) === given);
      }
      case "matching": {
        const matched = Object.entries(response).filter(([, chosen]) => chosen !== "");
        const chosen = matched.map(([, id]) => id);
        if (matched.length === 0) return none;
        if (!q.reuse_responses && new Set(chosen).size < chosen.length) return { ...none, correct: false };
        const total = Object.keys(q.answer).length;
        const right = matched.filter(([premise, id]) => q.answer[premise] === id).length;
        return {
          complete: matched.length === total,
          ...parts(right, total),
          selected: matched.flatMap(([premise, id]) => ["premise/" + premise, "response/" + id]),
        };
      }
      case "ordering": {
        const right = response.filter((id, i) => q.answer[i] === id).length;
        return { complete: response.length === q.answer.length, ...parts(right, q.answer.length), selected: response.map((id) => "item/" + id) };
      }
      case "expression": {
        if (blank(response)) return none;
        const names = (q.variables ?? []).map((variable) => variable.id);
        if (q.equivalence === "constant" && !names.includes("C")) names.push("C");
        let run;
        try {
          run = compile(response, names);
        } catch (error) {
          return { ...none, problem: error.message };
        }
        const values = q.points_at.map((at) => run([...at, 0]));
        return typical({ complete: true, ...all(sameExpression(q, values, q.answer, q.tolerance)) },
          ({ answer }, tolerance) => sameExpression(q, values, answer, tolerance));
      }
      case "matrix": {
        const entries = response.flat();
        if (entries.every(blank)) return none;
        const values = [];
        for (const entry of entries) {
          try {
            values.push(blank(entry) ? NaN : typeof entry === "number" ? entry : compile(entry, [])([]));
          } catch (error) {
            return { ...none, problem: `Row ${Math.floor(values.length / q.answer[0].length) + 1}, column ${(values.length % q.answer[0].length) + 1}: ${error.message}` };
          }
        }
        const matching = (answer, tolerance) => answer.flat().filter((a, i) => close(values[i], a, tolerance)).length;
        const right = matching(q.answer, q.tolerance);
        return typical({ complete: !entries.some(blank), ...parts(right, values.length) },
          ({ answer }, tolerance) => matching(answer, tolerance) === values.length);
      }
      case "manipulative": {
        const met = q.checks.map(satisfied);
        const selected = met.flatMap((ok, i) => (ok ? [] : ["check/" + i]));
        if (selected.length === 0) return { complete: true, ...all(true), selected };
        const weigh = (list) => list.reduce((sum, check) => sum + (check.weight ?? 1), 0);
        const share = q.scoring === "partial" ? weigh(q.checks.filter((_, i) => met[i])) / weigh(q.checks) : 0;
        return { complete: true, correct: false, earned: share * q.points, selected };
      }
    }
    return none;
  }
  return { evaluate, compile };
})();
