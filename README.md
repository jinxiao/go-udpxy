# go-udpxy

An independent Go implementation of the udpxy multicast-to-HTTP proxy.
Licensed under the [MIT License](LICENSE).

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

Each GET joins one IPv4 multicast group and forwards UDP payloads in
arrival order. HTTP returns 504 if no data arrives before the idle timeout.
After streaming starts, an idle timeout ends the response. A client that
blocks a write for 10 seconds is disconnected.

The server has no authentication. Keep the default loopback listener or
restrict access to trusted clients. Linux is the tested platform. This
first version supports raw UDP only. RTP header removal, the udpxy
status page and full CLI compatibility are outside its current scope.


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
