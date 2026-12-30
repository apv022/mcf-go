"""The part of compare.py for MCF 1.2-rc.1: `compare.py --candidate`.

Three implementations answer the same requests, one JSON object per line:

  {"op": "package", "package": PATH}                       accepted, error codes, features
  {"op": "judge", "package", "question", "response"}       section 32.2
  {"op": "expression", "source", "values", "learner"}      accepted or why not, and the value
  {"op": "downlevel", "package", "output": NEW_DIRECTORY}  the report, and the package written there

The packages are those of conformance/1.2/suite.yaml, one lesson for every figure, steps and question
case, and changed copies of these. An implementation is right when the text says so; docs/COMPARISON.md
explains each difference, and explained.json lists the explained ones.
"""

import collections
import concurrent.futures
import copy
import json
import math
import os
import re
import subprocess
import sys
from pathlib import Path

import yaml

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent

MANIFEST = 'mcf: "1.2-rc.1"\nkind: lesson\nid: org.example.case\ntitle: Case\nlanguage: en\nversion: "1.0.0"\nentry: lesson.mcf\n'
NUMBERS = ["0", "1", "2", "3", "0.5", "1e3", "10", "7.25", "1e-3", "pi", "e", "x", "y", "n", "x", "n"]
ONE = "sin cos tan asin acos atan sinh cosh tanh sec csc cot exp ln log10 log2 sqrt cbrt abs sign floor ceil trunc round".split()
TWO = "atan2 mod hypot min max".split()
VALUES = [0, 1, -1, 2, 0.5, 1e9, -0.0, "", " ", "x", "a", "a + 1", "1/0", "sqrt(-1)", "t", "x^2", "a <", "true", True, False, None, [], {}, [0], [0, 1], [1, 0],
          "sum(i, 1, 5, i)", "a == 1", "missing", "Not Valid", "assets/none.svg", "asset:none", "../x", "plot", "table", "point", "x_1", "$x$", "a.b", "pi", "e",
          1e300, "2^53", "![a](none.png)", "```\nopen", ":::"]
KEYS = ["when", "repeat", "label", "color", "series", "detail", "unit", "title", "value", "step", "scale", "ticks", "extensions", "emphasis", "tolerance", "scoring",
        "figure", "points", "required", "hint", "minimum", "maximum", "arguments", "stop", "evaluation", "weight", "integer", "type", "id", "expression", "x", "y"]


def number_expression(rng, depth, learner):
    kind = rng.random()
    if depth == 0 or kind < 0.2:
        return rng.choice(NUMBERS)
    part = lambda: number_expression(rng, depth - 1, learner)
    if kind < 0.55:
        operator = rng.choice(["+", "-", "*", "/", "^", "+", "*"] + (["", " "] if learner else []))
        return f"{part()}{operator}{part()}"
    if kind < 0.65:
        return f"({part()})"
    if kind < 0.7:
        return f"{rng.choice('-+')}{part()}"
    if kind < 0.85:
        return f"{rng.choice(ONE)}({part()})"
    if kind < 0.92:
        return f"{rng.choice(TWO)}({part()}, {part()})"
    if kind < 0.94:
        return f"clamp({part()}, {part()}, {part()})"
    if kind < 0.97:
        return f"if({truth_expression(rng, depth - 1, learner)}, {part()}, {part()})"
    return f"{rng.choice(['sum', 'product'])}(i, {rng.randint(-2, 2)}, {rng.randint(-1, 6)}, {part().replace('n', 'i')})"


def truth_expression(rng, depth, learner):
    kind = rng.random()
    part = lambda: truth_expression(rng, depth - 1, learner)
    if depth <= 0 or kind < 0.6:
        relation = rng.choice(["<", "<=", ">", ">=", "==", "!="])
        return f"{number_expression(rng, max(0, depth), learner)} {relation} {number_expression(rng, max(0, depth), learner)}"
    if kind < 0.7:
        return f"not {part()}"
    return f"({part()} {rng.choice(['and', 'or'])} {part()})"


def expressions(rng, count):
    for i in range(count):
        learner = i % 3 == 0
        source = (truth_expression if i % 11 == 0 else number_expression)(rng, rng.randint(1, 5), learner)
        if rng.random() < 0.3:  # damage it
            at = rng.randrange(len(source))
            source = source[:at] + rng.choice(["", " ", "(", ")", ",", ".", "2", "e", "x", "=", "not ", "·", "−", "\u00a0", "^", "log(", "3x"]) + source[at + rng.randrange(2):]
        yield {"op": "expression", "source": source[:3000], "learner": learner, "values": {name: rng.choice([0, 1, -1, 2.5, -3, 0.1, 1e-8, 4]) for name in "xyn"}}


