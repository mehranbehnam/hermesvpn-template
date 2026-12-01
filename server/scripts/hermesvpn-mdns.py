#!/usr/bin/env python3
"""Master DNS (MasterDnsVPN on aragorn, m.example.com) — separate from the dnstt route.
Every customer has an own SSH account on aragorn (group mdnstunnel, forwarding only), so access
can be cut at any time. Run as ubuntu.
  hermesvpn-mdns.py add NAME | make NAME DAYS | off NAME | on NAME | del NAME | list
NAME "owner" = the owner's own test account (created on first use).
"""
import base64, json, re, secrets, subprocess, sys, time
from pathlib import Path

H = Path('/home/ubuntu')
SEC = H / 'antifilter/.secrets'
KEY = SEC / 'masterdns_key'
USERS = SEC / 'mdns_users.json'
SEAL = H / 'winapp/tunnel/build/hvpn-seal'
OUT = H / 'hermesvpn/release/mdns'
DOMAIN = 'm.example.com'


def out(d):
    print(json.dumps(d, ensure_ascii=False)); sys.exit(0 if d.get('ok') else 1)


def fail(msg):
    out({'ok': False, 'error': msg})


def load():
    try:
        return json.loads(USERS.read_text())
    except (OSError, ValueError):
        return {}


def save(u):
    USERS.write_text(json.dumps(u, ensure_ascii=False, indent=1)); USERS.chmod(0o600)


def remote(cmd, inp=None):
    r = subprocess.run(['ssh', '-o', 'BatchMode=yes', '-o', 'ConnectTimeout=15', 'aragorn', cmd],
                       input=inp, capture_output=True, text=True, timeout=60)
    if r.returncode:
        fail('سرور aragorn: ' + (r.stderr or r.stdout).strip()[:150])
    return r.stdout


def clean(n):
    n = re.sub(r'[^a-z0-9]', '', (n or '').lower())
    n = re.sub(r'^[0-9]+', '', n)[:16]
    return n if re.fullmatch(r'[a-z][a-z0-9]{2,15}', n) else None


def add(name, u):
    if name in u:
        return u[name]
    user, pw = 'md' + name, secrets.token_urlsafe(18)
    remote(f'id {user} >/dev/null 2>&1 || sudo useradd -M -s /usr/sbin/nologin -G mdnstunnel {user}; sudo chpasswd',
           inp=f'{user}:{pw}\n')
    u[name] = {'user': user, 'pw': pw, 'status': 'active', 'created': int(time.time())}
    save(u)
    return u[name]


def main(a):
    if not a:
        fail('usage')
    cmd, u = a[0], load()
    if cmd == 'list':
        out({'ok': True, 'accounts': [{'name': k, 'status': v['status']} for k, v in sorted(u.items())]})
    name = 'owner' if len(a) > 1 and a[1] == 'owner' else clean(a[1] if len(a) > 1 else '')
    if not name:
        fail('اسم حساب نامعتبر است (حروف کوچک انگلیسی و عدد، ۳ تا ۱۶)')
    if cmd == 'add':
        add(name, u); out({'ok': True, 'name': name})
    if cmd == 'make':
        if name not in u:
            if name == 'owner':
                add(name, u)
            else:
                fail(f'حساب Master DNS «{name}» وجود ندارد؛ اول بسازش')
        acc = u[name]
        if acc['status'] != 'active':
            fail(f'حساب «{name}» قطع است؛ اول وصلش کن')
        try:
            days = max(1, min(365, int(a[2])))
        except (IndexError, ValueError):
            fail('days')
        exp = int(time.time()) + days * 86400
        rid = f'mdns-{name}-{time.strftime("%Y%m%d%H%M")}'
        title = 'Master DNS — تست صاحب' if name == 'owner' else 'HermesVPN — Master DNS'
        cfg = {'name': title, 'mode': 'masterdns', 'ssh': {'user': acc['user'], 'pass': acc['pw']},
               'mdns': {'domain': DOMAIN, 'key': KEY.read_text().strip(), 'method': 2}, 'expires': exp, 'id': rid}
        r = subprocess.run([str(SEAL)], input=json.dumps(cfg), capture_output=True, text=True, timeout=30)
        if r.returncode or not r.stdout.startswith('HVPN1'):
            fail('ساخت فایل ناموفق: ' + (r.stderr or '').strip()[:120])
        OUT.mkdir(parents=True, exist_ok=True)
        p = OUT / f'HermesVPN-MasterDNS-{name}.hvpn'
        p.write_text(r.stdout); p.chmod(0o640)
        link = 'hvpn://' + base64.urlsafe_b64encode(r.stdout.encode()).decode().rstrip('=')
        out({'ok': True, 'path': str(p), 'link': link, 'expires': exp, 'id': rid, 'name': name})
    if name not in u:
        fail(f'حساب «{name}» وجود ندارد')
    user = u[name]['user']
    if cmd == 'off':
        remote(f'sudo usermod -L -e 1 {user} && (sudo pkill -KILL -u {user} || true)')
        u[name]['status'] = 'disabled'; save(u); out({'ok': True, 'name': name, 'status': 'disabled'})
    if cmd == 'on':
        remote(f'sudo usermod -U -e "" {user}')
        u[name]['status'] = 'active'; save(u); out({'ok': True, 'name': name, 'status': 'active'})
    if cmd == 'del':
        remote(f'(sudo pkill -KILL -u {user} || true); sudo userdel {user} 2>/dev/null || true')
        u.pop(name); save(u); out({'ok': True, 'name': name, 'status': 'deleted'})
    fail('usage')


if __name__ == '__main__':
    main(sys.argv[1:])
