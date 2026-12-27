# Task ci-checks's shell, kept out of Taskfile.yml, whose lint refuses it.
# The job's prepare step, prepare.sh, has downloaded the modules by now; this builds from them.
set -eo pipefail
for m in tools/*.mod; do
  go tool -modfile="$m" -n "$(basename "$m" .mod)" > /dev/null
done
for t in golangci-lint apidiff apigate; do
  CGO_ENABLED=0 go tool -modfile="tools/$t.mod" -n "$t" > /dev/null
done
usage() {
  if out=$(CGO_ENABLED=0 "$@" 2>&1); then
    return 0
  fi
  case $out in
    "gate: a step is the first argument"* | "measure takes one word"* | "usage: removed"*) ;;
    *) printf '%s\n' "$out"; return 1 ;;
  esac
}
usage go -C tools/gate run .
usage go run ./internal/cmd/measure
usage go run ./internal/contract/removed
mkdir -p "$RUNNER_TEMP/warm"
CGO_ENABLED=0 go -C tools/gate test -c -o "$RUNNER_TEMP/warm/" ./...
for p in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  CGO_ENABLED=0 GOOS=${p%/*} GOARCH=${p#*/} go build std ./...
  CGO_ENABLED=0 GOOS=${p%/*} GOARCH=${p#*/} go -C tools/gate build -o "$RUNNER_TEMP/warm/gate-${p%/*}-${p#*/}" .
done