def places(value, at=()):
    """Every container inside a decoded value, with its path."""
    if isinstance(value, (dict, list)):
        yield value
        for part in value.values() if isinstance(value, dict) else value:
            yield from places(part)


def damage(value, rng):
    """Change one or two things in a decoded block."""
    value = copy.deepcopy(value)
    for _ in range(rng.choice([1, 1, 2])):
        spot = rng.choice([item for item in places(value) if item] or [value])
        key = rng.choice(list(spot)) if isinstance(spot, dict) and spot else rng.randrange(len(spot)) if spot else None
        action = rng.random()
        if action < 0.25 and key is not None:
            del spot[key]
        elif action < 0.65 and key is not None:
            old = spot[key]
            if isinstance(old, (int, float)) and not isinstance(old, bool) and rng.random() < 0.6:
                spot[key] = rng.choice([0, -old, old * 2, old / 3, old + 1, str(old), 1e6 * old])
            else:
                spot[key] = copy.deepcopy(rng.choice(VALUES))
        elif action < 0.8 and isinstance(spot, dict):
            spot[rng.choice(KEYS)] = copy.deepcopy(rng.choice(VALUES))
        elif isinstance(spot, list) and spot:
            spot.append(copy.deepcopy(rng.choice(spot)))
    return value


def losses(reply):
    """The report without the words for what was lost, which are free (section 36.1)."""
    if "report" not in reply:
        return "crash"
    return [{key: value for key, value in entry.items() if key != "lost"} for entry in reply["report"]]


def write_lesson(target, blocks):
    """A package with one practice activity. JSON is YAML, so blocks need no writer."""
    target.mkdir(parents=True)
    body = "".join(f"\n`````mcf-{kind}\n{json.dumps(value, ensure_ascii=False)}\n`````\n" for kind, value in blocks)
    (target / "manifest.yaml").write_text(MANIFEST)
    (target / "lesson.mcf").write_text(f"---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: practice\nid: a\n:::\n{body}\n:::mcf-end\n")
    return target


def responses(question, rng):
    """Right, wrong and odd answers to a question in the form of section 32.1."""
    kind, right = question["type"], question.get("answer", (question.get("answers") or [None])[0])
    ids = lambda name: [item["id"] for item in question.get(name) or []]
    yield from (None, "", "  ", [], {}, True, 3, "nonsense")
    if kind == "multiple_choice":
        yield from ids("options")
    elif kind in {"multiple_select", "ordering"}:
        names = ids("options") or ids("items")
        yield right
        yield [names[0], names[0]]
        for _ in range(3):
            yield rng.sample(names, rng.randint(1, len(names)))
    elif kind == "true_false":
        yield False
    elif kind == "numeric":
        yield from (right, {"value": right}, {"value": right, "unit": question.get("unit", "m")}, {"value": right, "unit": " "}, {"value": "1"}, {"unit": "m"}, right * 1.01, right + 0.01, -right, str(right))
    elif kind == "short_answer":
        yield from (right, f" {right}\n", right.upper(), right + "x", right.replace(" ", "  "))
    elif kind == "matching":
        yield right
        for _ in range(3):
            yield dict(zip(ids("premises"), rng.choices(ids("responses"), k=rng.randint(1, len(ids("premises"))))))
    elif kind == "expression":
        text = str(right)
        yield from (text, f"({text})*1", f"{text} + 0.001", f"{text} + C", f"{text} + 1", f"-({text})", f"2{text}/2", text.replace("*", ""), text + ")", "1/0", "true")
        yield from (str(case["answer"]) for case in question.get("feedback_cases", []))
    elif kind == "matrix":
        yield right
        yield [[str(entry) for entry in row] for row in right]
        yield [[None] * len(row) for row in right]
        changed = copy.deepcopy(right)
        changed[-1][-1] = rng.choice([None, 0, "1/3", "2pi", "x", "", True])
        yield changed
        yield right[:-1]
        yield from (case["answer"] for case in question.get("feedback_cases", []))
    elif kind == "manipulative":
        yield right
        for _ in range(4):
            yield {name: rng.choice([value, 0, 1, 2.5, 1000, True]) for name, value in right.items()}
    elif kind == "observation":
        row = {column["id"]: "text" if column.get("type") == "text" else 1.5 for column in question["columns"]}
        yield from ([row] * (question.get("minimum_rows") or 1), [row], [{}], [{**row, "none": 1}], [dict.fromkeys(row)], [dict.fromkeys(row, "x")], [dict.fromkeys(row, 1)], [1])
    elif kind == "code":
        yield from ("print(1)", question.get("starter", "x"), question.get("starter", "x") + "\n", question.get("starter", "x") + "\n1")
    else:
        yield from ("One two three.", "one; two. Three!")


