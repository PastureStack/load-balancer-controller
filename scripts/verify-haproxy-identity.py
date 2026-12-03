"""Compare observed HAProxy identity with reviewed source pins, not itself."""
import json
from pathlib import Path
import re
import subprocess
import sys


def expected(lock):
    rows = [line.split('\t') for line in lock.splitlines() if line and not line.startswith('#')]
    result = {}
    for name in ('haproxy', 'aws-lc'):
        matches = [r for r in rows if len(r) == 6 and r[0] == 'archive' and r[1] == name]
        if len(matches) != 1 or not re.fullmatch(r'sha256:[a-f0-9]{64}', matches[0][4]):
            raise ValueError('Missing/ambiguous reviewed archive pin: ' + name)
        result[name] = {'version': matches[0][2], 'sha256': matches[0][4][7:]}
    return result


def verify(pins, labels, details, linkage):
    for name in ('haproxy', 'aws-lc'):
        if labels.get('org.pasturestack.' + name + '.version') != pins[name]['version']:
            raise ValueError(name + ' label differs from reviewed target')
        if labels.get('org.pasturestack.' + name + '.source-sha256') != pins[name]['sha256']:
            raise ValueError(name + ' source hash differs from reviewed target')
    hp = re.search(r'^HAProxy version ([^\s]+)', details, re.MULTILINE)
    if not hp or not re.fullmatch(re.escape(pins['haproxy']['version']) + r'(?:-[a-f0-9]+)?', hp[1]):
        raise ValueError('Executed HAProxy differs from reviewed target')
    if not re.search(r'\bAWS-LC ' + re.escape(pins['aws-lc']['version']) + r'(?![\w.])', details):
        raise ValueError('Executed TLS library differs from reviewed target')
    if not re.search(r'\bLua 5\.4\.8(?![\w.])', details):
        raise ValueError('Executed Lua differs from retained ABI/version')
    if re.search(r'lib(?:crypto|ssl)\.so|not found', linkage):
        raise ValueError('Unexpected dynamic TLS dependency')
    return {'haproxy': hp[1], 'awsLc': pins['aws-lc']['version'], 'lua': '5.4.8',
            'identityMatchedReviewedPins': True}


def main():
    image = sys.argv[1]
    service_version = sys.argv[2]
    pins = expected((Path(__file__).resolve().parent.parent / 'supply-chain.lock').read_text(encoding='utf-8'))
    def run(*args):
        return subprocess.check_output(['docker', *args], text=True, timeout=45)
    labels = json.loads(run('image', 'inspect', '--format', '{{json .Config.Labels}}', image))
    controller = run('run', '--rm', '--entrypoint', '/usr/bin/lb-controller', image, '--version')
    verify_service(service_version, labels, controller)
    details = run('run', '--rm', '--entrypoint', '/usr/sbin/haproxy', image, '-vv')
    linkage = run('run', '--rm', '--entrypoint', '/bin/sh', image, '-c', 'ldd /usr/sbin/haproxy')
    print(json.dumps(verify(pins, labels, details, linkage)))


def verify_service(version, labels, controller):
    if not version or labels.get('org.opencontainers.image.version') != version:
        raise ValueError('Service image label differs from expected release')
    if not re.search(r'(?<![\w.-])' + re.escape(version) + r'(?![\w.-])', controller):
        raise ValueError('Controller binary differs from expected release')


if __name__ == '__main__':
    main()
