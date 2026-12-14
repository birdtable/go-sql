# Task ci-databases's shell, kept out of Taskfile.yml, whose lint refuses it.
set -eo pipefail
bin=$(go tool -modfile=tools/govulncheck.mod -n govulncheck)
for module in ddl/duckdbtest migrate/duckdbtest query/duckdbtest load/duckdbtest; do
  "$bin" -C "$module" -test ./...
done
