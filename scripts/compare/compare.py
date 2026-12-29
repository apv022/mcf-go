#!/usr/bin/env python3
"""Run mcf-go, mcf-npm and mcf-python on the same packages and answers and list
where they disagree. Development only: it needs Node, a built mcf-npm checkout,
and a Python with the dependencies of mcf-python.

  compare.py --npm DIR --python DIR --spec DIR [--mutations N] [--seed S] [--show N] PATH...

DIR is a checkout of mcf-npm, mcf-python or mcf-spec, whose reference checker is
the fourth opinion.

A PATH is a package, a folder that is searched for packages, or a folder of
testdata cases (*.txt). With --mutations, N damaged copies of the small packages
among them are compared too. Every automatic question of a valid package is
answered in several ways and the results are compared.

Disagreements are grouped by what each implementation says. Each group that
docs/COMPARISON.md explains has an entry in explained.json; the exit status is 1
when a group is not explained there or when mcf-go crashes.
"""

import argparse
import collections
import concurrent.futures
import json
import os
import random
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent


def find_packages(names, temporary):
    for name in names:
        path = Path(name)
        cases = sorted(path.glob("*.txt")) if path.is_dir() else []
        if path.is_file() or (path / "manifest.yaml").exists():
            yield path
        elif cases:
            for case in cases:
                yield unpack_case(case, temporary / "cases" / case.stem)
        else:
            found = {item.parent for item in path.rglob("manifest.yaml")} | set(path.rglob("*.mcf.zip"))
            yield from sorted(found)


CASE_MANIFEST = b"mcf: '1.1'\nkind: lesson\nid: p\ntitle: P\nlanguage: en\nentry: lesson.mcf\n"


def unpack_case(case, target):
    target.mkdir(parents=True)
    current = None
    for line in case.read_bytes().splitlines(keepends=True):
        if line.startswith(b"-- ") and line.endswith(b" --\n"):
            current = target / line[3:-4].decode()
            current.parent.mkdir(parents=True, exist_ok=True)
            current.write_bytes(b"")
        elif current is not None:
            with current.open("ab") as out:
                out.write(line)
    if not (target / "manifest.yaml").exists():
        (target / "manifest.yaml").write_bytes(CASE_MANIFEST)
    return target


VALUES = [
    "", "null", "true", "yes", "0", "-1", "1.5", "1e3", "0x10", "010", "1_000", ".inf", "[]", "{}", "[a]", "[a, a]", "{a: b}",
    "'Not Valid'", "''", "' '", "../x", "a/../b", "./x", "/x", "C:/x", 'a\\b', "en_US", "EN-us", "x-", "P1D", "PT", "PT1H30M", "&a b", "*a", "!!str 1",
    "https://example.org/x", "http://example.org", "javascript:x", "2026-01-05", "'x\u2028y'", '"\\0"', "|-\n  text", "é", "notes", "assessment", "essay",
    "manual", "completion", "ungraded", "partial", "1", "2", "100", "a", "b", "~", "missing", "asset:none",
]
LINES = [
    "unknown_field: 1", "evaluation: manual", "evaluation: ungraded", "rubric: none", "weight: 0.5", "tolerance: -1", "tolerance: {relative: 0.1}",
    "scoring: partial", "extensions: {org.example.x: {required: true, data: 1}}", "extensions: {org.example.x: {required: false, data: null}}",
    "extensions: {bad: {required: false, data: 1}}", "points: -1", "points: 0", "required: 'yes'", "learning_outcomes: [none]", "learning_outcomes: []",
    "keywords: [a, b]", "minimum_words: 0", "minimum_words: 3", "minimum_keywords: 9", "passing_score: 2", "question_pool_size: 99", "randomize: 1",
    ":::mcf-activity", ":::", ":::mcf-end", ":::mcf-end ", "---", "```", "~~~", "    ```mcf-question", "```mcf-question", "```mcf-question extra", "<!-- a -->",
    "<!-- open", "![x](missing.png)", "[x](missing.pdf)", "[x](../../../../x)", "[x](https://example.org)", "[x](javascript:alert(1))", "![x](asset:none)",
    "@[video](youtube:abc)", "@[video](vimeo:abc)", "<script>x</script>", "$x$", "$$", "\\", "\t", "text", "", "a: b", "- a", "feedback: null", "unit: ' m '",
    "answers: [a]", "normalization: {unicode: XYZ}", "reuse_responses: true", "kind: module", "cover: none.png", "version: 1.0", "mcf: 1.1", "description: ''",
]


