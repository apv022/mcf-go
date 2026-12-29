#!/bin/sh
# Copies the interactive figure runtime into the reader. It is one script that
# defines MCFFigures, and one stylesheet. Without them, exported pages show the
# static form of every figure.
# Usage: scripts/update-figures.sh DIRECTORY
set -eu
from=${1:?usage: scripts/update-figures.sh DIRECTORY}
to=$(dirname "$0")/../reader
for name in figures.js figures.css; do
  cp "$from/$name" "$to/$name"
  echo "$name: $(wc -c < "$to/$name") bytes"
done
