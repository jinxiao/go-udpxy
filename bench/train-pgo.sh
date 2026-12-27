#!/bin/sh
# Run from an isolated benchmark directory. The input source is a git revision.
set -eu
project=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
src=$(mktemp -d)
trap 'rm -rf -- "$src"' EXIT
git -C "$project" archive "${1:-HEAD}" | tar -x -C "$src"
# Instrument only the training copy. No profiler is linked into release builds.
cat > "$src/profile_training.go" <<'GO'
package main

import (
    "log"
    "os"
    "os/signal"
    "runtime/pprof"
    "syscall"
)

func init() {
    f, err := os.Create(os.Getenv("RELAY_PROFILE"))
    if err != nil { log.Fatal(err) }
    if err = pprof.StartCPUProfile(f); err != nil { log.Fatal(err) }
    signals := make(chan os.Signal, 1)
    signal.Notify(signals, syscall.SIGTERM)
    go func() {
        <-signals
        pprof.StopCPUProfile()
        if err := f.Close(); err != nil { log.Fatal(err) }
        os.Exit(0)
    }()
}
GO
work=$PWD
export CGO_ENABLED=0
(cd "$src" && go build -pgo=off -buildvcs=false -o "$work/train" .)
for n in 8 24; do
    RELAY_PROFILE="$work/$n.pprof" taskset -c "${CLIENT_CPUS:-1-3}" \
        python3 "$project/bench/compare.py" --cpu "${SERVER_CPU:-0}" --protocol rtp \
        --seconds 12 --repeat 1 --servers train --rate 4000 --viewers "$n"
done
test -s 8.pprof && test -s 24.pprof || exit 1
go tool pprof -proto 8.pprof 24.pprof > train.pprof
test -s train.pprof
(cd "$project" && go build -pgo="$work/train.pprof" -o "$work/pgo-relay" .)
