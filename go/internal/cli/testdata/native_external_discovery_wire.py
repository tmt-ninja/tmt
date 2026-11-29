import json, os, shutil, subprocess, sys, tempfile
from pathlib import Path

native, candidate = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
world = Path(tempfile.mkdtemp(prefix='g3-ext-', dir='/tmp')).resolve()
try:
    state = world/'state'
    for name in ('state','home','xdg','tmux','claude','codex','gemini','work','bin'):
        (world/name).mkdir(mode=0o700)
    env = dict(HOME=str(world/'home'), XDG_CONFIG_HOME=str(world/'xdg'), TMT_HOME=str(state),
               TMUX_TMPDIR=str(world/'tmux'), CLAUDE_CONFIG_DIR=str(world/'claude'),
               CODEX_HOME=str(world/'codex'), GEMINI_CLI_HOME=str(world/'gemini'),
               PATH=str(world/'bin')+':/usr/bin:/bin', LANG='en_US.UTF-8')
    fake = world/'bin'/'tmt-driver-fake'
    socket = str(world/'external.sock')
    (world/'coords').write_text(json.dumps(dict(socket=socket,serverPid=os.getpid(),panePid=os.getpid())))
    fake.write_text('#!'+sys.executable+'\n'+r"""
import json, os, sys
from pathlib import Path

root = Path(__file__).parent.parent
coordinates = json.loads((root/'coords').read_text())
pane = 'fake-1'
op = sys.argv[-1]
q = json.load(sys.stdin)
assert os.environ.get('TMT_DRIVER_CALL') is not None
if op == 'capabilities':
    answer = dict(protocols=[1],kind='host',name='fake',version='0.0.0-test',
                  ops=['caller','server','resolve-target','snapshot','publish','clear','focus'],
                  paneId=dict(prefix='fake-'),target='f{n}',callerEnv=['FAKE_PANE_ID'])
elif op == 'caller':
    caller = q.get('env',{}).get('FAKE_PANE_ID')
    answer = {'pane':dict(id=pane,socket=coordinates['socket'],shellPid=coordinates['panePid'])
                     if caller == 'f1' else None}
elif op == 'server':
    assert q.get('socket') in (None,coordinates['socket'])
    answer = {'server':dict(socket=coordinates['socket'],pid=coordinates['serverPid'],startTime='opaque')}
elif op == 'resolve-target':
    answer = dict(paneId=pane if q.get('target')=='f1' else None)
else:
    assert q['socket'] == coordinates['socket']
    marker = root/'marker'
    if op == 'snapshot':
        assert q.get('panes') in (None, [pane])
        answer = {'panes':[dict(id=pane,target='f1',cwd=str(root/'work'),command='fixture',agentName='Ada',
                               panePid=coordinates['panePid'],suggestedName=None,
                               marker=json.loads(marker.read_text()) if marker.exists() else None)]}
    elif op == 'publish':
        assert q['paneId'] == pane and q['panePid'] == coordinates['panePid']
        marker.write_text(json.dumps(q['marker']))
        answer = {}
    elif op == 'clear':
        marker.unlink(missing_ok=True)
        answer = dict(cleared=True)
    else:
        assert q['paneId'] == pane and op == 'focus'
        with (root/'focus.log').open('a') as log:
            log.write(json.dumps(q)+'\n')
        answer = json.loads((root/'focus.answer').read_text()) if (root/'focus.answer').exists() else {}
print(json.dumps(dict(ok=answer)))
""")
    fake.chmod(0o700)

    def doc(binary,*args,status=0,in_host=False):
        run_env = dict(env)
        if in_host:
            run_env['FAKE_PANE_ID'] = 'f1'
        call = subprocess.run([binary,*args,'--json'],cwd=world/'work',env=run_env,
                              timeout=12,capture_output=True,text=True)
        assert call.returncode==status,(args,status,call)
        return json.loads(call.stdout)
    doc(native,'driver','install',str(fake),'--yes')
    database=state/'tmt.db'
    def normalized(d):
        d.pop('observedAtMs')
        return d
    def compare(*args,**kwargs):
        a=normalized(doc(native,*args,**kwargs))
        b=normalized(doc(candidate,*args,**kwargs))
        assert a==b,(args,a,b)
        return b
    options=('discover','--host','fake','--socket',socket)
    observed,=compare(*options)['candidates']
    assert observed['session'] is None and observed['window'] is None and observed['target']=='f1',observed
    assert observed['display']['agentName']=='Ada' and observed['identity'] is None,observed
    assert observed['state']=='unknown' and observed['adoptable'] and len(observed['expect'])==64,observed
    assert not database.exists() and not (world/'marker').exists()
    assert compare('discover','--host','fake',in_host=True)['candidates']==[observed]
    assert compare('discover',in_host=True)['candidates']==[observed]
    identity=doc(native,'identity','create','Worker')['identity']['id']
    doc(native,'add',observed['pane'],'--identity',identity,'--expect',observed['expect'],'--socket',socket)
    before=database.read_bytes(),(world/'marker').read_bytes()
    row,=compare(*options)['candidates']
    assert row['state']=='known' and row['identity']['id']==identity and row['server']['identity'],row
    assert before==(database.read_bytes(),(world/'marker').read_bytes())
    marker=world/'marker'
    marker.unlink()
    row,=compare(*options)['candidates']
    assert row['state']=='stale' and row['reason']=='stored_binding_stale' and row['expect'] is None,row
    assert compare('discover','--host','something-unknown')['sources'][0]['reason']=='driver_not_approved'
    print('external discovery matches native before binding, after binding, on stale evidence and unapproved host')
finally:
    shutil.rmtree(world)
