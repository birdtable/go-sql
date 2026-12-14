#!/usr/bin/env bash
# The DuckDB step on ci's Windows leg (the go-lib call's leg-script): query/duckdbtest alone, the
# module whose package doc and contract promise Windows. The driver needs cgo, built with the
# runner's C toolchain. It runs from the repository root.
set -euo pipefail
export CGO_ENABLED=1
go -C query/duckdbtest vet ./...
go -C query/duckdbtest test -count=1 -v ./...
