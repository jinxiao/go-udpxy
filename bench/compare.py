"""Compare HTTP relays on Linux loopback. Run from the benchmark directory."""
import argparse
import csv
import glob
import http.client
import os
from pathlib import Path
import signal
import socket
import struct
import subprocess
import sys
import threading
import time

HOST = '127.0.0.1'
PORT = 14030
DEST = ('239.255.73.41', 24132)
GO = ['-listen', f'{HOST}:{PORT}', '-interface', 'lo']
SERVERS = {
    'msd': ['./build/src/msd_lite', '-c', str(Path('msd.conf').resolve())],
    'udpxy': ['./udpxy/chipmunk/udpxy', '-T', '-a', HOST, '-p', str(PORT),
              '-m', HOST, '-c', '128'],
    'base': ['./base', *GO],
    'shared': ['./shared', *GO, '-batch', '75ms'],
}
DEFAULT_SERVERS = list(SERVERS)
for binary in ("main", "offset", "opt", "v3", "pgo-relay", "train"):
    SERVERS[binary] = [f"./{binary}", *GO, "-batch", "75ms", "-adaptive", "-sendfile"]
for binary in ("main", "opt"):
    SERVERS[binary + "-fixed"] = [f"./{binary}", *GO, "-batch", "75ms", "-sendfile"]
SERVERS['opt-17ms'] = ['./opt', *GO, '-batch', '17ms', '-adaptive', '-sendfile']
PACKET = (b'\x47\x01\x01\x10' + b'\xff' * 184) * 7


def cpu_ns(pid):
    # Include every Go runtime thread and all udpxy worker processes.
    children = []
    for stat in Path('/proc').glob('[0-9]*/stat'):
        try:
            if int(stat.read_text().rsplit(')', 1)[1].split()[1]) == pid:
                children.append(stat.parent.name)
        except (PermissionError, FileNotFoundError):
            continue
    return sum(int(Path(file).read_text().split()[0])
               for proc in [pid, *children]
               for file in glob.glob(f'/proc/{proc}/task/*/schedstat'))


def receive(samples, last):
    conn = http.client.HTTPConnection(HOST, PORT, timeout=4)
    try:
        conn.request('GET', URL)
        response = conn.getresponse()
        if response.status != 200:
            raise RuntimeError(response.status)
        buf = bytearray()
        while True:
            data = response.read1(131072)
            if not data:
                return
            now = time.monotonic_ns()
            buf.extend(data)
            size = len(buf) // len(PACKET) * len(PACKET)
            for offset in range(0, size, len(PACKET)):
                if not buf.startswith(PACKET[:4], offset) or not buf.startswith(TAIL, offset + 20):
                    raise ValueError('corrupt or unaligned transport stream')
                seq, sent = struct.unpack_from('!QQ', buf, offset + 4)
                samples.append((seq, now - sent))
                if seq >= last:
                    response.close()
                    return
            del buf[:size]
    finally:
        conn.close()


def run(name, viewers, seconds, rate):
    proc = subprocess.Popen(['taskset', '-c', str(args.cpu), *SERVERS[name]], start_new_session=True, stderr=sys.stderr)
    try:
        time.sleep(.3)
        if proc.poll() is not None:
            raise RuntimeError(f'{name} failed to start')
        streams = [[] for _ in range(viewers)]
        threads = [threading.Thread(target=receive, args=(s, rate * (seconds + 1))) for s in streams]
        for thread in threads:
            thread.start()
        time.sleep(.3)
        start = time.monotonic_ns()
        first, last = rate, rate * (seconds + 1)
        packet = bytearray(PACKET)
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as out:
            out.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_IF, socket.inet_aton(HOST))
            for i in range(last + rate):
                if i == first:
                    before = cpu_ns(proc.pid)
                    begin = time.monotonic()
                if i == last:
                    cpu = cpu_ns(proc.pid) - before
                    elapsed = time.monotonic() - begin
                    if abs(elapsed - seconds) > seconds * 0.02:
                        raise RuntimeError("sender missed target rate")
                delay = start + i * 10**9 // rate - time.monotonic_ns()
                if delay > 0:
                    time.sleep(delay / 10**9)
                struct.pack_into('!QQ', packet, 4, i, time.monotonic_ns())
                if args.protocol == 'rtp':
                    header = struct.pack('!BBHII', 128, 33, i % 65536, (i * 90000 // rate) % 2**32, 42)
                    out.sendto(header + packet, DEST)
                else:
                    out.sendto(packet, DEST)
    finally:
        if proc.poll() is None:
            os.killpg(proc.pid, signal.SIGTERM)
        code = proc.wait(timeout=5)
        if name == 'train' and code:
            raise RuntimeError(f'profile collection failed with exit status {code}')
    for thread in threads:
        thread.join()
    delays = []
    for stream in streams:
        measured = [(i, d) for i, d in stream if first <= i < last]
        if [i for i, _ in measured] != list(range(first, last)):
            raise RuntimeError(f'{name}: sequence mismatch ({len(measured)}/{last-first})')
        delays.extend(d for _, d in measured)
    delays.sort()
    return [name, viewers, len(PACKET), rate, seconds, round(cpu / elapsed / 1e6, 3),
            round(delays[len(delays) * 99 // 100] / 1e6, 3), len(delays), args.protocol]


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--cpu', type=int, default=min(os.sched_getaffinity(0)))
    parser.add_argument('--servers', nargs='+', default=DEFAULT_SERVERS, choices=SERVERS)
    parser.add_argument('--viewers', type=int, nargs='+', default=[8])
    parser.add_argument('--seconds', type=int, default=5)
    parser.add_argument("--ts", type=int, default=7, choices=range(1,8))
    parser.add_argument('--rate', type=int, default=1000)
    parser.add_argument('--repeat', type=int, default=3)
    parser.add_argument('--protocol', choices=['udp', 'rtp'], default='udp')
    args = parser.parse_args()
    URL = '/%s/%s:%d' % (args.protocol, *DEST)
    writer = csv.writer(sys.stdout, lineterminator='\n')
    writer.writerow(['server', 'viewers', 'bytes', 'pps', 'seconds', 'cpu_ms_per_s', 'p99_ms', 'packets', 'protocol'])
    PACKET = PACKET[:188 * args.ts]
    TAIL = PACKET[20:]
    for trial in range(args.repeat):
        shift = trial % len(args.servers)
        for n in args.viewers:
            for server in args.servers[shift:] + args.servers[:shift]:
                writer.writerow(run(server, n, args.seconds, args.rate))
                sys.stdout.flush()
