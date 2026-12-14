# Task ci-databases's shell, kept out of Taskfile.yml, whose lint refuses it.
set -eo pipefail
bin=$(go tool -modfile=tools/golangci-lint.mod -n golangci-lint)
for module in ddl/duckdbtest migrate/duckdbtest query/duckdbtest load/duckdbtest; do
  (cd "$module" && "$bin" run --config ../../.golangci.yml ./...)
done