def mutate(source, target, rng):
    """Copy a package and damage one to three things in it."""
    shutil.copytree(source, target)
    files = [item for item in sorted(target.rglob("*")) if item.suffix in {".yaml", ".mcf"} and item.is_file()]
    for _ in range(rng.choice([1, 1, 1, 2, 3])):
        file = rng.choice(files)
        if not file.exists():
            continue
        action = rng.randrange(20)
        if action == 0:
            others = [item for item in sorted(target.rglob("*")) if item.is_file()]
            rng.choice(others).unlink()
            continue
        if action == 1:
            file.rename(file.with_name(file.name.upper()))
            continue
        lines = file.read_text().split("\n")
        at = rng.randrange(len(lines))
        indent = re.match(r"[\s-]*", lines[at])[0].replace("-", " ")
        if action < 5:
            del lines[at]
        elif action < 7:
            lines.insert(at, lines[at])
        elif action < 9:
            lines.insert(at, indent + rng.choice(LINES))
        elif action < 11:
            lines.insert(at, rng.choice(LINES))
        elif action < 16:
            fields = [i for i, line in enumerate(lines) if re.match(r"[\s-]*[a-z_]+:( |$)", line)]
            if fields:
                at = rng.choice(fields)
                lines[at] = re.match(r"[\s-]*[a-z_]+:", lines[at])[0] + " " + rng.choice(VALUES)
        elif action < 17:
            lines[at] = lines[at].replace(":", rng.choice(["", "::", " :", "-:"]), 1)
        elif action < 18:
            lines[at] = " " * rng.randrange(1, 4) + lines[at]
        elif action < 19:
            other = rng.randrange(len(lines))
            lines[at], lines[other] = lines[other], lines[at]
        elif lines[at]:
            i = rng.randrange(len(lines[at]))
            lines[at] = lines[at][:i] + rng.choice("'\"\\\x00\t:#[]{}é\u00a0\r&*!|>%@`") + lines[at][i + rng.randrange(2):]
        file.write_bytes("\n".join(lines).encode())


def answers(question, rng):
    """Different answers to an automatic question: right, wrong and odd."""
    kind, right = question["type"], question.get("answer")
    ids = lambda name: [item["id"] for item in question.get(name) or []]
    yield None
    if kind == "multiple_choice":
        yield from ids("options")
    elif kind == "multiple_select":
        yield right
        yield list(reversed(right))
        for _ in range(4):
            yield rng.sample(ids("options"), rng.randint(0, len(ids("options"))))
    elif kind == "true_false":
        yield from ("true", "false")
    elif kind == "numeric":
        tolerance = question.get("tolerance", 0)
        if not isinstance(tolerance, dict):
            tolerance = {"absolute": tolerance}
        edges = [0, tolerance.get("absolute", 0), abs(right) * tolerance.get("relative", 0)]
        for edge in edges:
            for value in (right + edge, right - edge, right + edge * 1.01 + 1e-6, right * 2 + 1):
                yield repr(value)
        yield from (f" {right} ", f"+{right}", "1e2", "abc", "1,5", ".5", "5.", "0x10", "Infinity", "")
    elif kind == "short_answer":
        for text in question.get("answers") or [right]:
            yield from (text, f"  {text} ", text.upper(), text.lower(), text + ".", text.replace(" ", "  "))
        yield from ("", "   ", "something else")
    elif kind == "matching":
        yield right
        premises, responses = ids("premises"), ids("responses")
        for _ in range(4):
            yield dict(zip(premises, (rng.sample(responses, len(premises)) if len(responses) >= len(premises) else rng.choices(responses, k=len(premises)))))
        yield {premises[0]: right[premises[0]]}
        yield {premise: responses[0] for premise in premises}
    elif kind == "ordering":
        yield right
        for _ in range(4):
            yield rng.sample(right, len(right))
        yield right[:-1]
    else:
        yield from ("", "One two three. Four five!", "x = 2 and don't stop", " ".join(question.get("keywords") or []) + ".")


def questions(model):
    yield from model.get("questions") or []
    for lesson in [lesson for chapter in model.get("chapters") or [] for lesson in chapter["lessons"]] + (model.get("lessons") or []) + ([model["lesson"]] if model.get("lesson") else []):
        for activity in lesson["activities"]:
            yield from activity["questions"]