def model_questions(model):
    yield from model.get("questions") or []
    lessons = [lesson for chapter in model.get("chapters") or [] for lesson in chapter["lessons"]] + (model.get("lessons") or [])
    for lesson in lessons + ([model["lesson"]] if model.get("lesson") else []):
        for activity in lesson["activities"]:
            yield from activity["questions"]


def ask(command, requests, **options):
    done = subprocess.run(command, input="".join(json.dumps(item) + "\n" for item in requests), capture_output=True, text=True, **options)
    if done.returncode:
        sys.exit(f"{command} failed: {done.stderr[-2000:]}")
    return [json.loads(line) for line in done.stdout.split("\n") if line]


def same_number(a, b):
    if isinstance(a, bool) or isinstance(b, bool) or a is None or b is None:
        return a is b
    return math.isclose(a, b, rel_tol=1e-9, abs_tol=1e-12)


def without_blanks(value):
    """Text without the spaces of lines that hold nothing else, or only a bullet."""
    if isinstance(value, dict):
        return {key: without_blanks(item) for key, item in value.items()}
    if isinstance(value, list):
        return [without_blanks(item) for item in value]
    return re.sub(r"^([ \t]*-)?[ \t]+$", r"\1", value, flags=re.M) if isinstance(value, str) else value


def plain_numbers(value):
    """1.0 and 1 are one value; json.dumps, which compares results, writes them differently."""
    if isinstance(value, list):
        return [plain_numbers(item) for item in value]
    if isinstance(value, dict):
        return {key: plain_numbers(item) for key, item in value.items()}
    return int(value) if isinstance(value, float) and value.is_integer() else value


def decoded(root):
    """What a 1.1 reader gets from a package: values of YAML and exact text."""
    found = {}
    for file in sorted(item for item in root.rglob("*") if item.is_file()):
        name, data = file.relative_to(root).as_posix(), file.read_bytes()
        if file.suffix == ".yaml":
            found[name] = plain_numbers(yaml.safe_load(data))
        elif file.suffix == ".mcf":
            text = data.decode()
            fence = re.compile(r"^(`{3,})(mcf-question(?:-ref)?)\n(.*?)^\1$", re.M | re.S)
            values = [yaml.safe_load(match[3]) for match in fence.finditer(text)]
            text = fence.sub("QUESTION", text)
            head = re.compile(r"^(---|:::mcf-activity)\n(.*?)^(?:---|:::)$", re.M | re.S)
            values += [yaml.safe_load(match[2]) for match in head.finditer(text)]
            text = without_blanks(head.sub("HEAD", text))
            found[name] = [without_blanks(plain_numbers(values)), re.sub(r"\n{2,}", "\n\n", text).strip()]
        else:
            found[name] = data
    return found


