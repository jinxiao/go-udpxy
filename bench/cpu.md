# Relay CPU at matched latency

[Issue #23](https://github.com/jinxiao/go-udpxy/issues/23) targets at least
20% less CPU than msd_lite with no increase in P99 delay and no missing,
duplicate or out-of-order datagrams at any viewer. Each row must pass
independently. All Go builds use `-batch 75ms -adaptive -sendfile`.
Immediate delivery remains the default.

## Method

The [loopback harness](README.md) ran on Linux 6.18.64, AMD EPYC 9V74
KVM, Go 1.27.5 (amd64 v1) and msd_lite 1.11.0 Release at 4543cb88e138.
The server used CPU 0 and the Python sender and viewers used CPUs 1–3.
All viewers subscribed to one channel. The msd_lite configuration kept
the 48 KiB receive and 64 KiB send thresholds. Renewal was disabled.

Each cell is the median of three runs with rotating server order, one
second of warmup, four seconds measured and one second of tail traffic.
CPU is server thread runtime in ms per wall second (1000 means one core).
P99 in ms includes client scheduling. Savings compare median CPU values
within the same sweep. Short VM measurements vary considerably. For
example, the first sweep's 32-viewer offset build ranged from 13.124 to
27.168 ms/s. Use longer runs on the deployment hardware for sizing.

## First sweep

[Raw measurements](offset.csv) cover main at 8f3670a28c9a, the shared
descriptor change alone at dc0ed76b1893 and msd_lite. All 4,644,000
expected viewer deliveries passed the sequence check.

| Viewers | Bytes | UDP/s | msd CPU | Main CPU | Offset CPU | msd P99 | Main P99 | Offset P99 |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 1316 | 1000 | 9.668 | 8.737 | 8.640 | 82.141 | 74.757 | 74.718 |
| 8 | 1316 | 1000 | 11.167 | 9.781 | 8.029 | 82.428 | 74.936 | 74.742 |
| 32 | 1316 | 1000 | 16.528 | 18.000 | 15.099 | 83.260 | 75.902 | 75.413 |
| 8 | 1316 | 4000 | 25.616 | 28.107 | 23.538 | 21.099 | 19.646 | 19.515 |
| 8 | 188 | 7000 | 24.290 | 13.027 | 18.214 | 82.394 | 75.391 | 75.755 |

Main exceeded msd_lite CPU at 32 viewers and at 42.112 Mbps. Sharing the
descriptor saved 16.1% and 16.3% against main in those cases. At 188 bytes
the offset build used 39.8% more CPU than main despite beating msd_lite.
The runs cannot isolate the cause of this regression.

## Second sweep

[Raw measurements](cpu.csv) compare the final build with a fresh msd_lite
control in each load. All 3,096,000 expected viewer deliveries passed.

| Viewers | Bytes | UDP/s | msd CPU | Go CPU | msd P99 | Go P99 | CPU saved | Target |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| 1 | 1316 | 1000 | 10.271 | 5.971 | 82.130 | 74.897 | 41.9% | Pass |
| 8 | 1316 | 1000 | 11.509 | 9.398 | 82.292 | 74.999 | 18.3% | Miss |
| 32 | 1316 | 1000 | 17.586 | 15.127 | 83.333 | 75.927 | 14.0% | Miss |
| 8 | 1316 | 4000 | 24.940 | 22.259 | 20.832 | 19.273 | 10.7% | Miss |
| 8 | 188 | 7000 | 22.608 | 12.393 | 81.968 | 75.697 | 45.2% | Pass |

At 42.112 Mbps, meeting the target in this sweep would require 19.952
ms/s or less. Results changed between sweeps even for the same msd_lite
binary. The timer change did not consistently improve every load.


## Where CPU goes

In a separate three-second `strace -ff -ttt` capture with eight viewers
at 1000 datagrams/s, both builds staged 40 blocks and made 320 sendfile
calls. Main reopened /proc/self/fd for each viewer to get a private
offset. The final build passes a separate offset to the kernel on the
same immutable file. This removed 320 openat, 1280 fcntl, 320 failed
epoll registrations and 320 close calls. The saving scales with viewers
and batches per second. Partial sends advance the private offset and a
blocked viewer waits through the network poller with its write deadline.

Adaptive mode also uses a periodic timerfd. The Go runtime can wait for
readiness instead of repeatedly calculating short poll timeouts. Across
the two builds epoll_pwait calls fell from 163 to 90 and nanosleeps from
966 to 374, while reads increased from 7 to 81. Tracing perturbs scheduling.
These counts describe the combined changes and are excluded from CPU timing.

The relay still copies datagrams into a contiguous block and stages it in
a new memfd, schedules a writer per viewer and manages write deadlines.
At 42.112 Mbps the 96 KiB target fills about four times as often as at
10.528 Mbps. The fixed costs per block matter more. msd_lite uses a
file-backed ring and an event loop. Reusing live sendfile pages requires
care because TCP may retain them after sendfile returns.

## Reproduce on a four-core host

Follow the [build instructions](README.md#reproduce) through creation of
msd.conf. From the same work directory with the project variable set,
run the following commands. Adjust affinity if the allowed CPU set differs.

```sh
build_revision() {
    mkdir -p "$1-src"
    git -C "$project" archive "$2" | tar -x -C "$1-src"
    (cd "$1-src" && GOAMD64=v1 go build -buildvcs=false -o "../$1" .)
}
build_revision main 8f3670a28c9a
build_revision offset dc0ed76b1893
(cd "$project" && GOAMD64=v1 go build -o "$work/opt" .)
compare() {
    taskset -c 1-3 python3 "$project/bench/compare.py" --cpu 0 --seconds 4 --repeat 3 "$@"
}
compare --servers msd main offset --viewers 1 8 32
compare --servers msd main offset --rate 4000
compare --servers msd main offset --ts 1 --rate 7000
compare --servers msd opt --rate 4000
compare --servers msd opt --viewers 1 8 32
compare --servers msd opt --ts 1 --rate 7000
```

For an Intel N100, start with the portable build and leave three cores
for traffic generation and readers during the comparison. Check
`net.core.rmem_max` and UDP receive errors. A 75 ms ceiling can accumulate
hundreds of small datagrams per socket. Shorten the ceiling if queues
overflow, then recheck both latency and CPU. Record the power limit,
frequency governor and thermal throttling during sustained tests.
The VM results cannot establish N100 performance or power savings.

To verify the medians, save each compare command's output to a separate
CSV. Pass files from one sweep to `score.py` together. It checks the run
and delivery counts and returns a nonzero exit status on a missed target.
For the checked-in results, run these commands from the project root.

```sh
python3 bench/score.py --candidate offset bench/offset.csv
python3 bench/score.py bench/cpu.csv
```

## amd64 build sensitivity

A [separate repeat](amd64.csv) of the 42.112 Mbps, eight-viewer case
compared the portable binary with GOAMD64=v3 on the same EPYC VM. Use a
host that exposes the full v3 instruction set for this optional check.

```sh
(cd "$project" && GOAMD64=v3 go build -o "$work/v3" .)
compare --servers msd opt v3 --rate 4000
```

| Build | CPU ms/s | P99 ms |
| --- | ---: | ---: |
| msd_lite | 24.956 | 20.936 |
| amd64 v1 | 19.619 | 18.985 |
| amd64 v3 | 19.952 | 19.086 |

All 1,152,000 deliveries passed. Both Go builds cleared 20% in this
repeat, but the same portable build saved only 10.7% in the second sweep.
The target is not stable across runs. The small difference between builds
does not justify raising the instruction set requirement. Test both on
an actual N100 before selecting a specialized build.
