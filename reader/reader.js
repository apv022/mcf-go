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
  function show() {
    const target = document.getElementById(decodeURIComponent(location.hash.slice(1)));
    const current = target?.closest("[data-section]") ?? sections[0];
    for (const section of sections) section.hidden = section !== current;
    renderMath(current);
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
    }
    return element.querySelector(".response").value;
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
    const saved = store.read(name);
    writeResponse(element, q, saved?.response);
    const save = (checked) => store.write(name, { response: readResponse(element, q), checked });
    const reset = () => {
      output.textContent = "";
      element.classList.remove("right", "wrong");
      for (const feedback of all("[data-feedback]", element)) feedback.hidden = true;
      if (solution) solution.hidden = true;
    };
    const check = () => {
      const result = mcf.evaluate(q, readResponse(element, q));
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
    return { element, q, check, checked: saved?.checked };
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
    const questions = deliver(activity, all(".question", activity).map(setUpQuestion));
    const submit = activity.querySelector(".submit");
    if (!submit) {
      for (const question of questions) if (question.checked) question.check();
      continue;
    }
    const output = activity.querySelector(".score");
    const score = () => {
      let earned = 0, available = 0, pending = false;
      for (const { q, check } of questions) {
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
  show();
})();
