#!/usr/bin/env python3
"""Make a locked HermesVPN Master DNS route file (.hvpn, mode masterdns) — separate from the
dnstt route (hermesvpn-hvpn.py). Server: MasterDnsVPN on aragorn, domain m.example.com.
Run as ubuntu.   hermesvpn-mdns.py make LABEL DAYS
"""
import base64, json, re, subprocess, sys, time
from pathlib import Path

H = Path('/home/ubuntu')
KEY = H / 'antifilter/.secrets/masterdns_key'
SEAL = H / 'winapp/tunnel/build/hvpn-seal'
OUT = H / 'hermesvpn/release/mdns'
DOMAIN = 'm.example.com'


def fail(msg):
    print(json.dumps({'ok': False, 'error': msg}, ensure_ascii=False)); sys.exit(1)


def main(a):
    if len(a) != 3 or a[0] != 'make':
        fail('usage')
    label = re.sub(r'[^a-z0-9]', '', a[1].lower())[:16] or 'customer'
    try:
        days = max(1, min(365, int(a[2])))
    except ValueError:
        fail('days')
    try:
        key = KEY.read_text().strip()
    except OSError:
        fail('کلید Master DNS پیدا نشد')
    exp = int(time.time()) + days * 86400
    rid = f'mdns-{label}-{time.strftime("%Y%m%d%H%M")}'
    title = 'Master DNS — تست صاحب' if label == 'owner' else 'HermesVPN — Master DNS'
    cfg = {'name': title, 'mode': 'masterdns',
           'mdns': {'domain': DOMAIN, 'key': key, 'method': 2}, 'expires': exp, 'id': rid}
    r = subprocess.run([str(SEAL)], input=json.dumps(cfg), capture_output=True, text=True, timeout=30)
    if r.returncode or not r.stdout.startswith('HVPN1'):
        fail('ساخت فایل ناموفق: ' + (r.stderr or '').strip()[:120])
    OUT.mkdir(parents=True, exist_ok=True)
    p = OUT / f'HermesVPN-MasterDNS-{label}.hvpn'
    p.write_text(r.stdout); p.chmod(0o640)
    link = 'hvpn://' + base64.urlsafe_b64encode(r.stdout.encode()).decode().rstrip('=')
    print(json.dumps({'ok': True, 'path': str(p), 'link': link, 'expires': exp, 'id': rid, 'name': label}, ensure_ascii=False))


if __name__ == '__main__':
    main(sys.argv[1:])
