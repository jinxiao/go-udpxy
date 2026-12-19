# Same-channel relay comparison

See [the matched-latency CPU comparison](cpu.md) for the adaptive sendfile path,
per-viewer delivery checks and Intel N100 test instructions.

This Linux microbenchmark answers a narrow question. How much server CPU
does it take to deliver the same raw multicast payload to eight local HTTP
viewers, and how long do those bytes wait? It does not measure decoder
startup, Wi-Fi, a real ISP, peak throughput or the performance of many
different channels.

## Design

- [udpxy](https://github.com/pcherenkov/udpxy/blob/b111bce39851e8917b670a75d0d952425f102bd0/chipmunk/udpxy.c#L724)
  forks a worker per viewer. Its default one-message forwarding favors latency.
- [msd_lite](https://github.com/rozhuk-im/msd_lite/blob/4543cb88e138af872b4aa57fcefc218149cde108/src/stream_sys.c#L759-L943)
  groups viewers, writes into a ring and supports sendfile. Its sample
  configuration has a 48 KiB receive watermark and a 64 KiB send threshold.
- The Go baseline reads and flushes every packet per viewer. Shared mode
  samples one nonblocking socket per channel on a timer and distributes
  immutable blocks from a pool. The timer trades latency for fewer wakeups.
  At a different source bitrate, the same timer and byte-based watermarks
  can give very different delays.

## Reproduce

Use Linux with multicast on lo, Go, GCC, make, CMake, taskset, Python 3,
readable /proc scheduler statistics and a free 127.0.0.1:14030. Start in
the project root. Build external projects separately. The benchmark
does not download or run third-party code automatically.

```sh
set -eu
project=$PWD
work=$(mktemp -d)
go build -o "$work/shared" .
mkdir "$work/old"
git archive 819b6902 | tar -x -C "$work/old"
(cd "$work/old" && go build -buildvcs=false -o "$work/base" .)
cd "$work"
git clone https://github.com/pcherenkov/udpxy.git
git -C udpxy checkout b111bce39851e8917b670a75d0d952425f102bd0
make -C udpxy/chipmunk -j4
git clone https://github.com/rozhuk-im/msd_lite.git
git -C msd_lite checkout 4543cb88e138af872b4aa57fcefc218149cde108
git -C msd_lite submodule update --init --recursive
cmake -S msd_lite -B build -DCMAKE_BUILD_TYPE=Release
cmake --build build -j4
sed -e 's/vlan777/lo/g;s/0\.0\.0\.0:7088/127.0.0.1:14030/g;/\[::\]:7088/d;s/<fBindToCPU>yes/<fBindToCPU>no/;/<congestionControl>/d' msd_lite/conf/msd_lite.conf > msd.conf
python3 "$project/bench/compare.py" --seconds 4 > primary.csv
python3 "$project/bench/compare.py" --seconds 4 --rate 7000 --ts 1 --servers shared msd > ts.csv
python3 "$project/bench/compare.py" --seconds 4 --rate 4000 --servers shared msd > uhd.csv
```

The script pins each server in turn to the same logical CPU. It leaves the
load generator and clients unpinned. Each datagram contains one or seven
188-byte TS-shaped packets with a sequence number and monotonic timestamp.
The stream is synthetic and contains no playable media. Each trial has a
one-second warmup and a one-second tail. A missing, reordered or repeated
sequence in the measurement window fails the run. CPU is the delta of
Linux schedstat runtime across server threads and live child workers,
divided by elapsed wall time. P99 is measured from just before UDP send
until the Python HTTP client reads the complete datagram. It includes
client scheduling. The harness rotates server order and rejects trials
that miss the requested rate by more than 2%. Use longer runs for sizing.

## Measurements

Linux 6.18.64, AMD EPYC 9V74 cloud VM, one logical CPU per server,
Go 1.27.5, udpxy 1.0-25.2, msd_lite 1.11.0. The table gives the median
of three runs per configuration from [results.csv](results.csv). Each
run used eight simultaneous viewers on the same channel, renewal disabled.
CPU ms/s is server CPU time per wall second (1000 represents one full
logical CPU). Lower values are better in both columns.

| UDP bytes | Packets/s | Server | CPU ms/s | P99 ms |
| ---: | ---: | --- | ---: | ---: |
| 1316 | 1000 | udpxy | 93.456 | 1.386 |
| 1316 | 1000 | Go baseline | 127.487 | 1.253 |
| 1316 | 1000 | msd_lite | 10.972 | 83.053 |
| 1316 | 1000 | Go shared 75 ms | 11.584 | 74.967 |
| 188 | 7000 | msd_lite | 21.374 | 81.631 |
| 188 | 7000 | Go shared 75 ms | 14.636 | 75.529 |
| 1316 | 4000 | msd_lite | 26.788 | 21.026 |
| 1316 | 4000 | Go shared 75 ms | 20.551 | 75.380 |

At 10.528 Mbps with 1316-byte datagrams, shared mode cut baseline CPU
by 91% at the cost of extra latency. It used 5.6% more CPU than msd_lite,
a small difference on a cloud VM. At the same bitrate with 188-byte
datagrams it used 31.5% less CPU than msd_lite with lower P99. At
42.112 Mbps the fixed 75 ms interval saved 23.3% CPU compared with
msd_lite but added about 54 ms to P99. The byte-based thresholds fill
faster at higher bitrates. All measured packet sequences were intact.
These short loopback trials do not establish a universal performance lead.

## Channel startup

Use Linux loopback, Python 3, and FFmpeg with libx264. Run from the project
root with TCP ports 14432–14434 and UDP port 24152 free.

```sh
project=$PWD
work=$(mktemp -d)
mkdir "$work/old"
git archive v0.2.0 | tar -x -C "$work/old"
(cd "$work/old" && CGO_ENABLED=0 go build -buildvcs=false -o "$work/main" .)
CGO_ENABLED=0 go build -o "$work/opt" .
(cd "$work" && python3 "$project/bench/startup.py")
```

The three processes receive the same 4 Mbps H.264 broadcast with a two-second
keyframe interval and use `-batch 75ms -adaptive -sendfile`. The third also
uses `-prejoin` with a 2.5-second history. Requests start at several offsets
in the keyframe cycle after the favorite has warmed up. The first byte is
measured with a new HTTP connection. Frame timing includes starting FFmpeg,
probing with a small analysis budget and decoding one 320×240 grayscale
frame. It excludes rendering, ISP join latency and TV application buffering.

Median times on an AMD EPYC 9V74 VM with Go 1.27.5:

| Measurement | v0.2.0 | On demand | Prejoined |
| --- | ---: | ---: | ---: |
| First TS byte, 10 requests | 11.05 ms | 4.20 ms | 0.90 ms |
| First frame, 7 requests | 1606.8 ms | 1583.9 ms | 91.6 ms |

The prejoined picture can be older than live. The on-demand reader still
waits for a decodable keyframe when joining mid-stream.
