"""Run against a disposable loopback page. No signed-in browser or real media."""
import http.server
import json
import os
from pathlib import Path
import subprocess
import sys
import time
import tempfile
import threading
import unittest

HTML = b"""<h1>Files</h1>
<button onclick="dlg.showModal()">Select folder</button>
<dialog id="dlg"><input type="password"><button onclick="dlg.close();document.querySelector('output').innerText='Selected'">Dismiss</button></dialog>
<output>Empty</output>
<a href="example-app://open">Handoff</a>
<a target="_blank" href="/queue">Queue</a>
<button onclick="out.innerText='Saved '+(++n)">Save</button><output id="out"></output>
<a download href="/demo.txt">Download</a><script>let n=0;</script>"""

class Page(http.server.BaseHTTPRequestHandler):
    downloads = 0
    def do_GET(self):
        data = HTML
        self.send_response(200)
        if self.path == '/demo.txt':
            type(self).downloads += 1
            data = b'local test file'
            self.send_header('Content-Disposition', 'attachment; filename=demo.txt')
        else:
            self.send_header('Content-Type', 'text/html')
        self.send_header('Content-Length', str(len(data)))
        self.end_headers()
        self.wfile.write(data)
    def log_message(self,*args):
        pass

class Browser(unittest.TestCase):
    def test_handoff(self):
        Page.downloads = 0
        with tempfile.TemporaryDirectory() as d, http.server.ThreadingHTTPServer(('127.0.0.1',0),Page) as server:
            threading.Thread(target=server.serve_forever,daemon=True).start()
            url = 'http://127.0.0.1:%d' % server.server_port
            env = dict(os.environ, REINOR_BROWSER_DIR=d, REINOR_BROWSER_ORIGINS=url,
                       REINOR_BROWSER_HEADLESS='1',REINOR_CHROMIUM=os.getenv('REINOR_CHROMIUM',''))
            script=(Path(__file__).resolve().parents[1]/'internal/browser/driver.py').read_text()
            with subprocess.Popen([sys.executable,'-I','-u','-c',script], stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True,env=env) as p:
                def call(op,**kwargs):
                    p.stdin.write(json.dumps(dict(op=op,**kwargs))+'\n')
                    p.stdin.flush()
                    response=json.loads(p.stdout.readline())
                    print(op, response.get('status',response.get('error','ok')))
                    return response
                try:
                    s=call('open',request_id='open_test',url=url)
                    t=s['tab']
                    def click(name,view):
                        return call('click',tab=view['tab'],request_id='test_'+name.replace(' ','_'),state=view['state'],text=name)
                    dlg=click('Select folder',s)
                    self.assertTrue(dlg['login'] and dlg['modal'])
                    self.assertEqual(call('click',tab=t,request_id='stale_check',state=s['state'],text='Save')['error'],'STALE_STATE')
                    self.assertEqual(call('click',tab=t,request_id='modal_check',state=dlg['state'],text='Save')['error'],'MODAL_BLOCKED')
                    chosen=click('Dismiss',dlg)
                    self.assertFalse(chosen['modal'])
                    self.assertEqual(click('Handoff',chosen)['status'],'external_handoff')
                    click('Queue',chosen)
                    tabs=call('tabs')['tabs']
                    self.assertEqual(len(tabs),2)
                    other=next(x['tab'] for x in tabs if x['tab']!=t)
                    page=call('select',tab=other,request_id='select_queue')
                    # Retry while the first response is still unread. The driver must
                    # neither click twice nor accept a changed payload under this ID.
                    save = dict(op='click', tab=other, state=page['state'],
                                request_id='test_Save', text='Save')
                    p.stdin.write((json.dumps(save) + '\n') * 2)
                    p.stdin.flush()
                    p.stdout.readline()  # discard the first receipt
                    self.assertTrue(json.loads(p.stdout.readline())['duplicate'])
                    conflict = call('click', tab=other, request_id='test_Save',
                                    state=page['state'], text='Download')
                    self.assertEqual(conflict['error'], 'REQUEST_CONFLICT')
                    saved = call('observe', tab=other)
                    self.assertIn('Saved 1',[e['text'] for e in saved['elements']])
                    self.assertEqual(click('Download',saved)['status'],'download_started')
                    self.assertTrue(click('Download',saved)['duplicate'])
                    info=call('downloads')
                    for _ in range(50):
                        if info['downloads'] and info['downloads'][0]['state'] != 'started':
                            break
                        time.sleep(0.1)
                        info=call('downloads')
                    item,=info['downloads']
                    self.assertEqual(item['tab'],other)
                    self.assertTrue(item['verified'],item)
                    self.assertEqual((Path(d)/item['filename']).read_bytes(),b'local test file')
                    self.assertEqual(Page.downloads,1)
                    p.stdin.close()
                    self.assertEqual(p.wait(timeout=12), 0)
                    # The original tab is gone. The durable receipt must still win.
                    retry = dict(op='click', tab=other, state=saved['state'],
                                 request_id='test_Download', text='Download')
                    replay = subprocess.run(
                        [sys.executable, '-I', '-u', '-c', script],
                        input=json.dumps(retry) + '\n' + json.dumps({'op':'downloads'}) + '\n',
                        env=env, stdout=subprocess.PIPE, text=True, timeout=18, check=True)
                    receipt, listing = map(json.loads, replay.stdout.splitlines())
                    self.assertTrue(receipt['duplicate'])
                    self.assertEqual(receipt['status'], 'download_started')
                    self.assertEqual(listing['downloads'], info['downloads'])
                    self.assertEqual(Page.downloads, 1)
                finally:
                    p.stdin.close()
                    p.wait(timeout=12)
                    server.shutdown()

if __name__=='__main__':
    unittest.main()