def compare(args, rng, temporary, Findings):
    spec = Path(args.spec)
    load = lambda name: yaml.load((spec / "conformance/1.2" / name).read_text(), yaml.CSafeLoader)
    suite = load("suite.yaml")
    packages = [spec / entry["path"] for entry in suite["packages"]]
    cases = []  # the blocks of one lesson
    for entry in load("figure-cases.yaml")["cases"] + load("mark-cases.yaml")["cases"] + load("model-cases.json")["cases"]:
        cases.append([("figure", entry["figure"])])
    for name, kind in (("steps-cases.yaml", "steps"), ("question-cases.yaml", "question"), ("evaluation-cases.yaml", "question")):
        document = load(name)
        for entry in document["cases"]:
            link = lambda value: value if isinstance(value, str) else (value or {}).get("id")
            block = entry[kind]
            used = {block.get("figure")} if kind == "question" else {link(step.get("figure")) for step in block.get("steps") or [] if isinstance(step, dict)}
            cases.append([("figure", figure) for figure in document["figures"] if figure["id"] in used] + [(kind, block)])
    given = {}  # the authored responses of evaluation-cases.yaml, by package
    for i, blocks in enumerate(cases):
        packages.append(write_lesson(temporary / f"case{i}", blocks))
    first = len(cases) - len(load("evaluation-cases.yaml")["cases"])
    for i, entry in enumerate(load("evaluation-cases.yaml")["cases"]):
        given[temporary / f"case{first + i}"] = [item["response"] for item in entry["responses"]]
    originals = len(packages)
    for i in range(args.mutations):
        blocks = list(rng.choice(cases))
        at = rng.randrange(len(blocks))
        blocks[at] = (blocks[at][0], damage(blocks[at][1], rng))
        packages.append(write_lesson(temporary / f"d{i}", blocks))

    program = temporary / "dump12"
    subprocess.run(["go", "build", "-o", program, "scripts/compare/dump12.go"], cwd=ROOT, check=True)
    commands = {
        "go": ([str(program)], {}),
        "python": ([args.python_command, str(HERE / "dump12.py")], {"env": os.environ | {"PYTHONPATH": str(Path(args.python) / "src"), "PYTHONDONTWRITEBYTECODE": "1"}}),
        "npm": (["node", str(HERE / "dump12.mjs"), args.npm], {}),
    }

    def everyone(requests):
        """For each request, the reply of each implementation."""
        own = lambda tool: [item | {"output": f"{item['output']}-{tool}"} if "output" in item else item for item in requests]
        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
            jobs = {tool: pool.submit(ask, command, own(tool), **options) for tool, (command, options) in commands.items()}
            return [dict(zip(jobs, replies)) for replies in zip(*(job.result() for job in jobs.values()))]

    counts, explained = collections.Counter(), json.loads((HERE / "explained.json").read_text())["candidate"]
    findings = Findings(explained)

    def record(what, views, example):
        """Views are the comparable answers; a finding names who differs from the others."""
        counts[what, "all"] += 1
        texts = {tool: json.dumps(view, sort_keys=True, ensure_ascii=False) for tool, view in views.items()}
        if len(set(texts.values())) == 1:
            counts[what, "alike"] += 1
            return True
        votes = collections.Counter(texts.values())
        text, most = votes.most_common(1)[0]
        odd = [tool for tool in texts if texts[tool] != text] if most > 1 else sorted(texts)
        findings.add(f"{what}: {'+'.join(odd)}: " + "; ".join(f"{tool} {texts[tool][:90]}" for tool in sorted(texts)), example)
        return False

    replies = everyone([{"op": "package", "package": str(item)} for item in packages])
    accepted = []
    for package, reply in zip(packages, replies):
        shown = {tool: (item.get("crash") or " | ".join(item.get("shown", [])))[:300] for tool, item in reply.items()}
        if not record("accepted", {tool: item.get("valid", "crash") for tool, item in reply.items()}, f"{package}: {shown}"):
            continue
        if reply["go"]["valid"]:
            accepted.append((package, reply["go"]["model"]))
            record("features", {tool: item["features"] for tool, item in reply.items()}, str(package))
        else:
            record("codes", {tool: sorted(set(item["codes"])) for tool, item in reply.items()}, f"{package}: {shown}")
    asked = []
    for package, model in accepted:
        if model.get("mcf") != "1.2-rc.1":
            continue  # compare.py without --candidate compares the answers of 1.1
        for question in model_questions(model):
            for response in given.get(package, []) + list(responses(question, rng)):
                asked.append({"op": "judge", "package": str(package), "question": question["id"], "response": response})
        if len(asked) > 60000:
            break
    for request, reply in zip(asked, everyone(asked)):
        fractions = [item.get("fraction") for item in reply.values()]
        views = {tool: [item.get("status", "crash"), item.get("feedback")] for tool, item in reply.items()}
        if not all(same_number(fractions[0], other) for other in fractions):
            views = {tool: [*view, item.get("fraction")] for (tool, item), view in zip(reply.items(), views.values())}
        record("answers", views, f"{request['package']} {request['question']} {json.dumps(request['response'])[:150]}: { {t: r.get('shown') or r.get('crash') for t, r in reply.items()} }")
    wanted = list(expressions(rng, args.expressions))
    for request, reply in zip(wanted, everyone(wanted)):
        views = {tool: "crash" if "crash" in item else item.get("error", "value") for tool, item in reply.items()}
        if set(views.values()) == {"value"}:
            values = [item["value"] for item in reply.values()]
            if not all(same_number(values[0], other) for other in values):
                views = {tool: float(v) if type(v := item["value"]) is int else v for tool, item in reply.items()}
        record("expressions", views, f"{request['source'][:200]!r} {request['values']} learner={request['learner']}: { {t: r.get('shown') or r.get('crash') for t, r in reply.items()} }")
    converted = [{"op": "downlevel", "package": str(package), "output": str(temporary / f"old{i}")} for i, (package, _) in enumerate(accepted)]
    for request, reply in zip(converted, everyone(converted)):
        example = f"{request['package']} -> {request['output']}-*: { {t: r.get('crash') for t, r in reply.items()} }"
        if record("downlevel report", {tool: losses(item) for tool, item in reply.items()}, example):
            found = {tool: decoded(Path(f"{request['output']}-{tool}")) for tool in reply}
            for name in sorted(set().union(*found.values())):
                texts = {tool: found[tool].get(name) for tool in found}
                if isinstance(next(iter(texts.values())), bytes):
                    texts = {tool: hash(value) for tool, value in texts.items()}
                record("downlevel files", texts, f"{example} {name}")

    print(f"MCF 1.2-rc.1: {originals} packages and {args.mutations} damaged ones (seed {args.seed}), {len(accepted)} accepted by all")
    for what in dict.fromkeys(key for key, _ in counts):
        print(f"  {what}: {counts[what, 'alike']} of {counts[what, 'all']} alike")
    return findings.report(args.show)
