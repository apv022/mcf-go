#!/usr/bin/env python3
"""Run mcf-go, mcf-npm and mcf-python on the same packages and list differences.

Usage: compare.py --go BINARY --npm DIR --python DIR [--cases testdata/cases] PACKAGE...

A PACKAGE that has no manifest.yaml is searched for packages below it. For a
valid package the normalized JSON is compared; for every package the validity
and the set of error codes are compared. The exit status is 1 when a valid
package's JSON or any package's validity differs from mcf-npm and the difference
is not listed, with its reason, in expected.json next to this script.
"""

import argparse
import json
import os
import subprocess
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent


def find_packages(names):
    for name in names:
        path = Path(name)
        if path.is_file() or (path / "manifest.yaml").exists():
            yield str(path)
        else:
            found = {item.parent for item in path.rglob("manifest.yaml")} | set(path.rglob("*.mcf.zip"))
            yield from sorted(str(item) for item in found if "node_modules" not in item.parts)


def unpack_cases(directory, target):
    """Write each testdata case, a list of files in one text file, as a package."""
    for case in sorted(Path(directory).glob("*.txt")):
        root, current = target / case.stem, None
        for line in case.read_bytes().split(b"\n"):
            if line.startswith(b"-- ") and line.endswith(b" --"):
                current = root / line[3:-3].decode()
                current.parent.mkdir(parents=True, exist_ok=True)
                current.write_bytes(b"")
            elif current is not None:
                with current.open("ab") as out:
                    out.write(line + b"\n")
        yield str(root)


def lines(command, **options):
    done = subprocess.run(command, capture_output=True, text=True, **options)
    if done.returncode not in (0, 2):
        sys.exit(f"{command[0]} failed: {done.stderr[-2000:]}")
    return {item["input"]: item for item in map(json.loads, done.stdout.splitlines())}


def run_go(binary, packages):
    results = {}
    for package in packages:
        done = subprocess.run([binary, "compile", "--format", "json", package], capture_output=True, text=True)
        checked = subprocess.run([binary, "validate", "--format", "json", package], capture_output=True, text=True)
        report = json.loads(checked.stdout)
        results[package] = {"valid": report["valid"], "codes": [d["code"] for d in report["diagnostics"] if d["severity"] == "error"]}
        if report["valid"]:
            results[package]["model"] = json.loads(done.stdout)
    return results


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
            yield f"{at}: {len(a)} items, other has {len(b)}"
        for i, (x, y) in enumerate(zip(a, b)):
            yield from differences(x, y, f"{at}[{i}]")
    elif a != b or isinstance(a, bool) != isinstance(b, bool):
        yield f"{at}: {str(a)[:80]!r}, other has {str(b)[:80]!r}"


def explained(tool, item, mine, other):
    """Differences that hold for every package, with the section of
    docs/CONFORMANCE.md that explains them."""
    if tool == "python" and item.endswith(".question_references: only in mcf-go"):
        return "python leaves out an empty question_references list"
    if item.startswith("codes ") and set(other.get("codes", ())) == {"MCF_SCHEMA_INVALID"}:
        return "the other tool has one general code for this problem"
    return None


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--go", required=True)
    parser.add_argument("--npm", required=True)
    parser.add_argument("--python", required=True)
    parser.add_argument("--cases")
    parser.add_argument("packages", nargs="*")
    args = parser.parse_args()
    expected = json.loads((HERE / "expected.json").read_text())
    with tempfile.TemporaryDirectory() as temporary:
        packages = list(find_packages(args.packages))
        if args.cases:
            packages += unpack_cases(args.cases, Path(temporary))
        go = run_go(args.go, packages)
        others = {
            "npm": lines(["node", str(HERE / "dump.mjs"), args.npm, *packages]),
            "python": lines([sys.executable, str(HERE / "dump.py"), *packages], env=os.environ | {"PYTHONPATH": str(Path(args.python) / "src")}),
        }
    unexplained = same = 0
    general = {}
    for package in packages:
        mine, name = go[package], Path(package).name
        for tool, results in others.items():
            other, found = results[package], []
            if "crash" in other:
                found.append(f"crashed: {other['crash'][:120]}")
            elif mine["valid"] != other["valid"]:
                found.append(f"valid is {mine['valid']} here, {other['valid']} there; codes {sorted(set(mine['codes']))} here, {sorted(set(other['codes']))} there")
            elif mine["valid"]:
                found += differences(mine["model"], other["model"])
            elif not set(mine["codes"]) & set(other["codes"]):
                found.append(f"codes {sorted(set(mine['codes']))} here, {sorted(set(other['codes']))} there")
            for reason in {explained(tool, item, mine, other) for item in found} - {None}:
                general[f"{tool}: {reason}"] = general.get(f"{tool}: {reason}", 0) + 1
            found = [item for item in found if not explained(tool, item, mine, other)]
            if not found:
                same += 1
                continue
            reason = expected.get(tool, {}).get(name)
            if not reason and tool == "npm":
                unexplained += 1
            print(f"{package} vs {tool}: {'expected: ' + reason if reason else 'DIFFERENT'}")
            for item in found[:4]:
                print(f"  {item}")
            if len(found) > 4:
                print(f"  and {len(found) - 4} more")
    for reason, count in sorted(general.items()):
        print(f"{count} packages, {reason}")
    print(f"{len(packages)} packages, {same} comparisons equal, {unexplained} unexplained differences from mcf-npm")
    return 1 if unexplained else 0


if __name__ == "__main__":
    sys.exit(main())
