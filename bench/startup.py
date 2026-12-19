"""Compare cold and prejoined channel startup on Linux loopback."""
import concurrent.futures as cf
import http.client
import socket
import statistics
import struct
import subprocess
import threading
import time

HOST = '127.0.0.1'
GROUP = ('239.255.73.151', 24152)
ADDR = '%s:%d' % GROUP
URL = '/rtp/' + ADDR
PORT = 14432
FLAGS = ['-batch', '75ms', '-adaptive', '-sendfile']
CASES = [('main', []), ('opt', []), ('opt', ['-prejoin', 'rtp://' + ADDR])]


def feed(data, start, done):
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        sock.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_IF, socket.inet_aton(HOST))
        for pos in range(0, len(data), 1316):
            if done.is_set():
                return
            time.sleep(max(0, start + pos / 500000 - time.monotonic()))
            header = struct.pack('!BBHII', 128, 33, pos // 1316 % 65536, pos * 90000 // 500000, 42)
            sock.sendto(header + data[pos:pos + 1316], GROUP)


def measure(port, video):
    start = time.monotonic()
    if video:
        result = subprocess.run([
            'ffmpeg', '-loglevel', 'quiet', '-threads', '1', '-probesize', '32768',
            '-analyzeduration', '100000', '-i', f'http://{HOST}:{port}{URL}',
            '-an', '-frames:v', '1', '-f', 'rawvideo', '-pix_fmt', 'gray',
            '-threads', '1', 'pipe:1',
        ], check=True, stdout=subprocess.PIPE, timeout=5)
        if len(result.stdout) != 320 * 240:
            raise ValueError('missing first frame')
    else:
        conn = http.client.HTTPConnection(HOST, port, timeout=4)
        try:
            conn.request('GET', URL)
            with conn.getresponse() as resp:
                if resp.status != 200 or resp.read(1) != b'\x47':
                    raise ValueError('missing TS sync byte')
        finally:
            conn.close()
    return round((time.monotonic() - start) * 1000, 1)


def main():
    data = subprocess.check_output([
        'ffmpeg', '-loglevel', 'error', '-f', 'lavfi', '-i', 'testsrc2=size=320x240:rate=25',
        '-t', '23', '-c:v', 'libx264', '-preset', 'ultrafast', '-g', '50', '-sc_threshold', '0',
        '-bf', '0', '-muxrate', '4M', '-f', 'mpegts', 'pipe:1',
    ])
    procs = []
    done = threading.Event()
    try:
        for i, (binary, options) in enumerate(CASES):
            procs.append(subprocess.Popen([
                './' + binary, '-listen', f'{HOST}:{PORT+i}', '-interface', 'lo', *FLAGS, *options,
            ]))
        time.sleep(.3)
        if any(p.poll() is not None for p in procs):
            raise RuntimeError('relay failed to start')
        start = time.monotonic()
        threading.Thread(target=feed, args=(data, start, done), daemon=True).start()
        print('metric offset_s main_ms cold_ms prejoined_ms')
        with cf.ThreadPoolExecutor(len(CASES)) as workers:
            for video, offsets in [(False, [3 + i * .1 for i in range(10)]),
                                   (True, [4.2, 6.6, 9.1, 11.6, 14.3, 16.6, 19.1])]:
                rows = []
                for offset in offsets:
                    time.sleep(max(0, start + offset - time.monotonic()))
                    ports = range(PORT, PORT + len(CASES))
                    rows.append(list(workers.map(lambda port: measure(port, video), ports)))
                    print('frame' if video else 'byte', offset, *rows[-1], flush=True)
                print('median ms', *[round(statistics.median(v), 2) for v in zip(*rows)])
    finally:
        done.set()
        for p in procs:
            p.terminate()
            p.wait()


if __name__ == '__main__':
    main()
