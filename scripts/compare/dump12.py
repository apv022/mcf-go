"""Answer one JSON request per line about MCF 1.2-rc.1 with mcf-python; see compare12.py."""

import json
import sys

from mcf_compiler.downlevel import downlevel_package
from mcf_compiler.evaluation import evaluate_response
from mcf_compiler.expression import ExpressionError, Scope, evaluate, read_expression
from mcf_compiler.features import package_features, package_lessons
from mcf_compiler.package import validate_package

parsed = {}


def parse(name):
    if name not in parsed:
        parsed[name] = validate_package(name)
    return parsed[name]


def expression(source, values, learner):
    scope = Scope()
    slots = {name: scope.declare(name) for name in values}
    try:
        tree = read_expression(source, scope, "number" if learner else None, learner=learner)
    except ExpressionError as error:
        return {"error": "limit" if error.limit else "invalid", "shown": str(error)}
    environment = scope.slots.environment()
    for name, slot in slots.items():
        environment[slot] = float(values[name])
    value = evaluate(tree, environment)
    return {"value": None if value != value else value}


def answer(r):
    if r["op"] == "package":
        result = parse(r["package"])
        errors = [item for item in result.diagnostics if item.severity == "error"]
        out = {"valid": result.valid, "codes": [i.code for i in errors], "shown": [str(i) for i in errors]}
        if result.valid:
            found = package_features(result.package)
            out["features"] = [found.question_types, found.features]
        return out
    if r["op"] == "judge":
        package = parse(r["package"]).package
        candidates = [(q, {}) for q in getattr(package, "questions", [])]
        for lesson in package_lessons(package):
            candidates += [(q, lesson.figures) for a in lesson.activities for q in a.questions]
        question, figures = next(item for item in candidates if item[0].id == r["question"])
        result = evaluate_response(question, r["response"], figures)
        return {"status": result.status, "fraction": result.fraction, "feedback": result.feedback, "shown": result.reason}
    if r["op"] == "expression":
        return expression(r["source"], r["values"], r["learner"])
    return {"report": [vars(item) for item in downlevel_package(r["package"], r["output"])]}


for line in sys.stdin:
    try:
        reply = answer(json.loads(line))
    except Exception as error:  # a crash is a finding, not a failure of this script
        reply = {"crash": f"{type(error).__name__}: {error}"}
    print(json.dumps(reply), flush=True)