def lines(command, text, **options):
    done = subprocess.run(command, input=text, capture_output=True, text=True, **options)
    if done.returncode:
        sys.exit(f"{command} failed: {done.stderr[-2000:]}")
    return [json.loads(line) for line in done.stdout.split("\n") if line]


def differences(a, b, at=""):
    if isinstance(a, dict) and isinstance(b, dict):
        for key in sorted(a.keys() | b.keys()):
            where = f"{at}.{key}" if at else key
            if key not in a:
                yield f"{where}: missing in mcf-go"
            elif key not in b:
                yield f"{where}: only in mcf-go"
            else:
                yield from differences(a[key], b[key], where)
    elif isinstance(a, list) and isinstance(b, list):
        if len(a) != len(b):
            yield f"{at}[]: different length"
        else:
            for x, y in zip(a, b):
                yield from differences(x, y, f"{at}[]")
    elif a != b or isinstance(a, bool) != isinstance(b, bool):
        yield f"{at}: different value"


def shape(result):
    """The first finding without file names, quoted source text and numbers."""
    text = re.sub(r"^(?:.*?(?=\bMCF_))", "", result["shown"][0].split("\n")[0])
    text = re.sub(r"'.*'|\".*\"|`.*`|\{.*\}|\S*/\S*", "...", text)
    return re.sub(r"[\w.\[\]]*\[\d+\][\w.\[\]]*:? ?|\d+|: \S+$", "#", text)[:110]


