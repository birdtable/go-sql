#!/usr/bin/env bash
# The prepare step of test.yml and release-tier.yml. birdtable/ci runs it from the repository root
# once Go is set up, before the job's task. It downloads the modules of go.mod, of tools/gate and of
# every tool pinned in tools/, so that a module proxy that fails is red here, by name and under go's
# own error, and not inside one of the members that run side by side. It downloads and builds
# nothing, and makes no second try.
#
# The extra-check jobs are the ones that run a task of Taskfile.yml's; no other job starts a pinned
# tool, so there it does nothing.
set -euo pipefail
case "${GITHUB_JOB:-}" in
  extra-check*) ;;
  *)
    echo "prepare.sh: the job ${GITHUB_JOB:-of no name} runs no pinned tool: nothing to download"
    exit 0
    ;;
esac
# download runs go with the arguments after the first, which is the name to print.
download() {
  local name=$1 start=$SECONDS
  shift
  if ! go "$@"; then
    echo "prepare.sh: the modules of $name did not download" >&2
    exit 1
  fi
  echo "prepare.sh: the modules of $name: $((SECONDS - start)) s"
}
download go.mod mod download
download tools/gate/go.mod -C tools/gate mod download
for m in tools/*.mod; do
  download "$m" mod download -modfile="$m"
done
echo "prepare.sh: all of them: $SECONDS s"
