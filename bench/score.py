"""Check relay CPU and latency against msd_lite for each load in one sweep."""
import argparse
from collections import defaultdict
import csv
from statistics import median


def score(paths, candidate, repeats):
    loads = defaultdict(lambda: defaultdict(list))
    for path in paths:
        with open(path, newline='') as source:
            for row in csv.DictReader(source):
                server = row['server']
                if server not in ('msd', candidate):
                    continue
                key = tuple(int(row[k]) for k in ('viewers', 'bytes', 'pps', 'seconds'))
                viewers, size, rate, seconds = key
                key = (row.get("protocol", "udp"), *key)
                if int(row['packets']) != viewers * rate * seconds:
                    raise ValueError(f'{path}: incomplete packet count for {server} {key}')
                loads[key][server].append((float(row['cpu_ms_per_s']), float(row['p99_ms'])))
    if not loads:
        raise ValueError('no matching samples')
    print('protocol viewers bytes pps seconds msd_cpu go_cpu msd_p99 go_p99 savings target')
    passed = True
    for key, runs in loads.items():
        if any(len(runs[name]) != repeats for name in ('msd', candidate)):
            raise ValueError(f'expected {repeats} runs per server for {key}')
        cpu, delay = map(median, zip(*runs[candidate]))
        base, budget = map(median, zip(*runs['msd']))
        if min(base, cpu, delay, budget) <= 0:
            raise ValueError(f'invalid measurement for {key}')
        success = cpu <= 0.8 * base and delay <= budget
        print(*key, base, cpu, budget, delay, f'{1 - cpu / base:.1%}', 'pass' if success else 'miss')
        passed &= success
    return passed


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('paths', nargs='+')
    candidates = ['main', 'offset', 'opt', 'v3', 'pgo-relay', 'main-fixed', 'opt-fixed', 'opt-17ms']
    parser.add_argument('--candidate', choices=candidates, default='opt')
    parser.add_argument('--repeat', type=int, default=3)
    args = parser.parse_args()
    raise SystemExit(0 if score(args.paths, args.candidate, args.repeat) else 1)