class Findings:
    def __init__(self, explained):
        self.groups, self.explained = collections.defaultdict(list), explained

    def add(self, key, example):
        self.groups[key].append(example)

    def report(self, show):
        unexplained = 0
        for key, examples in sorted(self.groups.items(), key=lambda item: -len(item[1])):
            reason = next((reason for pattern, reason in self.explained if re.search(pattern, key)), None)
            unexplained += reason is None
            print(f"{len(examples):6} {key}\n       {'= ' + reason if reason else 'NOT EXPLAINED'}")
            for example in examples[: show if reason is None or show > 5 else 0]:
                print(f"       e.g. {example}")
        return unexplained


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--npm", required=True)
    parser.add_argument("--python", required=True)
    parser.add_argument("--spec", required=True)
    parser.add_argument("--mutations", type=int, default=0)
    parser.add_argument("--seed", type=int, default=1)
    parser.add_argument("--show", type=int, default=2, help="examples printed for each unexplained group")
    parser.add_argument("--keep", help="folder to keep the damaged packages in")
    parser.add_argument("--candidate", action="store_true", help="compare MCF 1.2-rc.1 on the corpus of --spec instead; see compare12.py")
    parser.add_argument("--expressions", type=int, default=3000, help="random expressions with --candidate")
    parser.add_argument("--python-command", default=sys.executable, help="interpreter that has the dependencies of mcf-python")
    parser.add_argument("paths", nargs="*")
    args = parser.parse_args()
    explained = json.loads((HERE / "explained.json").read_text())
    rng = random.Random(args.seed)
    temporary = Path(args.keep or tempfile.mkdtemp(prefix="mcf-compare-"))
    temporary.mkdir(exist_ok=True)
    try:
        if args.candidate:
            import compare12

            unexplained = compare12.compare(args, rng, temporary, Findings)
            print(f"\n{unexplained} groups not explained")
            return 1 if unexplained else 0
        packages = list(find_packages(args.paths, temporary))
        originals = len(packages)
        small = [item for item in packages if item.is_dir() and sum(1 for _ in item.rglob("*")) < 40]
        for i in range(args.mutations):
            mutate(rng.choice(small), temporary / f"m{i}", rng)
            packages.append(temporary / f"m{i}")
        program = temporary / "dump"
        subprocess.run(["go", "build", "-o", program, "scripts/compare/dump.go"], cwd=ROOT, check=True)
        run = {
            "go": ([str(program)], {}),
            "npm": (["node", str(HERE / "dump.mjs"), args.npm], {}),
            "spec": ([sys.executable, str(HERE / "dump_spec.py"), args.spec], {}),
            "python": ([sys.executable, str(HERE / "dump.py")], {"env": os.environ | {"PYTHONPATH": str(Path(args.python) / "src"), "PYTHONDONTWRITEBYTECODE": "1"}}),
        }
        names = "".join(f"{item}\n" for item in packages)
        with concurrent.futures.ThreadPoolExecutor() as pool:
            jobs = {tool: pool.submit(lines, command + (["packages"] if tool in {"go", "npm"} else []), names, **options) for tool, (command, options) in run.items()}
            results = {tool: job.result() for tool, job in jobs.items()}

        packages_found, asked, agreed = Findings(explained["packages"]), [], collections.Counter()
        for package, go, npm, python, spec in zip(packages, *(results[tool] for tool in ("go", "npm", "python", "spec"))):
            if "crash" in go:
                packages_found.add("go: crash", f"{package}: {go['crash']}")
                continue
            for tool, other in (("npm", npm), ("python", python), ("spec", spec)):
                shown = lambda result: (result.get("shown") or [""])[0].replace("\n", " ")[:200]
                if "crash" in other:
                    packages_found.add(f"{tool} crashes: {re.sub(r'[^A-Za-z ]+', ' ', other['crash'])[:60]}", f"{package}: {shown(go)}")
                elif go["valid"] and not other["valid"]:
                    packages_found.add(f"{tool} refuses: {shape(other)}", f"{package}: {shown(other)}")
                elif other["valid"] and not go["valid"]:
                    packages_found.add(f"{tool} accepts: {shape(go)}", f"{package}: {shown(go)}")
                elif not go["valid"]:
                    agreed[tool, "refused by both"] += 1
                    # Where the specification's checker supports a code that is
                    # given here, a different one elsewhere is not a finding.
                    if set(go["codes"]) & set(spec.get("codes", ())) and tool != "spec":
                        agreed[tool, "refused by both, here with a code of the reference checker"] += 1
                    elif not set(go["codes"]) & set(other["codes"]):
                        packages_found.add(f"{tool} codes: {go['codes'][0]} here, {other['codes'][0]} there", f"{package}: {shown(go)}")
                    else:
                        agreed[tool, "refused by both with a code in common"] += 1
                elif "model" in other:
                    found = set(differences(go["model"], other["model"]))
                    agreed[tool, "accepted by both"] += 1
                    agreed[tool, "accepted by both with the same model"] += not found
                    for item in found:
                        packages_found.add(f"{tool} model: {item}", str(package))
                else:
                    agreed[tool, "accepted by both"] += 1
            if go["valid"] and len(asked) < 60000:
                for question in questions(go["model"]):
                    asked += [{"question": question, "response": response} for response in answers(question, rng)]

        text = "".join(json.dumps(item) + "\n" for item in asked)
        judged = {tool: lines(run[tool][0] + ["answers"], text) for tool in ("go", "npm")}
        answers_found = Findings(explained["answers"])
        for item, go, npm in zip(asked, judged["go"], judged["npm"]):
            question, theirs = item["question"], npm["answer"]
            example = f"{question.get('id')} {json.dumps(question.get('answer', question.get('answers')))[:80]} given {json.dumps(item['response'])[:80]}: {go.get('answer') or go['error']} here, {theirs} there"
            if "error" in go:
                answers_found.add(f"{question['type']}: refused here", example)
                continue
            mine = go["answer"]
            different = [name for name in ("complete", "words", "sentences", "keywords") if name in theirs and (mine.get(name) or 0) != theirs[name]]
            if "earned" in theirs:
                different += ["correct"] if bool(mine["correct"]) != bool(theirs["correct"]) else []
                different += ["earned"] if abs(mine["earned"] - theirs["earned"]) > 1e-12 else []
            if different:
                answers_found.add(f"{question['type']}: {', '.join(different)}", example)
            else:
                agreed["npm", "answers judged alike"] += 1

        print(f"{originals} packages and {args.mutations} damaged copies (seed {args.seed}), {len(asked)} answers")
        for (tool, what), count in sorted(agreed.items()):
            print(f"  {tool}: {count} {what}")
        print("\nPackages")
        unexplained = packages_found.report(args.show)
        print("\nAnswers")
        unexplained += answers_found.report(args.show)
        print(f"\n{unexplained} groups not explained")
        return 1 if unexplained else 0
    finally:
        if not args.keep:
            shutil.rmtree(temporary)


if __name__ == "__main__":
    sys.exit(main())
