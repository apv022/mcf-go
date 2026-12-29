// The offline reader: math, navigation inside a one-file export, checking of
// automatic questions, and saving responses in this browser. Without it every
// lesson, hint and answer is still readable.
"use strict";
(() => {
  const all = (selector, root = document) => [...root.querySelectorAll(selector)];
  const store = {
    key: "mcf:" + document.body.dataset.package,
    read(name) {
      try { return JSON.parse(localStorage.getItem(this.key + ":" + name)); } catch { return null; }
    },
    write(name, value) {
      try { localStorage.setItem(this.key + ":" + name, JSON.stringify(value)); } catch { /* storage is off or full */ }
    },
  };
  document.documentElement.classList.add("scripted");

  // Math is rendered when its lesson is first shown, because KaTeX is slow on a
  // whole course.
  function renderMath(root) {
    if (typeof katex === "undefined") return;
    for (const span of all(".math:not(.done)", root)) {
      const tex = span.textContent;
      span.classList.add("done");
      katex.render(tex, span, {
        displayMode: span.classList.contains("display"),
        throwOnError: false, trust: false, maxExpand: 1000, maxSize: 50,
      });
    }
  }

  const menu = document.querySelector(".menu");
  const narrow = matchMedia("(max-width: 48rem)");
  menu.open = !narrow.matches;
  narrow.addEventListener("change", () => (menu.open = !narrow.matches));

  // Navigation of a one-file export: one section at a time, chosen by the hash.
  const sections = all("[data-section]");
  // Figures become interactive when their section is first shown. The static
  // form stays if that fails, and in print.
  const mounted = new Map();
  function mountFigures(root) {
    if (typeof MCFFigures === "undefined") return;
    for (const element of all(".mcf-figure:not(.tried)", root)) {
      element.classList.add("tried");
      if (!element.dataset.context) continue;
      const { rich, assets, datasets } = JSON.parse(element.dataset.context);
      try {
        const handle = MCFFigures.mountFigure(element, JSON.parse(element.dataset.figure), {
          renderRich(target, source, inline) {
            if (rich[source] === undefined) target.textContent = source;
            else target.innerHTML = rich[source];
            if (inline && target.children.length === 1 && target.firstElementChild.tagName === "P") {
              target.replaceChildren(...target.firstElementChild.childNodes);
            }
            renderMath(target);
          },
          resolveAsset: (target) => assets[target] || null,
          datasets,
        });
        if (handle.interactive === false) continue;
        mounted.set(element.id, handle);
        element.dispatchEvent(new Event("mounted"));
      } catch (error) {
        console.error(`Figure ${element.id} stays static:`, error);
      }
    }
  }

  function show() {
    const target = document.getElementById(decodeURIComponent(location.hash.slice(1)));
    const current = target?.closest("[data-section]") ?? sections[0];
    for (const section of sections) section.hidden = section !== current;
    renderMath(current);
    mountFigures(current);
    if (narrow.matches) menu.open = false;
    for (const link of all("nav a")) {
      if (link.hash === "#" + current.id) link.setAttribute("aria-current", "page");
      else if (document.body.dataset.form === "single") link.removeAttribute("aria-current");
    }
    if (target && target !== current) target.scrollIntoView();
    else if (location.hash) scrollTo(0, 0);
  }
  if (sections.length > 1) addEventListener("hashchange", show);

  addEventListener("beforeprint", () => {
    for (const section of sections) section.hidden = false;
    renderMath(document);
  });
  addEventListener("afterprint", show);

  const theme = document.getElementById("theme");
  const applyTheme = (value) => {
    document.documentElement.dataset.theme = value;
    theme.value = value;
  };
  applyTheme(store.read("theme") ?? "auto");
  theme.addEventListener("change", () => {
    applyTheme(theme.value);
    store.write("theme", theme.value);
  });

  function readResponse(element, q) {
    switch (q.type) {
      case "multiple_choice":
      case "true_false":
        return element.querySelector("input:checked")?.value ?? null;
      case "multiple_select":
        return all("input:checked", element).map((input) => input.value);
      case "matching":
        return Object.fromEntries(all("select", element).map((select) => [select.dataset.premise, select.value]));
      case "ordering":
        return all("[data-item]", element).map((item) => item.dataset.item);
      case "matrix":
        return all("tbody tr", element).map((row) => all("input", row).map((input) => input.value.trim() || null));
      case "observation":
        return all("tbody tr", element).map((row) => Object.fromEntries(all("input", row).map((input, i) => {
          const text = input.value.trim(), column = q.columns[i];
          return [column.id, text === "" ? null : column.type === "text" ? text : Number(text.replace("\u2212", "-"))];
        })));
      case "manipulative":
        return mounted.get(figureOf(element))?.getParameters() ?? null;
    }
    return element.querySelector(".response").value;
  }

  const figureOf = (element) => element.querySelector(".facts a")?.hash.slice(1);

  function addRow(element, q, values = {}) {
    const row = document.createElement("tr");
    q.columns.forEach((column, i) => {
      const input = document.createElement("input");
      input.type = "text";
      if (column.type !== "text") input.inputMode = "decimal";
      input.setAttribute("aria-label", all("th", element)[i].textContent);
      input.value = values[column.id] ?? "";
      row.insertCell().append(input);
    });
    element.querySelector(".record tbody").append(row);
    return row;
  }

  function writeResponse(element, q, value) {
    if (value === null || value === undefined) return;
    if (["multiple_choice", "true_false", "multiple_select"].includes(q.type)) {
      for (const input of all("input", element)) input.checked = [].concat(value).includes(input.value);
    } else if (q.type === "matching") {
      for (const select of all("select", element)) select.value = value[select.dataset.premise] ?? "";
    } else if (q.type === "ordering") {
      const list = element.querySelector(".ordering");
      for (const id of value) {
        const item = all("[data-item]", list).find((entry) => entry.dataset.item === id);
        if (item) list.append(item);
      }
    } else if (q.type === "matrix") {
      all("input", element).forEach((input, i) => (input.value = value.flat()[i] ?? ""));
    } else if (q.type === "observation") {
      for (const row of value) addRow(element, q, row);
    } else if (q.type === "manipulative") {
      const handle = mounted.get(figureOf(element));
      if (handle) handle.setParameters(value);
    } else {
      element.querySelector(".response").value = value;
    }
  }

  const number = (value) => String(Math.round(value * 100) / 100);
  const plural = (count, word) => `${count} ${word}${count === 1 ? "" : "s"}`;

  function describe(q, result) {
    if (q.type === "essay" || q.type === "open_response") {
      const counts = `${plural(result.words, "word")}, ${plural(result.sentences, "sentence")}` +
        (q.keywords ? `, ${plural(result.keywords, "listed keyword")}` : "");
      if (q.evaluation === "completion") return `${result.complete ? "Complete" : "Not complete yet"}: ${counts}.`;
      return `Saved: ${counts}. ` + (q.evaluation === "manual" ? "A person has to evaluate this answer." : "This answer is not graded.");
    }
    if (result.problem) return `This cannot be read. ${result.problem}`;
    if (q.type === "observation") return result.complete ? "Complete." : `Not complete yet: fill ${plural(q.minimum_rows ?? 1, "row")} with a value in every column.`;
    if (q.type === "code") {
      if (q.evaluation === "completion") return result.complete ? "Complete. The code was not run." : "Not complete yet.";
      return result.complete ? "Saved. A person has to evaluate this answer." : "Write some code first.";
    }
    if (result.correct === null) return q.type === "numeric" ? "Enter a number first." : "Answer first.";
    const points = `${number(result.earned)} of ${plural(q.points, "point")}`;
    if (result.correct) return `Correct, ${points}.`;
    return result.earned > 0 ? `Partly correct, ${points}.` : result.complete ? "Not correct." : "Not complete yet.";
  }

  function setUpQuestion(element) {
    const q = JSON.parse(element.querySelector(".definition").textContent);
    const name = "answer:" + element.id;
    const output = element.querySelector(".result");
    const solution = element.querySelector(".solution");
    if (!output) return { element, q, available: () => false }; // needs a figure that this page cannot start
    const saved = store.read(name);
    writeResponse(element, q, saved?.response);
    const save = (checked) => store.write(name, { response: readResponse(element, q), checked });
    const reset = () => {
      output.textContent = "";
      element.classList.remove("right", "wrong");
      for (const feedback of all("[data-feedback]", element)) feedback.hidden = true;
      if (solution) solution.hidden = true;
    };
    const met = ({ expression }) => mounted.get(figureOf(element)).evaluate(String(expression), "end") === true;
    const check = () => {
      const result = mcf.evaluate(q, readResponse(element, q), met);
      reset();
      output.textContent = describe(q, result);
      if (result.correct !== null) element.classList.add(result.correct ? "right" : "wrong");
      for (const feedback of all("[data-feedback]", element)) {
        feedback.hidden = !result.selected.includes(feedback.dataset.feedback);
      }
      if (solution) solution.hidden = result.correct === null && !result.complete;
      save(true);
      return result;
    };
    if (q.type === "observation") {
      while (all("tbody tr", element).length < Math.min(q.minimum_rows ?? 1, 50) && element.querySelector(".add-row")) addRow(element, q);
      element.querySelector(".add-row")?.addEventListener("click", () => addRow(element, q).querySelector("input").focus());
      element.querySelector(".record-row")?.addEventListener("click", () => {
        const handle = mounted.get(figureOf(element));
        if (!handle) return;
        const values = {};
        for (const { id, expression } of q.columns) if (expression !== undefined) values[id] = handle.evaluate(String(expression), "cursor");
        const empty = all("tbody tr", element).find((row) => all("input", row).every((input) => input.value === ""));
        const row = empty ?? addRow(element, q);
        all("input", row).forEach((input, i) => (input.value = values[q.columns[i].id] ?? ""));
        reset();
        save(false);
      });
    }
    // A question that needs its figure can be checked once that has started.
    const note = element.querySelector(".needs-figure");
    if (note) {
      const controls = [element.querySelector(".actions"), ...all(".add-row, .record-row", element)].filter(Boolean);
      for (const control of controls) control.hidden = true;
      document.getElementById(figureOf(element))?.addEventListener("mounted", () => {
        note.hidden = true;
        for (const control of controls) control.hidden = false;
        if (q.type === "manipulative") {
          if (saved) writeResponse(element, q, saved.response);
          mounted.get(figureOf(element)).onChange(() => {
            if (output.textContent !== "") reset();
            save(false);
          });
          if (saved?.checked) check();
        }
      });
    }
    reset();
    element.addEventListener("input", () => {
      reset();
      save(false);
    });
    for (const button of all("[data-move]", element)) {
      button.addEventListener("click", () => {
        const item = button.closest("[data-item]");
        if (button.dataset.move === "up") item.previousElementSibling?.before(item);
        else item.nextElementSibling?.after(item);
        button.focus();
        reset();
        save(false);
      });
    }
    element.querySelector(".check")?.addEventListener("click", check);
    const available = () => note === null || note.hidden;
    return { element, q, check, available, checked: saved?.checked };
  }

  // A pool or random order is drawn once and kept, so a reload changes nothing.
  function deliver(activity, questions) {
    const size = Number(activity.dataset.pool) || questions.length;
    const random = activity.dataset.randomize === "true";
    if (size >= questions.length && !random) return questions;
    const name = "order:" + activity.id;
    let order = store.read(name);
    const ids = questions.map((question) => question.element.id);
    if (!Array.isArray(order) || order.length !== Math.min(size, ids.length) || !order.every((id) => ids.includes(id))) {
      const shuffled = [...ids];
      for (let i = shuffled.length - 1; i > 0; i--) {
        const j = Math.floor(Math.random() * (i + 1));
        [shuffled[i], shuffled[j]] = [shuffled[j], shuffled[i]];
      }
      order = shuffled.slice(0, size);
      if (!random) order.sort((a, b) => ids.indexOf(a) - ids.indexOf(b));
      store.write(name, order);
    }
    const slots = questions.map((question) => {
      const slot = document.createElement("div");
      question.element.replaceWith(slot);
      return slot;
    });
    const chosen = order.map((id) => questions[ids.indexOf(id)]);
    slots.forEach((slot, i) => (chosen[i] ? slot.replaceWith(chosen[i].element) : slot.remove()));
    return chosen;
  }

  for (const activity of all(".activity")) {
    const inSteps = (element) => element.closest(".steps") !== null;
    for (const { check, checked } of all(".question", activity).filter(inSteps).map(setUpQuestion)) if (checked) check();
    const questions = deliver(activity, all(".question", activity).filter((element) => !inSteps(element)).map(setUpQuestion));
    const submit = activity.querySelector(".submit");
    if (!submit) {
      for (const question of questions) if (question.checked) question.check();
      continue;
    }
    const output = activity.querySelector(".score");
    const score = () => {
      let earned = 0, available = 0, pending = false;
      for (const { q, check, available: works } of questions) {
        if (!works()) {
          pending = true;
          available += q.points;
          continue;
        }
        const result = check();
        if (q.evaluation === "ungraded" || q.evaluation === "completion") continue;
        available += q.points;
        if (result.earned === null) pending ||= q.points > 0;
        else earned += result.earned;
      }
      if (available === 0) {
        output.textContent = "Submitted. This activity has no score.";
        return;
      }
      const share = earned / available;
      let text = `${number(earned)} of ${plural(available, "point")} (${number(share * 100)}%).`;
      if (pending) text += " Provisional: some answers have to be evaluated by a person.";
      else if (activity.dataset.passing) text += share >= Number(activity.dataset.passing) ? " Passed." : " Not passed yet.";
      output.textContent = text;
    };
    submit.addEventListener("click", score);
    activity.addEventListener("input", () => (output.textContent = ""));
    if (questions.length > 0 && questions.every((question) => question.checked)) score();
  }

  // A worked example opens one step at a time, and stays as far open as it was.
  for (const example of all(".steps")) {
    const steps = all(".step", example), name = "steps:" + example.id;
    const [next, everything] = [".next-step", ".all-steps"].map((selector) => example.querySelector(selector));
    let open = Math.min(Number(store.read(name)) || 0, steps.length);
    const update = () => {
      steps.forEach((step, i) => (step.hidden = i >= open));
      const conclusion = example.querySelector(".conclusion");
      if (conclusion) conclusion.hidden = open < steps.length;
      next.textContent = open === 0 ? "Show the first step" : "Next step";
      next.hidden = everything.hidden = open === steps.length;
    };
    const reveal = (count) => {
      const first = steps[open];
      open = count;
      store.write(name, open);
      update();
      renderMath(example);
      first?.focus();
    };
    next.addEventListener("click", () => reveal(open + 1));
    everything.addEventListener("click", () => reveal(steps.length));
    addEventListener("beforeprint", () => {
      for (const part of all(".step, .conclusion", example)) part.hidden = false;
      for (const solution of all(".solution, .hint", example)) { solution.hidden = false; solution.open = true; }
    });
    addEventListener("afterprint", update);
    update();
  }
  document.addEventListener("click", (event) => {
    const link = event.target.closest?.(".show-figure");
    const handle = link && mounted.get(link.hash.slice(1));
    if (handle) handle.setParameters(JSON.parse(link.dataset.set));
  });
  show();
})();
