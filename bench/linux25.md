# Linux relay performance and Intel N100 validation

[Issue #25](https://github.com/jinxiao/go-udpxy/issues/25) requires at least
20% less server CPU than msd_lite, P99 delivery delay no higher than
msd_lite and complete ordered delivery to **each** viewer in each load.
A CPU win alone does not pass. The measurements below are from an Intel
Xeon Platinum 8573C VM. N100 performance and power use remain unverified.

## What changed

- On Linux amd64 the 16 receive slots now start 256 bytes farther apart.
  This spreads their packet prefixes across different L1 cache sets.
  The pool spends 4 KiB extra per active vector and retains the full
  64 KiB iovec capacity. A short nonblocking vector ends the current
  drain without another empty receive. Unconsumed datagrams survive
  output block boundaries.
- A fixed Linux batch uses the same periodic timerfd as adaptive mode.
  Both can fall back to a Go ticker. Immediate forwarding is unchanged.
- One raw memfd belongs to each staged block until its last reference
  is released. Each viewer owns one reusable sendfile callback and offset.
  Block data stays immutable because TCP may retain transmitted pages.

The synthetic 16-packet RTP layout benchmark fell from 1419 to 1066 ns
per vector on this host. A separate 96 KiB staging check measured three
allocations before and one after. Sending to /dev/null fell from three
allocations per viewer to zero after setup. That saves 26 allocations
per staged block with eight viewers. These microbenchmarks exclude the
cost of TCP and do not predict end-to-end CPU savings.

## Measurement

The [loopback comparison](README.md) used Linux 6.18.64, Go 1.27.5,
GOAMD64=v1, CGO_ENABLED=0 and msd_lite 1.11.0 Release at 4543cb88e138
with liblcb acb0c1fd95ae and the sample 48/64 KiB watermarks.
The relay ran on CPU 0. The Python sender and HTTP readers used CPUs 1–3.
The host exposed five logical CPUs and a four-core quota. Background
builds on CPU 4 could still affect shared resources. Socket rmem_max was
4194304. All clients watched one synthetic multicast channel. Renewal was
off. The test does not measure ISP traffic, channel startup or decoding.

Main is 95848cb. The optimized path is in 2293608. The adaptive matrix
was built before extending timerfd to fixed mode. Both adaptive builds
already used timerfd. Fixed and follow-up runs use the final code.
Go servers used `-batch 75ms -adaptive -sendfile` unless noted.
The 1316-byte RTP payloads had an additional 12-byte PT 33 header
which the relays stripped before HTTP delivery.

Numbers are independent medians of three rotating four-second runs,
with one second each of warmup and tail traffic. CPU is the sum of relay
thread scheduler runtime in ms per wall second. P99 in ms runs from send
to complete HTTP receipt and includes client scheduling. The harness
checks packet contents and the sequence at every viewer and rejects
sender rate errors over 2%. One core equals 1000 ms/s.

## Adaptive results

[UDP samples](linux25-udp.csv) and [RTP samples](linux25-rtp.csv) include
every trial, including outliers. CPU savings are relative to msd_lite.

| Input | Viewers | Bytes | Packets/s | msd CPU | Main CPU | Opt CPU | msd P99 | Main P99 | Opt P99 | Saved | Target |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| UDP | 1 | 1316 | 1000 | 12.269 | 6.992 | 6.096 | 82.197 | 75.102 | 74.328 | 50.3% | Pass |
| UDP | 8 | 1316 | 1000 | 14.824 | 8.655 | 9.111 | 82.807 | 75.451 | 74.622 | 38.5% | Pass |
| UDP | 32 | 1316 | 1000 | 25.358 | 20.867 | 16.608 | 83.901 | 77.019 | 77.062 | 34.5% | Pass |
| UDP | 8 | 1316 | 4000 | 38.772 | 26.378 | 24.718 | 21.343 | 34.810 | 19.665 | 36.2% | Pass |
| UDP | 8 | 188 | 7000 | 38.094 | 14.828 | 14.837 | 84.424 | 79.707 | 82.125 | 61.1% | Pass |
| RTP | 8 | 1316 | 1000 | 13.958 | 7.493 | 8.479 | 82.235 | 75.867 | 75.040 | 39.3% | Pass |
| RTP | 8 | 1316 | 4000 | 37.132 | 26.039 | 26.932 | 21.330 | 22.952 | 21.874 | 27.5% | Miss |

All 6,564,000 expected deliveries in these 69 trials passed, including
the PGO runs. The optimized binary alone delivered 2,028,000.

At 32 viewers UDP median CPU fell 20.4% relative to main. At eight
viewers and 1000 UDP packets/s it rose 5.3%. At the same viewer count and rate, RTP CPU rose 13.2%.
The eight-viewer UDP case had an individual
P99 as high as 115.399 ms. The 188-byte case reached 119.276 ms once.
At 4000 RTP packets/s the optimized build missed the delay limit by
0.544 ms. Short VM medians conceal substantial variation.

## Profile-guided optimization

A separate CPU profile of main used 8 and 24 RTP viewers at 4000 packets/s
for 12 measured seconds each. Of 83 samples, 81% landed in the syscall
entry point and 57% included sendfile. These percentages overlap.
The profile suggests that kernel work limits compiler-only improvements.
The PGO binary used the optimized source with this profile. Training
runs are excluded from all tables.

| RTP packets/s | Opt CPU | PGO CPU | Opt P99 | PGO P99 |
| ---: | ---: | ---: | ---: | ---: |
| 1000 | 8.479 | 9.065 | 75.040 | 75.309 |
| 4000 | 26.932 | 26.393 | 21.874 | 22.076 |

PGO used 6.9% more CPU at 1000 packets/s and 2.0% less at 4000.
The profile is specific to this training workload. Release builds keep
PGO off and the portable amd64 baseline.

## Fixed batch and high-rate repeats

With [fixed 75 ms batches](linux25-fixed.csv) and sendfile at 1000 UDP
packets/s, eight viewers and 1316 bytes, CPU medians were 13.513 for
msd_lite, 10.430 for main and 8.277 for the optimized build. P99 was
83.381, 75.257 and 74.948 ms respectively. The optimized binary used
20.6% less CPU than main and 38.7% less than msd_lite. All 288,000
deliveries passed. This compares the combined changes. It does not
isolate the effect of the timer alone.

The [longer RTP repeat](linux25-long.csv) used the same adaptive settings,
eight viewers and 4000 packets/s. Each server ran twice for 18 measured
seconds per run, in opposite orders. All 2,304,000 deliveries passed,
including RTP sequence rollover. Median CPU was 43.1825 for msd_lite and
24.2400 for the optimized relay, a 43.9% saving. Median P99 was 23.1740
and 20.8015 ms respectively. Both runs passed individually against the
corresponding control. The shorter miss still matters for repeatability.

A separate [17 ms ceiling experiment](linux25-cap.csv) kept adaptive
batching and sendfile enabled and used fresh msd_lite controls. It tests
whether reserving about 1.7 ms below the nominal 96 KiB fill time at
42.112 Mbps helps with tail latency. Each server ran three times per
protocol for eight measured seconds at 4000 packets/s with eight viewers.
The 75 ms ceiling remains useful on lower bitrate channels, where a
shorter ceiling would force more wakeups.

| Input | msd CPU | Opt CPU | msd P99 | Opt P99 | Saved | Target |
| --- | ---: | ---: | ---: | ---: | ---: | --- |
| UDP | 38.868 | 26.776 | 21.681 | 18.689 | 31.1% | Pass |
| RTP | 36.822 | 26.390 | 23.016 | 20.046 | 28.3% | Pass |

All three RTP pairs passed with this ceiling. The first UDP pair saved
only 9.2% CPU. All 3,072,000 expected deliveries passed. Across the 94
recorded trials there were 12,228,000 complete viewer deliveries,
including 4,812,000 for the optimized relay without PGO. Treat 17 ms as
a high-rate setting to test on the deployment host. A single setting
has yet to clear all workloads consistently.

## Reproduce on N100

From the repository root, use Linux with Go, GCC, Git, CMake, Bash,
taskset and Python 3. Keep the same power limit, cooling and governor
across comparisons. Leave one CPU for the relay and three for traffic.
Use an empty working directory and avoid concurrent builds during timing.

```sh
project=$PWD
work=$(mktemp -d)
export CGO_ENABLED=0 GOAMD64=v1
mkdir "$work/base-src"
git archive 95848cb | tar -x -C "$work/base-src"
(cd "$work/base-src" && go build -buildvcs=false -o "$work/main" .)
go build -o "$work/opt" .
cd "$work"
git clone https://github.com/rozhuk-im/msd_lite.git
git -C msd_lite checkout 4543cb88e138af872b4aa57fcefc218149cde108
git -C msd_lite submodule update --init --recursive
cmake -S msd_lite -B build -DCMAKE_BUILD_TYPE=Release -DCMAKE_POLICY_VERSION_MINIMUM=3.5
cmake --build build -j4
sed -e 's/vlan777/lo/g;s/0\.0\.0\.0:7088/127.0.0.1:14030/g;/\[::\]:7088/d;s/<fBindToCPU>yes/<fBindToCPU>no/;/<congestionControl>/d' msd_lite/conf/msd_lite.conf > msd.conf
"$project/bench/sweep.sh"
```

Use `DURATION=20 REPEAT=5 "$project/bench/sweep.sh"` for longer runs.
Set SERVER_CPU and CLIENT_CPUS for a different CPU set. The script
retains raw CSVs and samples readable UDP counters, frequency, power
limits, temperatures and throttle counters around each group of trials.
Record unavailable power and thermal readings separately. A missed
target returns a nonzero status. To evaluate PGO, run the following
from the same work directory.

```sh
"$project/bench/train-pgo.sh" 95848cb
PGO=1 "$project/bench/sweep.sh"
```

Repeat the longer RTP check and the latency experiment separately.

```sh
taskset -c 1-3 python3 "$project/bench/compare.py" --cpu 0 --seconds 18 \
    --repeat 2 --protocol rtp --rate 4000 --servers msd opt > long.csv
for proto in rtp udp; do
    taskset -c 1-3 python3 "$project/bench/compare.py" --cpu 0 --seconds 8 \
        --repeat 3 --protocol "$proto" --rate 4000 --servers msd opt-17ms > "$proto-cap.csv"
done
```

From the repository root, verify each recorded comparison independently.
A miss is expected to return status 1.

```sh
python3 bench/score.py bench/linux25-udp.csv bench/linux25-rtp.csv
python3 bench/score.py --candidate pgo-relay bench/linux25-rtp.csv
python3 bench/score.py --candidate opt-fixed bench/linux25-fixed.csv
python3 bench/score.py --repeat 2 bench/linux25-long.csv
python3 bench/score.py --candidate opt-17ms bench/linux25-cap.csv
go test -run '^$' -bench 'ReceiveLayout|StageBlock|SendfileBlock' -benchmem -count=3
```
