"""Print one JSON line per package: what the reference checker of mcf-spec makes of it.

Usage: python3 dump_spec.py MCF_SPEC_DIR < LIST     one path per line
"""

import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(sys.argv[1]) / "scripts"))
sys.dont_write_bytecode = True
import check_conformance

warnings = {"MCF_REMOTE_RESOURCE_UNAVAILABLE", "MCF_RAW_HTML_SANITIZED", "MCF_EXTENSION_OPTIONAL_UNSUPPORTED"}
for name in sys.stdin.read().splitlines():
    line = {"input": name}
    try:
        found = [item for item in check_conformance.validate_input(Path(name).resolve()) if item.code not in warnings]
        line |= {"valid": not found, "codes": [item.code for item in found], "shown": [f"{item.file}: {item.code}: {item.message}" for item in found]}
    except Exception as error:
        line["crash"] = f"{type(error).__name__}: {error}"
    print(json.dumps(line))
