#!/usr/bin/env bash
# Runs the device scripts of test/ on Linux (WSL): they need pseudo terminals and 127.0.0.2.
# Arguments: addresses of real OpenWebRX servers for owrx.py.
cd "$(dirname "$0")/.." || exit 1
export GOEXPERIMENT=simd PATH="$PATH:/usr/local/go/bin"
bin=$(mktemp -d)/sdr-nanny
go build -o "$bin" . || exit 1
fail=0
for s in ftdx10 icom mic nanny sunsdr sunsdr_tx; do
  echo "--- $s"
  python3 "test/$s.py" "$bin" || fail=1
done
for u in "$@"; do
  echo "--- owrx $u"
  python3 test/owrx.py "$bin" "$u" || fail=1
done
[ $# -gt 0 ] || echo "--- owrx SKIPPED: no OpenWebRX server given"
"$bin" -sim -no-browser >/dev/null 2>&1 &
pid=$!
sleep 30
for s in client kiwi; do
  echo "--- $s"
  python3 "test/$s.py" || fail=1
done
kill "$pid"
wait "$pid" 2>/dev/null
rm -rf "$(dirname "$bin")"
exit $fail
