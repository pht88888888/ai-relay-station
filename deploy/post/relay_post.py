"""Outbound-only, fixed-template worker. No arbitrary body, links or SMTP targets."""
import datetime
import hashlib
import http.client
import json
import os
import re
import smtplib
import sqlite3
import ssl
import time
from email.message import EmailMessage
from email.policy import SMTP
from email.utils import format_datetime
from pathlib import Path

ORIGIN = 'api.jiuling.cloud'
SENDER = 'noreply@xn--x0r804d.xyz'
DAILY_LIMIT = 500
PER_MINUTE_LIMIT = 20
ADDRESS = re.compile(r'[a-z0-9_+%=-]+(?:\.[a-z0-9_+%=-]+)*@[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*\.[a-z]{2,63}')
ALERT_RECIPIENT = 'pht88888888@qq.com'
BALANCE_PAYLOAD = re.compile(r'([a-z_]{1,20})\|(-?[0-9]{1,7}\.[0-9]{2,6})')
ALERT_NAMES = {'bingshan': '冰山主站', 'zhenghui': 'Zhenghui', 'claudex': 'Claudex', 'test': '测试上游'}


def message(job):
    target, code, uid, purpose = job['Email'], job['Code'], job['ID'], job.get('Purpose', 'register')
    if (len(target) > 200 or not ADDRESS.fullmatch(target) or len(target.split('@')[0]) > 64 or
            not re.fullmatch('[a-zA-Z0-9_-]{32}', uid) or purpose not in ('register', 'reset', 'balance')):
        raise ValueError('invalid job')
    if purpose in ('register', 'reset'):
        if not re.fullmatch('[0-9]{6}', code):
            raise ValueError('invalid job')
    else:
        if target.lower() != ALERT_RECIPIENT or not BALANCE_PAYLOAD.fullmatch(code):
            raise ValueError('invalid job')
    mail = EmailMessage(policy=SMTP)
    prefix = {'register': 'join', 'reset': 'reset', 'balance': 'balance'}[purpose]
    mail['Message-ID'] = f'<{prefix}.{uid}@xn--x0r804d.xyz>'
    mail['Date'] = format_datetime(datetime.datetime.now(datetime.timezone.utc))
    mail['From'] = f'啾灵中转 <{SENDER}>'
    mail['To'] = target
    mail['Auto-Submitted'] = 'auto-generated'
    mail['X-Auto-Response-Suppress'] = 'All'
    if purpose == 'register':
        mail['Subject'] = '【啾灵】注册邮箱验证码'
        body = (f'你正在注册啾灵中转账户。\n\n验证码：{code}\n\n'
                '10 分钟内有效，仅限本次注册。重新发送后请使用最新验证码。\n'
                '请勿向任何人透露验证码，啾灵工作人员不会向你索要。\n'
                '如果不是你本人申请，请忽略本邮件。')
    elif purpose == 'reset':
        mail['Subject'] = '【啾灵】重置密码验证码'
        body = (f'你正在重置啾灵中转账户的登录密码。\n\n验证码：{code}\n\n'
                '10 分钟内有效，仅限本次重置。重新发送后请使用最新验证码。\n'
                '请勿向任何人透露验证码，啾灵工作人员不会向你索要。\n'
                '如果不是你本人操作，请忽略本邮件。')
    else:
        m = BALANCE_PAYLOAD.fullmatch(code)
        provider, amount = m.group(1), float(m.group(2))
        name = ALERT_NAMES.get(provider)
        if not name:
            raise ValueError('invalid job')
        if provider == 'test':
            mail['Subject'] = '【啾灵】上游余额不足提醒（测试）'
        else:
            mail['Subject'] = '【啾灵】上游余额不足提醒'
        now = datetime.datetime.now(datetime.timezone(datetime.timedelta(hours=8))).strftime('%Y-%m-%d %H:%M:%S')
        body = (f'上游账号：{name}\n当前余额：${amount:.2f}\n'
                f'提醒阈值：$10.00\n时间：{now}（北京时间）\n\n'
                '余额已低于提醒阈值，请尽快充值，避免服务中断。\n'
                '这是一封自动发送的余额提醒。')
        if provider == 'test':
            body += '\n本次为测试邮件。'
    mail.set_content(body, cte='base64')
    return mail

def request(secret, route, body):
    conn = http.client.HTTPSConnection(ORIGIN, timeout=29, context=ssl.create_default_context())
    try:
        conn.request('POST', '/_relay_mail/' + route, json.dumps(body), headers={
            'Authorization': 'Bearer ' + secret, 'Content-Type': 'application/json', 'Connection': 'close'})
        resp = conn.getresponse()
        if resp.status == 204:
            return None
        if resp.status != 200 or route != 'pull':
            raise ValueError('unexpected response')
        raw = resp.read(2049)
        if len(raw) > 2048:
            raise ValueError('unexpected response')
        return json.loads(raw)
    finally:
        conn.close()


def reserve(db, job, now):
    # Independent host-side cap even if the web app is unavailable or compromised.
    if not now <= job['Deadline'] <= now + 20:
        return False
    with db:
        db.execute('DELETE FROM rate WHERE stamp<=?', (now - 86400,))
        if db.execute('SELECT count(*) FROM rate').fetchone()[0] >= DAILY_LIMIT:
            return False
        if db.execute('SELECT count(*) FROM rate WHERE stamp>?', (now - 60,)).fetchone()[0] >= PER_MINUTE_LIMIT:
            return False
        return db.execute('INSERT OR IGNORE INTO rate VALUES (?,?)',
                          (hashlib.sha256(job['ID'].encode()).hexdigest(), now)).rowcount == 1


def submit(db, job):
    msg = message(job)
    if not reserve(db, job, int(time.time())):
        return False
    with smtplib.SMTP('127.0.0.1', 25, timeout=5, local_hostname='localhost') as smtp:
        return not smtp.send_message(msg, from_addr=SENDER, to_addrs=[job['Email']])


def main():
    if os.geteuid() == 0 or os.environ.get('STATE_DIRECTORY') != '/var/lib/relay-post':
        raise SystemExit('dedicated unit required')
    token = (Path(os.environ['CREDENTIALS_DIRECTORY']) / 'relay-post').read_text('ascii').strip()
    if not re.fullmatch('[a-f0-9]{64}', token):
        raise SystemExit('missing credential')
    db = sqlite3.connect('/var/lib/relay-post/rate.db')
    db.execute('CREATE TABLE IF NOT EXISTS rate(job TEXT PRIMARY KEY, stamp INTEGER NOT NULL)')
    delay = 1
    while True:
        try:
            job = request(token, 'pull', {})
            delay = 1
            if job is None:
                time.sleep(1)
                continue
            try:
                accepted = submit(db, job)
            except Exception:
                accepted = False
            request(token, 'ack', {'id': job['ID'], 'accepted': accepted})
            print('template accepted by local MTA' if accepted else 'template submission unconfirmed', flush=True)
        except Exception:
            if delay == 1:
                print('mail bridge temporarily unavailable', flush=True)
            time.sleep(delay)
            delay = min(30, delay * 2)


if __name__ == '__main__':
    main()
