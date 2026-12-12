# The checklist fake Core, copied from checklist/test_support.rs.
import json,sys,pathlib,fcntl,os,tempfile
p=pathlib.Path(__file__).parent
guard=open(p/'model.lock','a+');fcntl.flock(guard,fcntl.LOCK_EX)
m=json.loads((p/'model.json').read_text());a=sys.argv[1:]
def save():
 fd,tmp=tempfile.mkstemp(dir=p)
 with os.fdopen(fd,'w') as f:json.dump(m,f)
 os.replace(tmp,p/'model.json')
def fail(code):
 save();print(json.dumps({'error':{'code':code,'message':code}}));sys.exit(1)
def identities(ids):
 return [dict(next((x for x in m['members'] if x['id']==i),{'id':i}),found=any(x['id']==i for x in m['members']) and i not in m['absent'],retired=i in m['retired']) for i in ids]
locked=False
database=p/'ops'/'ops.db'
if database.exists():
 import sqlite3
 try:
  probe=sqlite3.connect(str(database),timeout=0,isolation_level=None)
  probe.execute('BEGIN IMMEDIATE');probe.execute('ROLLBACK');probe.close()
 except sqlite3.OperationalError:locked=True
if a[0]=='api':
 q=json.load(sys.stdin);op=q['operation'];i=q['input']
 assert op in ['storage.root','references.resolve','rooms.roster','user.identity','user.person'], 'unexpected side effect'
 if locked and op=='references.resolve' and i.get('roomIds'):
  m['lockedReads']+=1
  if m.get('changeAtLockedRead')==m['lockedReads']:
   m.update(m['change']);m['changeAtLockedRead']=None
 m['calls'].append({'operation':op,'input':i,'locked':locked})
 if op=='storage.root':out={'dataRoot':str(p)}
 elif op=='user.identity':
  u=next((x for x in m['members'] if x['id']==m.get('user') and x['id'] not in m['retired']+m['absent']),None)
  if u is None:fail('USER_NAME_UNAVAILABLE')
  out={'identityId':u['id'],'name':u['name'],'created':False}
 elif op=='user.person':
  if m.get('personUnsupported'):fail('API_INPUT_INVALID')
  u=next((x for x in m['members'] if x['id']==m.get('user') and x['id'] not in m['retired']+m['absent']),None)
  out={'person':None if u is None else {'identityId':u['id'],'name':u['name']}}
 elif op=='references.resolve':out={'identities':identities(i.get('identityIds',[])),'rooms':[{'id':r,'found':r==m['roomId'],'retired':m['roomRetired']} for r in i.get('roomIds',[])]}
 else:
  other=m.get('other')
  if other and i['room']==other['id']:
   prefix=i['metadataPrefix'];out={'members':[dict(x,metadata={prefix+'lead.marker':'false'}) for x in m['members'] if x['id'] in other['members']]}
  else:
   if i['room']!=m['roomId'] or m['roomRetired']:fail('ROOM_NOT_FOUND')
   prefix=i['metadataPrefix'];out={'members':[dict(x,metadata={prefix+'lead.marker':'true' if x['id']==m['lead'] else 'false'}) for x in m['members'] if x['id'] not in m['retired']+m['absent']+m['removed']]}
elif a[0]=='config':out={'paths':{'global':str(p/'config.toml')}}
elif a[0]=='whoami':
 if m['caller']=='ambiguous':fail('CALLER_IDENTITY_AMBIGUOUS')
 out={'bound':False} if m['caller'] is None else dict(next(x for x in m['members'] if x['id']==m['caller']),bound=True)
elif a[0]=='identity':
 x=next((x for x in m['members'] if (a[2].lower()==x['id'] or a[2]==x['name']) and x['id'] not in m['retired']+m['absent']),None)
 if x is None:fail('NAME_NOT_FOUND')
 out={'identity':x}
elif a[:2]==['room','list']:
 out={'rooms':([] if m['roomRetired'] else [{'id':m['roomId'],'name':m['roomName'],'retired':False}])+([{'id':m['other']['id'],'name':m['other']['name'],'retired':False}] if m.get('other') else [])}
elif a[:2]==['room','show']:
 if a[2]!=m['roomId'] or m['roomRetired']:fail('ROOM_NOT_FOUND')
 out={'room':{'id':m['roomId'],'name':m['roomName'],'retired':False}}
else:fail('UNEXPECTED_COMMAND')
save();print(json.dumps(out))
