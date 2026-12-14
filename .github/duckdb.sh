#!/usr/bin/env bash
# The DuckDB step: ddl/duckdbtest, migrate/duckdbtest, query/duckdbtest and load/duckdbtest,
# modules of their own because the driver needs cgo, each vetted and tested. test.yml runs it twice:
# in the databases job on Linux, and in ci's macOS leg (the go-lib call's leg-script), where the
# driver's cgo build uses darwin's C toolchain. It runs from the repository root.
set -euo pipefail
for module in ddl/duckdbtest migrate/duckdbtest query/duckdbtest load/duckdbtest; do
  go -C "$module" vet ./...
  go -C "$module" test -count=1 -v ./...
done
