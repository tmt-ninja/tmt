import json
import sqlite3
import subprocess
import sys
import tempfile
import time
from pathlib import Path

# Pass the main-derived Rust binary and the candidate nativecompat Go binary.
native, candidate = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
private_tmp = '/private/tmp' if Path('/private/tmp').is_dir() else None
direct = 'req_a062a0a1-b7c4-4f16-a2a2-aa3dd1410001'
linked = 'req_a062a0a1-b7c4-4f16-a2a2-aa3dd1410002'
other = 'req_a062a0a1-b7c4-4f16-a2a2-aa3dd1410003'
member = 'a062a0a1-b7c4-4f16-a2a2-aa3dd1410004'
at = int(time.time()*1000)-20000
answer = 'answer 🐈' * 90

with tempfile.TemporaryDirectory(prefix='g2kept.', dir=private_tmp) as tmp:
    temp = Path(tmp)
    def prepare(name):
        world=temp/name
        for folder in ('home','state','xdg','mux'):
            (world/folder).mkdir(parents=True,mode=0o700)
        (world/'state'/'config.json').write_text('{"user":{"name":"Fixture"}}')
        return world
    def api(world,binary,op,data,identity=None):
        env=dict(HOME=str(world/'home'),TMT_HOME=str(world/'state'),TMUX_TMPDIR=str(world/'mux'),
                 XDG_CONFIG_HOME=str(world/'xdg'),PATH='/usr/bin:/bin',LANG='en_US.UTF-8',GOMAXPROCS='3')
        request = dict(version=1, operation=op, input=data)
        if identity is not None:
            request['identity'] = identity
        proc=subprocess.run([str(binary),'api'],cwd=world,env=env,
             input=json.dumps(request),text=True,timeout=8,capture_output=True)
        return proc.returncode,json.loads(proc.stdout)
    rust=prepare('rust')
    go=prepare('go')
    owner=api(rust,native,'user.identity',{})[1]['identityId']
    dbpath=rust/'state'/'tmt.db'
    with sqlite3.connect(dbpath) as db:
        db.execute("INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at) VALUES(?,'worker','worker','saved','1000','1000')",(member,))
        for key, attempt, marked_owner, sequence in ((direct,'direct',owner,1),(linked,'linked',owner,1),(other,'other',member,None)):
            db.execute("""
                INSERT INTO request_attempts(attempt_id,request_id,route_kind,recipient_identity_id,
                  originator_kind,originator_identity_id,wait_active,status,inject_preamble,
                  cadence_reserved,prepared_at_ms,expires_at_ms,retention_expires_at_ms,
                  response_submitted_at_ms,retention_days,keep_reply,kept_capture_sequence)
                VALUES (?,?,'inbox',?,'explicit',?,0,'sent',0,0,?,?,?,?,1,1,?)
                """,(attempt,key,member,marked_owner,at-500,at-1,at+500000,at,sequence))
        for key, attempt in ((direct,'direct'),(other,'other')):
            db.execute("""
               INSERT INTO request_responses(request_id,attempt_id,route_kind,route_recipient_identity_id,
                 body,body_bytes,submitted_at_ms,response_expires_at_ms)
               VALUES (?,?,'inbox',?,?,?,?,?)
            """,(key,attempt,member,answer,len(answer.encode()),at,at+1000))
        for seq, pinned in ((1,None),(2,owner)):
            capture='captured answer '+str(seq)
            db.execute("""
                INSERT INTO recent_responses(sequence,identity_id,text,ended_ms,provider,truncated,
                session_id,expires_ms,original_bytes,kept_owner_identity_id,ordinary_dropped)
                VALUES (?,?,?,?, 'pi',1,'fixture-session',?,?,?,1)
            """,(seq,member,capture,at,at+1000,len(capture)+10,pinned))
    with sqlite3.connect(dbpath) as src, sqlite3.connect(go/'state'/'tmt.db') as dst:
        src.backup(dst)
    def both(op,value,success=True,identity=None):
        lhs=api(rust,native,op,value,identity)
        rhs=api(go,candidate,op,value,identity)
        assert lhs==rhs and lhs[0]==(0 if success else 1), (op,value,lhs,rhs)
        return lhs[1]
    # keptReplies.add (#7071) on the same seeded world, before anything is removed.
    unknown='req_a062a0a1-b7c4-4f16-a2a2-aa3dd1410009'
    assert both('keptReplies.add',{'key':direct})['key']==direct  # already kept: unchanged item
    assert both('keptReplies.add',{'key':other},False)['error']['code']=='KEPT_REPLY_NOT_YOURS'
    assert both('keptReplies.add',{'key':unknown},False)['error']['code']=='KEPT_REPLY_NOT_FOUND'
    assert both('keptReplies.add',{'key':'rsp_9'},False)['error']['code']=='KEPT_REPLY_NOT_FOUND'
    assert both('keptReplies.add',{'key':'rsp_01'},False)['error']['code']=='API_INPUT_INVALID'
    assert both('keptReplies.add',[],False)['error']['code']=='API_INPUT_INVALID'
    assert both('keptReplies.remove',{'key':direct})=={'key':direct,'removed':True}
    again=both('keptReplies.add',{'key':direct})
    assert again['source']=='request' and again['excerpt']==answer[:160], again
    assert both('keptReplies.remove',{'key':'rsp_2'})=={'key':'rsp_2','removed':True}
    for world in (rust,go):
        with sqlite3.connect(world/'state'/'tmt.db') as db:
            db.execute("INSERT INTO recent_responses(sequence,identity_id,text,ended_ms,provider,truncated,session_id,expires_ms,original_bytes,ordinary_dropped) VALUES (7,?,'terminal final',?,'pi',0,'fixture-session',?,14,0)",(member,at,at+600000))
    term=both('keptReplies.add',{'key':'rsp_7'})
    assert term['source']=='terminal' and term['key']=='rsp_7', term
    for world in (rust,go):
        with sqlite3.connect(world/'state'/'tmt.db') as db:
            assert db.execute('SELECT kept_owner_identity_id FROM recent_responses WHERE sequence=7').fetchone()==(owner,)
    assert both('keptReplies.list',{})['items'][0]['key'] in ('rsp_7',direct)
print('Native keptReplies.add: already kept, not yours, missing, invalid, re-keep a request final and keep a direct terminal final.')
