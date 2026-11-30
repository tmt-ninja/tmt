import hashlib, json, os, platform, shutil, subprocess, sys, tempfile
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
with (root/'driver-calls').open('a') as calls:
    calls.write(op+'\n')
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

    def doc(binary,*args,status=0,in_host=False,caller_env=None):
        run_env = dict(env)
        if in_host:
            run_env['FAKE_PANE_ID'] = 'f1'
        run_env.update(caller_env or {})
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

    # Native companion receipts admit metadata only. File trust is rechecked
    # against the same recorded path, fingerprint and digest at each call.
    import uuid
    prefix = world/'prefix'
    release_id = str(uuid.uuid4())
    namespace = prefix/'lib'/'tmt'
    release = namespace/'releases'/release_id
    release.mkdir(parents=True)
    (prefix/'bin').mkdir()
    (namespace/'current').symlink_to(f'releases/{release_id}')
    companion = release/'tmt-driver-herdr'
    companion.write_text(fake.read_text()
                         .replace("name='fake'", "name='herdr'")
                         .replace("FAKE_PANE_ID", "HERDR_PANE_ID")
                         .replace("fake-", "herdr-")
                         .replace("'f{n}'", "'h{n}'")
                         .replace("'f1'", "'h1'")
                         .replace("root = Path(__file__).parent.parent", f"root = Path({str(world)!r})"))
    companion.chmod(0o700)
    doc(native,'driver','install',str(companion),'--yes')
    registry = state/'drivers.json'
    approvals = json.loads(registry.read_text())
    herdr = next(record for record in approvals['drivers'] if record['name']=='herdr')
    herdr['source']='firstParty'
    registry.write_text(json.dumps(approvals))
    approved = registry.read_bytes()
    calls = world/'driver-calls'
    herdr_env = dict(HERDR_PANE_ID='h1')
    no_binary = calls.read_bytes()

    def assert_gap(report,host,reason,truncated=False):
        assert report['sources']==[dict(host=host,socket=None,
                                       status='unknown' if truncated else 'unsupported',reason=reason)],report
        assert report['candidates']==[] and report['truncated']==truncated,report

    assert_gap(compare('discover',caller_env=herdr_env),'herdr','driver_not_shipped')
    assert_gap(compare('discover','--host','herdr'),'herdr','driver_not_shipped')
    ambiguous=compare('discover',in_host=True,caller_env=herdr_env)
    assert ambiguous['truncated'] and not ambiguous['candidates']
    assert ambiguous['sources']==[dict(host=host,socket=None,status='unknown',reason='ambiguous_caller_host')
                                  for host in ('fake','herdr')],ambiguous
    registry.write_text('{invalid')
    assert_gap(compare('discover'),'tmux','driver_registry_unreadable',True)
    registry.write_bytes(approved)
    assert calls.read_bytes()==no_binary

    platform_target = dict(Darwin='apple-darwin', Linux='unknown-linux-musl')[platform.system()]
    arch = dict(arm64='aarch64',aarch64='aarch64',x86_64='x86_64')[platform.machine()]
    target = f'{arch}-{platform_target}'
    zero = '0'*64
    metadata = dict(schema_version=1,release_id=release_id,prefix=str(prefix),version='1.0.0',
                    channel='stable',pinned_version=None,archive=f'tmt-cli-{target}.tar.gz',
                    archive_sha256=zero,target=target,source='local-archive',
                    file_sha256={name:zero for name in ('tmt','LICENSE','NATIVE-INSTALL.md','THIRD-PARTY-NOTICES.txt')})
    receipt = release/'receipt.json'
    active = release/'tmt'
    shutil.copy2(native,active)
    receipt.write_text(json.dumps(metadata))
    assert_gap(normalized(doc(active,'discover',caller_env=herdr_env)),'herdr','driver_not_shipped')
    shutil.copy2(candidate,active)
    assert_gap(normalized(doc(active,'discover',caller_env=herdr_env)),'herdr','driver_not_shipped')

    metadata['file_sha256'][companion.name]=hashlib.sha256(companion.read_bytes()).hexdigest()[::-1]
    receipt.write_text(json.dumps(metadata))
    for binary in (native,candidate):
        shutil.copy2(binary,active)
        assert_gap(normalized(doc(active,'discover',caller_env=herdr_env)),'herdr','driver_approval_outdated')
    assert calls.read_bytes()==no_binary
    metadata['file_sha256'][companion.name]=herdr['digest']
    receipt.write_text(json.dumps(metadata))
    proof=[]
    for binary in (native,candidate):
        shutil.copy2(binary,active)
        proof.append(normalized(doc(active,'discover','--host','herdr','--socket',socket)))
    assert proof[0]==proof[1] and proof[0]['sources'][0]['status']=='ok',proof
    assert registry.read_bytes()==approved
    print('managed approval gaps, ambiguity and active receipt admission match native')
finally:
    shutil.rmtree(world)
