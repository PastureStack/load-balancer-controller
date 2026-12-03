"""Fail before compilation when the reviewed direct APK pins are unavailable."""
from pathlib import Path
import io
import re
import tarfile
import urllib.request


def requested(lock, dockerfile):
    pins = dict(re.findall(r"^(ALPINE_[A-Z0-9_]+)='([^']+)'$", lock, re.M))
    pairs = re.findall(r'"([a-z0-9.+-]+)=\$\{(ALPINE_[A-Z0-9_]+)\}"', dockerfile)
    if not pairs:
        raise ValueError('No locked APK dependencies found')
    return {(name, pins[key]) for name, key in pairs}


def verify(wanted, indexes):
    available = set()
    for index in indexes:
        for row in index.split('\n\n'):
            fields = dict(line.split(':', 1) for line in row.splitlines() if ':' in line)
            if 'P' in fields and 'V' in fields:
                available.add((fields['P'], fields['V']))
    missing = wanted - available
    if missing:
        raise ValueError('APK_PIN_UNAVAILABLE: ' + ', '.join(n + '=' + v for n, v in sorted(missing)))
    return len(wanted)


if __name__ == '__main__':
    root = Path(__file__).resolve().parent.parent
    package = root / 'package/haproxy'
    indexes = []
    for repository in ('main', 'community'):
        url = 'https://dl-cdn.alpinelinux.org/alpine/v3.24/' + repository + '/x86_64/APKINDEX.tar.gz'
        with urllib.request.urlopen(url, timeout=45) as response:
            archive = response.read(8 * 1024 * 1024 + 1)
        if len(archive) > 8 * 1024 * 1024:
            raise ValueError('APK index size exceeded')
        with tarfile.open(fileobj=io.BytesIO(archive), mode='r:gz') as tar:
            indexes.append(tar.extractfile('APKINDEX').read().decode('utf-8'))
    print('APK_PINS_AVAILABLE=' + str(verify(requested(
        (package / 'alpine-apk.lock').read_text(encoding='utf-8'),
        (package / 'Dockerfile').read_text(encoding='utf-8')), indexes)))
