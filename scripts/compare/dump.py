"""Print one JSON line per package: what mcf-python makes of it.

Usage: PYTHONPATH=MCF_PYTHON_DIR/src python3 dump.py < LIST     one path per line
"""

import dataclasses
import json
import sys

from mcf_compiler.package import validate_package


def plain(value):
    """Convert the dataclass model to the shape of mcf-npm's normalized JSON."""
    if dataclasses.is_dataclass(value):
        out = {}
        for field in dataclasses.fields(value):
            item = getattr(value, field.name)
            if field.name in {"root", "source_type", "diagnostics"} or item is None:
                continue
            if field.name == "metadata":
                out |= {key: plain(part) for key, part in item.items() if key != "_temporary_package_root"}
            else:
                out[field.name] = plain(item)
        # The Python model has one class for every package kind, whose unused
        # lists are empty, and leaves an empty reference list as None.
        kind = out.get("kind")
        for name, owner in {"chapters": "course", "lessons": "module", "questions": "question_bank"}.items():
            if kind and kind != owner and out.get(name) == []:
                del out[name]
        return out
    if isinstance(value, dict):
        return {key: plain(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [plain(item) for item in value]
    return value


for name in sys.stdin.read().splitlines():
    line = {"input": name}
    try:
        result = validate_package(name)
        line["valid"] = result.valid
        errors = [item for item in result.diagnostics if item.severity == "error"]
        line["codes"] = [item.code for item in errors]
        line["shown"] = [f"{item.file}: {item.code}: {item.message}" for item in errors]
        if result.valid:
            line["model"] = plain(result.package)
    except Exception as error:  # a crash is a finding, not a failure of this script
        line["crash"] = f"{type(error).__name__}: {error}"
    print(json.dumps(line, default=str))
