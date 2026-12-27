#!/bin/bash
# Run in the directory with msd.conf, build/src/msd_lite, main and opt.
set -eu
bench=$(cd -- "$(dirname -- "$0")" && pwd)
server=${SERVER_CPU:-0}
clients=${CLIENT_CPUS:-1-3}
repeat=${REPEAT:-3}
duration=${DURATION:-4}
results=$(mktemp -d ./sweep.XXXXXXXX)
echo "Writing measurements to $results"

record_host() {
    date -u
    grep -m1 'model name' /proc/cpuinfo || true
    grep '^Udp:' /proc/net/snmp || true
    for f in /proc/sys/net/core/rmem_max /sys/devices/system/cpu/cpu"$server"/cpufreq/scaling_{governor,cur_freq} \
        /sys/devices/system/cpu/cpu"$server"/thermal_throttle/*_throttle_count \
        /sys/class/powercap/intel-rapl:0/constraint_*_power_limit_uw /sys/class/thermal/thermal_zone*/{type,temp}
    do
        if [[ -r $f ]]; then
            echo "$f $(cat "$f")"
        fi
    done
}

compare() {
    local name=$1
    shift
    echo "Running $name"
    record_host >> "$results/host.log"
    taskset -c "$clients" python3 "$bench/compare.py" --cpu "$server" --seconds "$duration" \
        --repeat "$repeat" "$@" > "$results/$name.csv" 2> "$results/$name.log" || {
        tail "$results/$name.log" >&2
        exit 2
    }
}

rtp=(msd main opt)
if [[ ${PGO:-0} == 1 ]]; then
    sha256sum pgo-relay >> "$results/host.log"
    rtp+=(pgo-relay)
fi
uname -a > "$results/host.log"
echo "server=$server clients=$clients" >> "$results/host.log"
sha256sum build/src/msd_lite msd.conf main opt >> "$results/host.log"
compare rtp42 --protocol rtp --servers "${rtp[@]}" --rate 4000
compare udp10 --servers msd main opt --viewers 1 8 32
compare udp42 --servers msd main opt --rate 4000
compare small --servers msd main opt --ts 1 --rate 7000
compare rtp10 --protocol rtp --servers "${rtp[@]}"
compare fixed --servers msd main-fixed opt-fixed
record_host >> "$results/host.log"

status=0
python3 "$bench/score.py" --repeat "$repeat" "$results"/{udp10,udp42,small,rtp10,rtp42}.csv || status=1
python3 "$bench/score.py" --repeat "$repeat" --candidate opt-fixed "$results/fixed.csv" || status=1
exit "$status"
