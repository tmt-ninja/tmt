# The cron fake Core, copied from cron_service/test_support.rs and its jobs.rs port.
import json,sys,pathlib,fcntl,os,tempfile
p=pathlib.Path(__file__).parent
def save(m):
 fd,tmp=tempfile.mkstemp(dir=p)
 with os.fdopen(fd,'w') as f: json.dump(m,f)
 os.replace(tmp,p/'model.json')
guard=open(p/'model.lock','a+'); fcntl.flock(guard,fcntl.LOCK_EX)
m=json.loads((p/'model.json').read_text()); a=sys.argv[1:]
def fail(code):
 print(json.dumps({'error':{'code':code,'message':code}})); sys.exit(1)

def job_fail(code):
 save(m);fail(code)
# Public job-port fixture: data is retained under the existing per-test model lock.
def job_row(job,full=False):
 d=job['definition']; owner=d['ownerIdentityId']; room=d['squadRoomId']
 found=next((x for x in m['members'] if x['id']==owner and x['id'] not in m['retired']),None)
 available=found is not None and (room is None or (room==m['room'] and owner not in m['rosterWithout']))
 pause=job['manualPause']; schedule=d['schedule']; next_ms=None
 if available and pause is None and schedule['kind']=='every':
  step=schedule['seconds']*1000; anchor=schedule['anchorMs']; at=m.get('nowMs',100)
  next_ms=anchor+((at-anchor)//step+1)*step
 out={'jobId':job['id'],'displayId':job['displayId'],'revision':job['revision'],'legacy':job['legacy'],
  'target':{'squadRoomId':room,'identityId':owner if available else None,'identityName':found['name'] if available else None},
  'title':d.get('title'),'messagePreview':d['message'].encode()[:256].decode(errors='ignore'),'schedule':schedule,
  'state':'no_owner' if not available else ('paused' if pause else 'on'),'manualPause':pause,'heldSlot':None,
  'routine':'allow','nextRunAtMs':next_ms,'lastRun':None}
 if full: out['definition']=dict(d,pause=pause)
 return out
def job_preview(mutation,at=None):
 import hashlib
 kind=mutation['kind']; current=m.setdefault('jobs',{}).get(mutation.get('jobId'))
 if kind not in ['job.add','job.addSquad']:
  if current is None: job_fail('ORCH_JOB_NOT_FOUND')
  if current['revision']!=mutation['revision']: job_fail('ORCH_CONFLICT')
 out={'schemaVersion':1,'configurationRevision':m.get('jobConfigurationRevision',0),'previewAtMs':m.get('nowMs',100) if at is None else at,
  'mutation':mutation,'before':json.loads(json.dumps(current)),'requiresConsent':True}
 if kind=='job.addSquad':
  room=mutation['candidate']['squadRoomId']; out['proposedLegacy']={'roomId':room,'cronId':m.setdefault('jobCounters',{}).get(room,0)+1}
 out['previewDigest']=hashlib.sha256(json.dumps(out,sort_keys=True,separators=(',',':')).encode()).hexdigest()
 return out
# Core's job rule (core.JobStanding), as far as these tests need it.
def job_admit(q,mutation,current):
 who=q.get('identity') or (m['caller'] if m['caller'] is not None else (m.get('user') if m.get('callerKind','human')=='human' else None))
 def on_roster(id): return any(x['id']==id and id not in m['retired'] and id not in m['rosterWithout'] for x in m['members'])
 leads=[x for x in m['members'] if on_roster(x['id']) and x['metadata'].get('squad.product.lead.marker')=='true']
 before=current['definition'] if current else None
 kind=mutation['kind']; after=mutation.get('candidate')
 if after is None and kind!='job.rm': after=before
 if who is None: job_fail('ORCH_SENDER_UNKNOWN')
 name=next((x['name'] for x in m['members'] if x['id']==who),who)
 for state in [before,after]:
  if state is None: continue
  if who==m.get('user') or any(x['id']==who for x in leads): continue
  if state['ownerIdentityId']==who and on_roster(who): continue
  lead='the lead '+leads[0]['name'] if leads else 'the squad lead'
  words=name+' can change only its own jobs in product. The recorded user or '+lead+' can change this one.' if on_roster(who) else name+' is not in product. The recorded user or '+lead+' can change its jobs.'
  save(m); print(json.dumps({'error':{'code':'ORCH_JOB_NOT_PERMITTED','message':words}})); sys.exit(1)
def job_operation(q,op,i):
 assert not locked,'public jobs operation ran under Ops SQL writer'
 jobs=m.setdefault('jobs',{})
 if op=='orchestration.read':
  if i['view']=='job':
   job=jobs.get(i['jobId'])
   if job is None: job_fail('ORCH_JOB_NOT_FOUND')
   return {'schemaVersion':1,'job':job_row(job,True)}
  assert i['view']=='jobs'
  selected=[job for job in jobs.values() if not i.get('squadRoomId') or job['definition']['squadRoomId']==i['squadRoomId']]
  selected.sort(key=lambda job:int(job['displayId'][1:]))
  offset=int(i.get('cursor') or 0); page=selected[offset:offset+i['limit']]
  return {'schemaVersion':1,'jobs':[job_row(job) for job in page],'nextCursor':str(offset+len(page)) if offset+len(page)<len(selected) else None}
 if op=='orchestration.write':
  mutation=i['mutation']; preview=job_preview(mutation,i.get('previewAtMs'))
  if preview['previewAtMs']>m.get('nowMs',100):job_fail('ORCH_INPUT_INVALID')
  job_admit(q,mutation,jobs.get(mutation.get('jobId')))
  if i['phase']=='preview': return preview
  assert i['phase']=='apply' and i['consent'] is True
  if i['expectedConfigurationRevision']!=preview['configurationRevision'] or i['previewAtMs']!=preview['previewAtMs'] or i['previewDigest']!=preview['previewDigest']:job_fail('ORCH_CONFLICT')
  if m.get('jobApplyFailure'):job_fail(m['jobApplyFailure'])
  kind=mutation['kind']; current=jobs.get(mutation.get('jobId')); before=json.loads(json.dumps(current)); removed=False
  if kind in ['job.add','job.addSquad']:
   definition=mutation['candidate']; owner=definition['ownerIdentityId']
   if owner is not None and owner in m['retired']:job_fail('ORCH_JOB_NO_OWNER')
   import uuid
   number=m.get('jobLastNumber',0)+1; m['jobLastNumber']=number; id=str(uuid.uuid4())
   pause={'by':mutation['pausedBy'],'atMs':preview['previewAtMs']} if mutation.get('pausedBy') else None
   if owner is None and pause is None:pause={'by':'no owner','atMs':preview['previewAtMs']}
   legacy=preview.get('proposedLegacy')
   if legacy:m['jobCounters'][legacy['roomId']]=legacy['cronId']
   current={'id':id,'displayId':'j'+str(number),'revision':1,'definition':definition,'manualPause':pause,'legacy':legacy,'heldSlot':None};jobs[id]=current
  elif kind=='job.rm':del jobs[current['id']];removed=True
  elif kind=='job.pause':
   if current['manualPause'] is None:current['manualPause']={'by':mutation['by'],'atMs':preview['previewAtMs']}
  elif kind=='job.resume':
   if current['definition']['ownerIdentityId'] is None:job_fail('ORCH_JOB_NO_OWNER')
   current['manualPause']=None
  elif kind=='job.set':
   current['definition']=mutation['candidate']
   if current['definition']['ownerIdentityId'] is None and current['manualPause'] is None:current['manualPause']={'by':'no owner','atMs':preview['previewAtMs']}
  else:job_fail('API_INPUT_INVALID')
  changed=removed or current!=before
  if changed:
   if before is not None and not removed:current['revision']+=1
   m['jobConfigurationRevision']=m.get('jobConfigurationRevision',0)+1
  return {'schemaVersion':1,'requiresConsent':False,'configurationRevision':m.get('jobConfigurationRevision',0),'changed':changed,'removed':removed,'job':None if removed else current,'preview':preview}
 if op=='orchestration.job.hold':
  job=jobs.get(i['jobId'])
  if job is None:job_fail('ORCH_JOB_NOT_FOUND')
  if job['revision']!=i['revision']:job_fail('ORCH_CONFLICT')
  if m.get('jobApplyFailure'):job_fail(m['jobApplyFailure'])
  owner=job['definition']['ownerIdentityId']; clear=i.get('clearOwner',False)
  if owner is None or not (owner in m['retired'] or not clear and owner in m['rosterWithout']):job_fail('ORCH_JOB_OWNER_PRESENT')
  before=json.loads(json.dumps(job))
  if clear:job['definition']['ownerIdentityId']=None
  if job['manualPause'] is None:job['manualPause']={'by':i['pausedBy'],'atMs':m.get('nowMs',100)}
  if job!=before:
   job['revision']+=1;m['jobConfigurationRevision']=m.get('jobConfigurationRevision',0)+1
  return {'schemaVersion':1,'changed':job!=before,'job':job}
 if op=='orchestration.job.run':
  job=jobs.get(i['jobId'])
  if job is None:job_fail('ORCH_JOB_NOT_FOUND')
  if job['revision']!=i['revision']:job_fail('ORCH_CONFLICT')
  assert i['consent'] is True and i['manualOperationId']
  if m.get('dispatchRefusal'):job_fail(m['dispatchRefusal'])
  owner=job['definition']['ownerIdentityId']
  if owner is None or owner in m['retired'] or owner in m['rosterWithout']:job_fail('ORCH_JOB_NO_OWNER')
  operation=i['manualOperationId']; intent={'input':{'operationId':operation,'kind':'request','origin':'automation','recipientIds':[owner],'message':job['definition']['message']},'runInput':i,'identity':q.get('identity'),'originator':q.get('originator')}
  previous=m.setdefault('dispatches',{}).get(operation)
  if previous and previous['intent']!=intent:job_fail('DISPATCH_IDEMPOTENCY_CONFLICT')
  receipt=previous['receipt'] if previous else {'operationId':operation,'items':[{'recipientId':owner,'acceptance':'queued','requestId':'req_'+operation}]}
  if not previous:m['dispatches'][operation]={'intent':intent,'receipt':receipt};m.setdefault('wakes',[]).append(operation)
  if m.get('loseResponse'):m['loseResponse']=False;save(m);print('interrupted');sys.exit(0)
  return {'schemaVersion':1,'jobId':job['id'],'outcome':'accepted','created':previous is None,'runId':1,'dispatch':receipt}
 job_fail('API_INPUT_INVALID')

if a[0]=='api':
 q=json.load(sys.stdin); op=q['operation']; i=q['input']; locked=False
 if m.get('blockOn')==op:
  fcntl.flock(guard,fcntl.LOCK_UN)
  import signal
  (p/'blocked.pid').write_text(str(os.getpid()))
  signal.pause()
  fcntl.flock(guard,fcntl.LOCK_EX); m=json.loads((p/'model.json').read_text())
 old=m.get('oldCore') and (op=='orchestration.job.hold' or op=='orchestration.write' and 'identity' in q)
 if (p/'ops/ops.db').exists():
  import sqlite3
  try:
   probe=sqlite3.connect(str(p/'ops/ops.db'),timeout=0,isolation_level=None)
   probe.execute('BEGIN IMMEDIATE'); probe.execute('ROLLBACK'); probe.close()
  except sqlite3.OperationalError: locked=True
 m['calls'].append({'request':q,'locked':locked})
 if m.get('failOperation')==op: save(m); fail('STORAGE_UNAVAILABLE')
 if old: save(m); fail('API_INPUT_INVALID')
 if op=='storage.root': out={'dataRoot':str(p)}
 elif op=='capabilities': out={'operations':['orchestration.read','orchestration.write']+([] if m.get('oldCore') else ['orchestration.job.hold'])}
 elif op=='rooms.write':
  assert q.get('identity') or q.get('originator')=='anonymous'
  if m.get('roomWriteFailure'): save(m); fail(m['roomWriteFailure'])
  if i['roomId']!=m['room'] or i['room']['expectedRevision']!=m.get('roomRevision',1): save(m); fail('ROOM_REVISION_CONFLICT')
  m['roomName']=i['room']['name']; m['roomRevision']=m.get('roomRevision',1)+1
  out={'id':m['room'],'name':m['roomName'],'revision':m['roomRevision'],'retired':False,'memberIds':i['room']['memberIds']}
  if m.get('loseRoomWriteResponse'): save(m); print('interrupted'); sys.exit(0)
  if m.get('malformedRoomWriteResponse'): out={}
 elif op=='rooms.retire':
  assert q.get('originator')=='anonymous'
  if m.get('roomRmFailure'): save(m); fail(m['roomRmFailure'])
  if i['roomId']!=m['room'] or i['expectedRevision']!=m.get('roomRevision',1) or m.get('joinDuringRetire'):
   save(m); fail('ROOM_REVISION_CONFLICT')
  m['roomRetired']=True; m['roomRevision']=i['expectedRevision']+1
  out={'id':m['room'],'name':m.get('roomName','squad-product'),'revision':m['roomRevision'],'retired':True,'memberIds':[]}
 elif op=='orchestration.read' and i.get('view')=='overview': out=m.get('orchestrationOverview',{'members':[]})
 elif op=='rooms.roster':
  if i['room']==m['room']:
   ids=[x['id'] for x in m['members'] if x['id'] not in m['rosterWithout']]
   room={'id':m['room'],'name':m.get('roomName','squad-product'),'revision':m.get('roomRevision',1),'retired':False,'memberIds':ids}
  else:
   room=m.get('otherRooms',{}).get(i['room'])
   if room is None: save(m); fail('ROOM_NOT_FOUND')
   ids=room['memberIds']
  out={'room':room,'members':[x for x in m['members'] if x['id'] not in m['retired'] and x['id'] in ids]}
 elif op=='digest.checklist.read': out=m['heldPages'][str(i['after'])]
 elif op=='digest.checklist.dueNow': out=m['due']
 elif op=='digest.checklist.flush': out=m['flush']
 elif op=='user.person':
  user=next((x for x in m['members'] if x['id']==m.get('user') and x['id'] not in m['retired']),None)
  out={'person':{'identityId':user['id'],'name':user['name']} if user else None}
 elif op=='user.identity':
  user=next((x for x in m['members'] if x['id']==m.get('user') and x['id'] not in m['retired']),None)
  if user is None: save(m); fail('USER_NAME_UNAVAILABLE')
  out={'identityId':user['id'],'name':user['name'],'created':False}
 elif op=='identities.status':
  out={'identities':[{'id':id,'found':True,'canPassthrough':m.get('canPassthrough',{})} for id in i['identityIds']]}
 elif op=='references.resolve':
  out={'identities':[dict(next((x for x in m['members'] if x['id']==id),{'id':id}),found=any(x['id']==id for x in m['members']),retired=id in m['retired']) for id in i.get('identityIds',[])]}
  if m.get('malformedReferences'): out={'identities':[]}
 elif op=='identity.meta.apply':
  assert 'identity' not in q and 'originator' not in q
  if m.get('applyFailure'): save(m); fail(m['applyFailure'])
  member=next((x for x in m['members'] if x['id']==i['identityId'] and x['id'] not in m['retired']),None)
  if member is None: save(m); fail('NAME_NOT_FOUND')
  metadata=member['metadata']; current={}
  for change in i['changes']:
   key=change['key']; expect=change['expect']
   assert expect!='any'
   if (expect=='absent' and key in metadata) or (isinstance(expect,dict) and metadata.get(key)!=expect['value']): current[key]=metadata.get(key)
  if current:
   save(m); print(json.dumps({'error':{'code':'METADATA_CONFLICT','message':'conflict','current':current}})); sys.exit(5)
  before=dict(metadata)
  for change in i['changes']:
   if change['then']=='remove': metadata.pop(change['key'],None)
   else: metadata[change['key']]=change['then']['set']
  out={'identityId':i['identityId'],'changed':metadata!=before}
  if m.get('malformedApplyResponse'): out={}
  if m.get('loseApplyResponse'):
   save(m); print('interrupted'); sys.exit(0)
 elif op=='identityHooks.register':
  if m['hookFailure']: fail('HOOK_FAILURE')
  if i not in m['hooks']: m['hooks'].append(i)
  out={'state':'registered'}
 elif op=='identityHooks.pending':
  pending=[h for h in m['hooks'] if h['identityId'] in m['retired']]
  out={'hooks':pending[:i['limit']],'pending':len(pending)}
 elif op=='identityHooks.attempt': out={'recorded':True}
 elif op=='identityHooks.ack':
  m['hooks']=[h for h in m['hooks'] if h!=i]; out={'acknowledged':True}
 elif op in ['orchestration.read','orchestration.write','orchestration.job.run','orchestration.job.hold']:
  assert op not in ['orchestration.read','orchestration.job.hold'] or 'identity' not in q and 'originator' not in q, 'reads are unattributed'
  if op=='orchestration.write': assert 'originator' not in q, 'writes are never anonymous'
  out=job_operation(q,op,i)
  if op=='orchestration.write' and i['phase']=='apply' and m.get('loseJobApplyResponse'):
   m['loseJobApplyResponse']=False;save(m);print('interrupted');sys.exit(0)
 elif op=='tick.status':out=m.get('clockStatus',{'schemaVersion':1,'state':'stopped','holder':None})
 elif m.get('service') and op in ['board.service','service.start','service.stop','service.ensure','service.duty']:
  s=m['service']
  if op=='service.duty': m['duty']=i['active']
  if op=='service.stop': s.update(state='stopped_by_user',holder=None,stoppedAtMs=1791599990000)
  if op=='service.start': s.update(state='starting',stoppedAtMs=None)
  out=s
 elif op=='board.config' and m.get('service'): out={'paths':{'global':str(p/'config.toml')}}
 elif op=='dispatch.create':
  assert not locked, 'dispatch ran under jobs lock'
  if m.get('dispatchRefusal'): save(m); fail(m['dispatchRefusal'])
  if m.get('rejectOrigin') and 'origin' in i: save(m); fail('API_INPUT_INVALID')
  if i['kind']=='announcement' and m['noticeFailure']:
   save(m); fail('DISPATCH_FAILURE')
  intent={'input':i,'identity':q.get('identity'),'originator':q.get('originator')}
  dispatches=m.setdefault('announcements' if i['kind']=='announcement' else 'dispatches',{}); previous=dispatches.get(i['operationId'])
  if previous and previous['intent']!=intent: save(m); fail('DISPATCH_IDEMPOTENCY_CONFLICT')
  if previous: out=previous['receipt']
  else:
   out={'operationId':i['operationId'],'items':[{'recipientId':id,'acceptance':'recipientUnavailable' if m.get('recipientUnavailable') else 'queued','requestId':'req_'+i['operationId']} for id in i['recipientIds']]}
   dispatches[i['operationId']]={'intent':intent,'receipt':out}
   if i['kind']=='announcement': m['notices'].append(q)
   else: m.setdefault('wakes',[]).append(i['operationId'])
  if m.get('dispatchWake'): out=dict(out,wake={'status':m['dispatchWake']})
  if m.get('dispatchCleanupFailure'):
   journal=p/'board-dispatches'/f"{i['operationId']}.json"; journal.unlink(); journal.mkdir()
  response_key='loseAnnouncementResponse' if i['kind']=='announcement' else 'loseResponse'
  if m.get(response_key):
   structured=m[response_key]=='storage'; m[response_key]=False; save(m)
   if structured: fail('STORAGE_UNAVAILABLE')
   print('interrupted'); sys.exit(0)
 elif op=='requests.show':
  if m.get('requestShowFailure'): save(m); fail('STORAGE_UNAVAILABLE')
  out=m.get('requestShow',{})
 elif op=='dispatch.show':
  if m.get('dispatchShowFailure'): save(m); fail('STORAGE_UNAVAILABLE')
  previous=m.get('dispatches',{}).get(i['operationId']) or m.get('announcements',{}).get(i['operationId'])
  if not previous: save(m); fail('DISPATCH_NOT_FOUND')
  out=previous['receipt']
 else: fail('API_INPUT_INVALID')
 save(m); print(json.dumps(out))
elif a[0]=='config': print(json.dumps({'paths':{'global':str(p/'config.toml')}}))
elif a[0]=='room' and a[1]=='leave':
 m['calls'].append({'command':a})
 m['jobsAtLeave']={'source':'core.jobs','jobs':[dict(id='c'+str(job['legacy']['cronId']),roomId=job['legacy']['roomId'],ownerId=job['definition']['ownerIdentityId'],pause=job['manualPause'],state='no owner' if job['definition']['ownerIdentityId'] is None else ('paused' if job['manualPause'] else 'on')) for job in m.get('jobs',{}).values() if job['legacy'] is not None]}
 if m.get('leaveFailure'): save(m); fail(m['leaveFailure'])
 id=a[a.index('--identity')+1]
 if m.get('leaveFailureFor')==id: save(m); fail('ROOM_BUSY')
 if id not in m['rosterWithout']:
  m['rosterWithout'].append(id); m['roomRevision']=m.get('roomRevision',1)+1
 save(m)
 if m.get('loseLeaveResponse'): print('interrupted'); sys.exit(0)
 print(json.dumps({}))
elif a[0]=='room' and a[1]=='join':
 m['calls'].append({'command':a})
 if m.get('joinFailure'): save(m); fail(m['joinFailure'])
 id=a[a.index('--identity')+1]
 if a[2]==m['room']:
  if id in m['rosterWithout']: m['rosterWithout'].remove(id)
 else:
  room=m.get('otherRooms',{}).get(a[2])
  if room is None: save(m); fail('ROOM_NOT_FOUND')
  if id not in room['memberIds']: room['memberIds'].append(id)
 save(m); print(json.dumps({}))
elif a[0]=='room' and a[1]=='show':
 if a[2] in [m['room'],m.get('roomName','squad-product')]: room={'id':m['room'],'name':m.get('roomName','squad-product'),'revision':m.get('roomRevision',1),'retired':False,'memberIds':[x['id'] for x in m['members'] if x['id'] not in m['rosterWithout']]}
 else:
  room=next((room for room in m.get('otherRooms',{}).values() if a[2] in [room['id'],room['name']]),None)
  if room is None: fail('ROOM_NOT_FOUND')
 print(json.dumps({'room':room}))
elif a[0]=='room' and a[1]=='rm':
 m['calls'].append({'command':a})
 if m.get('roomRmFailure'): save(m); fail(m['roomRmFailure'])
 m['roomRetired']=True; save(m); print(json.dumps({'room':{'id':a[2],'retired':True}}))
elif a[0]=='inbox':
 m['calls'].append({'command':a}); save(m)
 if m.get('inboxFailure'): fail('STORAGE_UNAVAILABLE')
 print(json.dumps(m.get('inbox',{'items':[],'more':False})))
elif a[0]=='ls':
 m['calls'].append({'command':a}); save(m); print(json.dumps({'identities':m.get('ls',[])}))
elif a[0]=='room': print(json.dumps({'rooms':m.get('roomList',[{'id':m['room'],'name':m.get('roomName','squad-product')}])}))
elif a[0]=='identity' and a[1]=='meta':
 id=a[a.index('--identity')+1]
 x=next((x for x in m['members'] if x['id']==id and id not in m['retired']),None)
 if x is None: fail('NAME_NOT_FOUND')
 m['calls'].append({'command':a})
 if a[2] in ['list','ls']: out={'identityId':id,'metadata':x['metadata']}
 elif a[2]=='rm':
  if m.get('metaRemoveFailure'): save(m); fail(m['metaRemoveFailure'])
  x['metadata'].pop(a[3],None); out={}
 elif a[2]=='set': x['metadata'][a[3]]=a[4]; out={}
 else: fail('UNKNOWN_COMMAND')
 save(m); print(json.dumps(out))
elif a[0]=='identity':
 x=next((x for x in m['members'] if a[2] in [x['id'],x['name']] and x['id'] not in m['retired']),None)
 if x is None: fail('NAME_NOT_FOUND')
 print(json.dumps({'identity':x}))
elif a[0]=='send-now':
 m['calls'].append({'command':a})
 failure=m.get('sendNowFailure')
 if failure: save(m); print(json.dumps({'error':failure})); sys.exit(1)
 if 'afterSendNow' in m: m['requestShow']=m['afterSendNow']
 save(m); print(json.dumps({'status':m.get('sendNowStatus','sent'),'requestId':a[1],'state':'delivered'}))
elif a[0]=='tick':
 assert a in [['tick','run','--json'],['tick','--json']]
 m['clockStarts']=m.get('clockStarts',0)+1; m.setdefault('clockPids',[]).append(os.getpid()); save(m)
 fcntl.flock(guard,fcntl.LOCK_UN)
 if m.get('clockEndFixture')=='clean':
  print(json.dumps({'schemaVersion':1,'complete':True,'jobs':{'accepted':0,'failures':[]},'stopped':True}));sys.exit(0)
 if m.get('clockEndFixture')=='error':print('invalid clock frame');sys.exit(1)
 if m.get('clockSignalFixture'):
  import signal
  def stop(_signum,_frame):
   signal.signal(signal.SIGTERM,signal.SIG_IGN)
   raise InterruptedError
  signal.signal(signal.SIGTERM,stop)
  lease=p/'tick'/'clock.json'; lease.parent.mkdir()
  lease.write_text(json.dumps({'pid':os.getpid()}))
  def report(stopped):
   print(json.dumps({'schemaVersion':1,'complete':True,'jobs':{'accepted':1,'failures':[]},'stopped':stopped}),flush=True)
  try:
   report(False)
   # Publish readiness atomically, after publishing a complete report.
   ready=p/'clock-ready'; ready.touch()
   while os.read(0,1): pass
  except InterruptedError:
   report(True)
  finally:
   lease.unlink()
  sys.exit(0)
 if m.get('clockLeaseFixture'):
  import fcntl,signal
  lease=open(p/'fixture-clock.lock','a+')
  try:fcntl.flock(lease,fcntl.LOCK_EX|fcntl.LOCK_NB)
  except BlockingIOError:pass
  else:
   (p/'clock-acquired.pid').write_text(str(os.getpid()))
   print(json.dumps({'schemaVersion':1,'complete':True,'jobs':{'accepted':0,'failures':[]},'stopped':False}),flush=True)
   while True:signal.pause()
 print(json.dumps({'error':{'code':'TICK_CLOCK_RUNNING','message':'Another clock owns scheduling.'}}));sys.exit(5)
elif a[0]=='digest':
 m['calls'].append({'command':a}); save(m)
 if a[1]=='status': print(json.dumps(m['digestStatus']))
 elif a[1]!='global' and not any(x['id']==a[1] for x in m['members']): fail('UNKNOWN_COMMAND')
elif a[0]=='whoami':
 if m['caller']=='ambiguous': fail('CALLER_IDENTITY_AMBIGUOUS')
 doc={'bound':False} if m['caller'] is None else dict(next(x for x in m['members'] if x['id']==m['caller']),bound=True)
 if m.get('missingPane'): doc={'error':{'code':'PANE_NOT_FOUND','message':'No pane.'}}
 if m.get('callerKind','human') is not None: doc['callerKind']=m.get('callerKind','human')
 print(json.dumps(doc))
 if m.get('missingPane'): sys.exit(1)
else: fail('UNKNOWN_COMMAND')
