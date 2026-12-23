#!/bin/sh
set -eu
bin=$(cd "$(dirname "$0")" && pwd)/bin
export PATH="$bin:$PATH"
root=$(mktemp -d)
export POOL_HOME="$root/state" DEV_USER=alice GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
cleanup() {
  if [ -n "${worker:-}" ]; then kill "$worker" 2>/dev/null || true; wait "$worker" || true; fi
  if [ -n "${broker:-}" ]; then kill "$broker" 2>/dev/null || true; wait "$broker" || true; fi
  rm -rf "$root"
}
trap cleanup EXIT
trap 'exit 1' INT TERM
cd "$root"
git init -q -b main orders
cd orders
mkdir -p internal/orders
printf 'Orders fixture\nTODO handle empty orders\n' > internal/orders/fixture.txt
if [ "${1:-}" = "--code" ]; then
  mkdir -p internal/orders/testdata internal/shipping
  printf 'Orders with no items should return an empty list.\n' > internal/orders/notes.txt
  printf '[]\n' > internal/orders/testdata/empty.json
  printf 'TODO calculate shipping\n' > internal/shipping/fixture.txt
fi
git add internal
git -c user.name=Demo -c user.email=demo@example.invalid commit -qm fixture
git clone -q --bare . ../approved.git
poold --repo "$root/approved.git" &
broker=$!
for i in $(seq 1 50); do [ -f "$POOL_HOME/grace.config" ] && break; sleep .1; done
dev agents login
dev agents doctor
DEV_USER=bob dev agents login
if [ "${1:-}" = "--live" ]; then
  case "${2:-}" in codex|claude) provider=$2 ;; *) echo 'Choose codex or claude'; exit 2 ;; esac
  DEV_USER=bob dev agents doctor --provider "$provider"
  DEV_USER=bob agent-worker --provider "$provider" --use-local-login --jobs 1 --for 10m &
  worker=$!
  for i in $(seq 1 100); do
    dev agents status | grep -q Sharing && break
    kill -0 "$worker" || exit 1
    sleep .1
  done
  dev agents status | grep Sharing
  dev agents run --path internal/orders --provider "$provider" --mode patch --worker bob --timeout 2m --yes "Replace TODO with DONE, keeping the rest of the line exactly the same." > ../submission
  job=$(awk '/^job_/ { print $1 }' ../submission)
  cat ../submission
  dev agents logs "$job" --follow
  dev agents result "$job" --out ../review
  git apply --check ../review/change.diff
  grep '^+DONE handle empty orders$' ../review/change.diff
  test -z "$(git status --porcelain)"
  wait "$worker"
  worker=
  echo 'One job complete. Worker stopped. Original checkout clean.'
  exit 0
fi
if [ "${1:-}" = "--code" ]; then
  DEV_USER=bob agent-worker --provider fake --for 2h --daily-minutes 120 > "$root/worker.log" 2>&1 &
else
  DEV_USER=bob agent-worker --provider fake --for 2h --daily-minutes 120 &
fi
worker=$!
for i in $(seq 1 50); do dev agents status | grep -q Sharing && break; sleep .1; done
dev agents status
if [ "${1:-}" = "--code" ]; then
  dev agents code
  exit 0
fi
if [ "${1:-}" = "--play" ]; then
  trap 'exit 0' INT TERM
  cat <<END

In a second terminal, run these lines

  export PATH="$bin:\$PATH" POOL_HOME="$POOL_HOME" DEV_USER=alice
  cd "$root/orders"
  dev agents status
  dev agents run --worker bob --mode patch --path internal/orders --timeout 30s --wait "Complete the TODO"

Use the printed job ID in place of JOB_ID

  dev agents result JOB_ID --out ../review
  git apply --check ../review/change.diff
  cat ../review/change.diff

Press Ctrl-C here to stop the pool and remove the temporary directory.
END
  wait "$broker"
  exit 0
fi
submit() {
  dev agents run --path internal/orders --timeout 10s --yes "$@" "Inspect the orders fixture" > ../submission
  cat ../submission >&2
  awk '/^job_/ { print $1 }' ../submission
}
follow() {
  for i in $(seq 1 100); do
    dev agents logs "$1" > ../events
    if grep -Eq ' (succeeded|expired|failed|cancelled|lost)$' ../events; then cat ../events; return; fi
    sleep .1
  done
  echo 'Timed out waiting for worker' >&2; exit 1
}
job=$(submit --mode patch --worker bob --key demo)
test "$job" = "$(submit --mode patch --worker bob --key demo)"
follow "$job"
dev agents result "$job" --out ../review
git apply --stat ../review/change.diff
git apply --check ../review/change.diff
grep '^+DONE handle empty orders' ../review/change.diff
review=$(submit)
follow "$review"
dev agents result "$review" --out ../findings
test ! -e ../findings/change.diff
unused=$(submit --worker frank)
dev agents cancel "$unused"
dev agents logs "$unused" | grep cancelled
DEV_USER=bob dev agents unshare --drain
test -z "$(git status --porcelain)"
echo 'Demo passed · patch checked, checkout clean. Removing temporary files.'
