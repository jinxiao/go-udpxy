# go-udpxy

An independent Go implementation of the udpxy multicast-to-HTTP proxy.
Licensed under the [MIT License](LICENSE).

## Linux releases

Download the x86_64 or arm64 archive and `checksums.txt` from
[GitHub Releases](https://github.com/jinxiao/go-udpxy/releases/latest).
Run `sha256sum --check --ignore-missing checksums.txt` in the download
directory before extracting the archive. Both binaries use `CGO_ENABLED=0`.

To publish a release, push a `vMAJOR.MINOR.PATCH` tag on a tested main
commit. GoReleaser packages the two Linux binaries separately with the MIT
license and README. Run `goreleaser release --snapshot --clean` locally to
preview the archives in `dist/` without publishing.

## Stream a channel

Build with Go 1.27.5 or later and run on a host that can receive the
multicast traffic. Replace `eth0` with the receiving interface or omit
`-interface` to use the system route.

```sh
go build -o go-udpxy .
./go-udpxy -listen 127.0.0.1:4022 -interface eth0 -idle 30s
```

Open this URL in a player such as VLC, or capture the stream with curl.

```sh
curl http://127.0.0.1:4022/udp/239.1.2.3:5000 -o channel.ts
```

For an IPTV entry such as `rtp://239.3.1.129:8008`, open
`http://127.0.0.1:4022/rtp/239.3.1.129:8008`. To convert an M3U file,
replace the loopback address below with the relay address reachable by
your player. Run the relay on a host with access to the multicast VLAN.

```sh
sed -E 's|^rtp://@?|http://127.0.0.1:4022/rtp/|; s|^udp://@?|http://127.0.0.1:4022/udp/|' channels.m3u > relay.m3u
```

- `/rtp/` extracts MPEG-TS from RTP v2 payload type 33 or dynamic types
  96–127. It checks the sync byte every 188 bytes and removes CSRCs,
  extensions and padding. Plain MPEG-TS is accepted before RTP detection
  for mislabeled channels. Invalid packets do not reset the idle timeout.
- `/udp/` forwards raw datagrams until it detects the same RTP format.
  After detection both routes discard malformed or non-TS datagrams.
  Both accept an optional `@` before the group address.

The relay forwards payloads in arrival order without jitter buffering or
retransmission. At stream close it logs sequence gaps and late or duplicate
RTP packets if observed. Gaps may include packets that arrived later.

By default each GET joins one IPv4 multicast group. HTTP returns 504 if
no usable data arrives before the idle timeout.
After streaming starts, an idle timeout ends the response. A client that
blocks a write for 10 seconds is disconnected.

The server has no authentication. Keep the default loopback listener or
restrict access to trusted clients. Linux is the tested platform.

## Share a channel on Linux

For multiple viewers watching the same channel, try the optional batching
mode. It works with membership renewal.

```sh
./go-udpxy -interface eth0 -batch 75ms -renew 2m
```

On Linux x86-64, shared mode uses `recvmmsg` to read up to 16 datagrams
per system call. Full-sized receive slots use about 1 MiB per concurrent
drain and are pooled across channels. If the syscall is unavailable or
blocked, the socket falls back to individual reads.

The default `-batch 0` forwards each datagram immediately. A positive
interval (1–100 ms, shorter than `-idle`) uses one UDP socket per route,
group and port. Each tick drains queued packets into shared blocks. HTTP/1
streams use close-delimited responses. Each viewer can queue eight blocks.
A full queue stops new deliveries to that viewer while other viewers continue.
The last viewer releases the socket unless the channel is prejoined. The idle timeout applies to the source
and is checked on batch ticks.

Use `-batch 75ms -adaptive` to set an upper bound instead of a fixed interval.
Each channel targets about 96 KiB per batch based on its observed bitrate.
The timer can shrink to 1 ms as bitrate increases. This favors lower latency
at high bitrates and may increase CPU usage. Scheduling and network delays
can still push end-to-end latency above the timer interval. Adaptive mode
uses one extra Linux timer descriptor per channel when available and falls
back to a Go ticker if the kernel or sandbox prevents timer use.

Larger intervals reduce wakeups but can add about one interval of latency.
New shared receivers check for initial packets every 2 ms or sooner for
the first 20 ms, then at most every 10 ms for the rest of the first
250 ms. The first payload ends this startup phase.
Linux may cap the requested 2 MiB receive buffer. Shorten the interval if
bursts overflow the socket queue. See the [benchmark](bench/README.md)
for measured CPU, packet delivery and latency tradeoffs.

### Open favorite channels faster

Getting the first HTTP bytes can take milliseconds while the player still
waits seconds for a keyframe. For a few frequently watched channels, use
`-prejoin` to receive them continuously and send a short burst of recent
data when a viewer connects. For example, to serve CCTV-1 over `/rtp/`:

```sh
./go-udpxy -interface eth0 -batch 75ms -adaptive -sendfile -renew 2m \
  -prejoin rtp://239.3.1.129:8008 -prebuffer 2500ms
```

Open `http://127.0.0.1:4022/rtp/239.3.1.129:8008` after the buffer fills.
Use the same route as the playlist. A `udp://` favorite serves `/udp/`.
Repeat `-prejoin` for additional groups. It requires a positive `-batch`.
The default is no prejoined channels.

- Each favorite consumes its full incoming bitrate even without viewers.
  Start with one and check your provider's simultaneous multicast limit.
  A stopped receiver retries after two seconds.
- `-prebuffer` defaults to 2.5 seconds and can add that much playback lag.
  Choose a window slightly longer than the keyframe interval. Set it to
  zero to keep membership without replay. The relay does not create or
  detect keyframes. A cold source or a player with a large buffer can
  still take seconds to show a picture.
- History holds up to 128 shared blocks per favorite, at most 32 MiB of
  payload storage plus up to 128 staged files with `-sendfile`. High rates
  or short batch intervals can reduce the available window. A gap over
  500 ms clears history. Viewers can temporarily retain older blocks while
  consuming the burst. The live queue returns to eight blocks after catch-up.

See the [first-frame benchmark](bench/README.md#channel-startup) to compare
the first byte and the first decoded picture on your hardware.

### Optional Linux sendfile

Add `-sendfile` to a shared stream to stage blocks of at least 32 KiB
once in an anonymous memory file. Plain HTTP/1 viewers can then use Linux
`sendfile` with independent offsets on the same descriptor. Small blocks,
other transports and systems without memfd use buffered writes. Each queued
block may retain one additional descriptor and up to 256 KiB of staging memory.
Benchmark on your target host before enabling this option.

## Periodic multicast renewal on Linux

If a channel starts normally but consistently stops after several minutes,
try renewing the multicast membership before the usual cutoff. For example,
if playback stops after four minutes, try two minutes first.

```sh
./go-udpxy -interface eth0 -renew 2m
# Equivalent udpxy-style option
./go-udpxy -interface eth0 -M 120
```

Use the IPTV-facing interface. Both flags accept seconds or a Go duration.
The default is zero (disabled), and the minimum positive interval is one
second. Non-Linux builds reject nonzero intervals. The relay leaves and
rejoins each group across all its viewers and ports on that interface,
keeping the HTTP connections open. Renewal does not reset the UDP idle
timeout. A failed rejoin closes the affected stream and logs the error.

A leave/join can briefly lose packets. Other processes subscribed to the
same group may prevent a fresh IGMP report. Check for IGMP queries and
reports on the IPTV interface with `tcpdump -ni eth0 igmp`, and compare
playback with renewal off and on for several cutoff periods. Check firewall
rules and IGMP snooping if reports are missing. This option does not renew
DHCP leases or IPTV authentication.

The [Beijing Unicom setup notes](https://github.com/wuwentao/bj-unicom-iptv/blob/main/iptv.md)
list [udpxy’s optional -M setting](https://github.com/pcherenkov/udpxy/blob/master/chipmunk/doc/en/udpxy.1).
A [separate field report](https://github.com/immortalwrt/immortalwrt/issues/971)
describes success with 120 seconds. No provider-wide interval has been
verified for Beijing Unicom.

## Development

Use the latest stable Go release (see [go.mod](go.mod)). Run these checks before submitting changes.

```sh
gofmt -l .
go vet ./...
go test -race ./...
go build ./...
```

## Contributing

Open an issue before starting any feature, bug investigation or fix. Include
the expected behavior and a way to verify it. Use English for issue and PR
titles, descriptions, commit messages and documentation.

Create a branch named `issue-<number>-<topic>`. Normally each PR closes
one issue. Put `Closes #123` on its own line in the PR description and
describe the change and test results. Explain any extra linked issues.
For stacked changes, retarget each PR to main after its prerequisite merges.

Use current stable releases of Go, dependencies and GitHub Actions. Check
upstream releases before updating pins and rerun the checks above.
