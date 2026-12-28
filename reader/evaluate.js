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

  function withinTolerance(q, value) {
    const answer = decimal(q.answer);
    const [x, y, power] = align(decimal(value), answer);
    const difference = [magnitude(x - y), power];
    const tolerance = typeof q.tolerance === "object" ? q.tolerance : { absolute: q.tolerance };
    if (atMost(difference, decimal(tolerance.absolute ?? 0))) return true;
    const relative = decimal(tolerance.relative ?? 0);
    return atMost(difference, [relative[0] * magnitude(answer[0]), relative[1] + answer[1]]);
  }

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

  // Returns { complete, correct, earned, selected }. correct is null when it
  // does not apply; selected names the parts whose feedback may be shown,
  // as "option/ID", "premise/ID", "response/ID" or "item/ID".
  function evaluate(q, response) {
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
        return { complete: true, ...all(unitFits && withinTolerance(q, parsed.value)), selected: [] };
      }
      case "short_answer": {
        if (response.trim() === "") return none;
        const accepted = q.answers ?? [q.answer];
        const given = normalize(q, response);
        return { complete: true, ...all(accepted.some((text) => normalize(q, text) === given)), selected: [] };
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
    }
    return none;
  }
  return { evaluate };
})();
