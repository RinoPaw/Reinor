"""One JSON object per line. No caller-provided code or debugging port."""
import hashlib
import json
import os
import re
import queue
import threading
import secrets
import shutil
import sqlite3
import sys
import time
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import sync_playwright, TimeoutError as PlaywrightTimeout

def digest(value):
    return hashlib.sha256(json.dumps(value, sort_keys=True).encode()).hexdigest()


def origin(url):
    u = urlsplit(url)
    if u.username is not None or u.password is not None or u.scheme not in ('http', 'https'):
        return None
    return u.scheme + '://' + u.netloc.lower()


class Session:
    def __init__(self, pw):
        self.root = Path(os.environ['REINOR_BROWSER_DIR'])
        self.root.mkdir(mode=0o700, exist_ok=True, parents=True)
        self.origins = set(os.environ['REINOR_BROWSER_ORIGINS'].split(','))
        self.db = sqlite3.connect(self.root / 'events.sqlite3', isolation_level=None)
        self.db.execute('CREATE TABLE IF NOT EXISTS actions(id TEXT PRIMARY KEY, fingerprint, ts, op, tab, status)')
        self.db.execute('CREATE TABLE IF NOT EXISTS downloads(id TEXT PRIMARY KEY, tab, name, state, size)')
        self.browser = pw.chromium.launch(headless=os.getenv('REINOR_BROWSER_HEADLESS') == '1',
                                          executable_path=os.getenv('REINOR_CHROMIUM') or None,
                                          downloads_path=str(self.root))
        self.ctx = self.browser.new_context(accept_downloads=True, service_workers='block')
        self.ctx.set_default_timeout(4500)
        self.ctx.route('**/*', lambda route: route.continue_() if self.allowed(route.request.url) else route.abort())
        self.tabs = {}
        self.selected = None
        self.db.execute("UPDATE downloads SET state='interrupted' WHERE state='started'")
        self.ctx.on('page', self.add)

    def allowed(self, url):
        return origin(url) in self.origins

    def add(self, page):
        if page in self.tabs.values():
            return
        key = secrets.token_hex(8)
        self.tabs[key] = page
        page.on('download', lambda d: self.download(key, d))
        page.on('close', lambda: self.tabs.pop(key, None))

    def download(self, tab, download):
        name = re.sub(r'[^a-zA-Z0-9_.-]', '_', download.suggested_filename)[:100]
        key = secrets.token_hex(10)
        path = self.root / (key + '-' + name)
        self.db.execute('INSERT INTO downloads VALUES(?,?,?,?,?)', (key, tab, path.name, 'started', 0))
        try:
            if not self.allowed(download.url) or shutil.disk_usage(self.root).free < 64 << 20:
                download.cancel()
                raise ValueError()
            download.save_as(path)
            state, size = 'completed', path.stat().st_size
        except Exception:
            state, size = 'failed', 0
        self.db.execute('UPDATE downloads SET state=?, size=? WHERE id=?', (state, size, key))

    def snapshot(self, page):
        if not self.allowed(page.url):
            return {'error': 'ORIGIN_DENIED'}
        view = page.evaluate("""() => {
          const shown = e => !!e.getClientRects().length && getComputedStyle(e).visibility === 'visible';
          const dlg = [...document.querySelectorAll('dialog[open],[role=dialog],[aria-modal=true]')].find(shown);
          const root = dlg || document;
          const login = [...root.querySelectorAll('input[type=password]')].some(shown);
          const elements = [...root.querySelectorAll('button,a,input,select,textarea,[role],[aria-label],h1,h2,output')]
           .filter(shown).slice(0,120).map(e => ({
             role:e.getAttribute('role') || e.tagName.toLowerCase(),
             text:e.matches('input,textarea,select,[contenteditable]') ? '' :
                  (e.innerText || e.getAttribute('aria-label') || '').trim().slice(0,120),
             selected:e.checked || e.getAttribute('aria-selected')==='true', disabled:!!e.disabled
           }));
          return {modal:!!dlg, login, elements};
        }""")
        view['tab'] = self.selected
        view['state'] = digest([page.url, view])
        return view

    def run(self, q):
        op = q['op']
        if op == 'tabs':
            return {'tabs': [{'tab': k, 'origin': origin(p.url), 'selected': k == self.selected}
                             for k, p in self.tabs.items() if self.allowed(p.url)]}
        if op == 'downloads':
            rows = self.db.execute('SELECT * FROM downloads ORDER BY rowid DESC LIMIT 100')
            return {'directory': str(self.root), 'free': shutil.disk_usage(self.root).free,
                    'downloads': [dict(id=k, tab=t, filename=n, state=s, bytes_received=b,
                                       total_bytes=b if s == 'completed' else None,
                                       verified=s == 'completed' and (self.root/n).is_file()
                                       and (self.root/n).stat().st_size == b) for k,t,n,s,b in rows]}
        if op in ('wait','observe'):
            return self.perform(q)
        if op not in ('open','select','close','click','fill'):
            return {'error':'BAD_OPERATION'}
        key = q.get('request_id', '')
        if not re.fullmatch('[a-zA-Z0-9_-]{8,80}', key):
            return {'error':'REQUEST_ID_REQUIRED'}
        fp = digest(q)
        existing = self.db.execute('SELECT fingerprint,status,tab FROM actions WHERE id=?', (key,)).fetchone()
        if existing:
            if existing[0] != fp:
                return {'error':'REQUEST_CONFLICT'}
            return {'duplicate': True, 'status': existing[1], 'tab': existing[2]}
        # Claim durably before dispatch. An interrupted action is never re-issued.
        self.db.execute('INSERT INTO actions VALUES(?,?,?,?,?,?)',
                        (key, fp, time.time(), op, q.get('tab'), 'unknown'))
        result = self.perform(q)
        self.db.execute('UPDATE actions SET status=?,tab=? WHERE id=?',
                        (result.get('error', result.get('status','done')), result.get('tab',q.get('tab')), key))
        return result

    def perform(self, q):
        op, tab = q['op'], q.get('tab')
        if op == 'open':
            if not self.allowed(q['url']):
                return {'error':'ORIGIN_DENIED'}
            page = self.ctx.new_page()
            self.add(page)
            page.goto(q['url'], wait_until='domcontentloaded')
            self.selected = next(k for k,p in self.tabs.items() if p == page)
            return self.snapshot(page)
        page = self.tabs.get(tab)
        if not page or not self.allowed(page.url):
            return {'error':'TAB_UNAVAILABLE'}
        if op == 'select':
            page.bring_to_front()
            self.selected = tab
        if tab != self.selected:
            return {'error':'SELECT_TAB_FIRST'}
        before = self.snapshot(page)
        if op in ('observe','select'):
            return before
        if op != 'wait' and q.get('state') != before.get('state'):
            return {'error':'STALE_STATE'}
        if op == 'close':
            page.close()
            return {'status':'closed'}
        if op == 'click' and before.get('login') and not q.get('text'):
            return {'error':'LOGIN_HANDOFF_REQUIRED'}
        if q.get('role'):
            node = page.get_by_role(q['role'], name=q.get('text') or None, exact=True)
        elif q.get('selector'):
            node = page.locator('css=' + q['selector'])
        elif q.get('text'):
            node = page.get_by_text(q['text'], exact=True)
        else:
            return {'error':'MISSING_SELECTOR'}
        if op == 'wait':
            node.wait_for(state='visible')
            return self.snapshot(page)
        if node.count()!=1 or not node.is_visible():
            return {'error':'TARGET_NOT_UNIQUE_OR_VISIBLE'}
        if before['modal'] and not node.evaluate("e=>!!e.closest('dialog[open],[role=dialog],[aria-modal=true]')"):
            return {'error':'MODAL_BLOCKED'}
        if node.evaluate("""e=>e.matches('input[type=password],input[type=file],[autocomplete*=password],[autocomplete=one-time-code]')"""):
            return {'error':'PRIVATE_FIELD'}
        if op == 'fill':
            if before.get('login'):
                return {'error':'LOGIN_HANDOFF_REQUIRED'}
            node.fill(q.get('value',''))
            return dict(self.snapshot(page), status='verified' if node.input_value()==q.get('value','') else 'unconfirmed')
        href = node.evaluate("e=>e.closest('a')?.href || ''")
        if href and not self.allowed(href):
            return {'status':'external_handoff' if not origin(href) else 'origin_denied', 'activated': False}
        if shutil.disk_usage(self.root).free < 64 << 20:
            return {'error':'LOW_DISK_SPACE'}
        count = self.db.execute('SELECT COUNT(*) FROM downloads').fetchone()[0]
        node.click()
        page.wait_for_timeout(250)
        after = self.snapshot(page)
        changed = self.db.execute('SELECT COUNT(*) FROM downloads').fetchone()[0] > count
        after['status'] = 'download_started' if changed else ('changed' if after.get('state')!=before.get('state') else 'unconfirmed')
        return after


if __name__ == '__main__':
    with sync_playwright() as pw:
        service = Session(pw)
        inbox = queue.Queue(maxsize=1)
        def listen():
            for line in sys.stdin:
                inbox.put(line)
            inbox.put(None)
        threading.Thread(target=listen, daemon=True).start()
        while True:
            try:
                line = inbox.get(timeout=0.1)
            except queue.Empty:
                # Pump Playwright callbacks between RPCs, including downloads.
                if service.ctx.pages:
                    service.ctx.pages[0].wait_for_timeout(50)
                continue
            if line is None:
                break
            try:
                reply = service.run(json.loads(line))
            except PlaywrightTimeout:
                reply = {'error':'TIMEOUT_OUTCOME_UNKNOWN'}
            except Exception:
                reply = {'error':'BROWSER_OPERATION_FAILED'}
            print(json.dumps(reply, ensure_ascii=True), flush=True)
        service.browser.close()
