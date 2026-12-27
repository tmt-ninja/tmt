import { spawn } from 'node:child_process';
import { connect } from 'node:net';
import { once } from 'node:events';
import { writeFileSync, mkdirSync, copyFileSync } from 'node:fs';
import { join } from 'node:path';
import { createHash, createSign, generateKeyPairSync, randomBytes, randomUUID } from 'node:crypto';
import { createInterface } from 'node:readline';
import { setTimeout as deadline } from 'node:timers/promises';

export const host = 'trial.local.workers.dev';
export const key = () => randomBytes(32).toString('base64url');
export const sha = (bytes) => createHash('sha256').update(bytes).digest('hex');
export const access = (secret) => ({ Authorization: 'Bearer ' + secret });
/** The one grant of a page that is opened by signing in. It has no secret. */
export const signedIn = (edit = true, name = 'Robin') => ({
  id: randomUUID(),
  kind: 'person',
  edit,
  name,
  hash: createHash('sha256')
    .update('tmt-colab-person-v1\n' + signIn.ACCESS_PERSON)
    .digest('base64url'),
});
/** Notes a page as whoever shares does before they send it: only this request makes it. */
export async function stage(server, path, headers, raw) {
  const body = JSON.stringify({ receipt: sha(raw) });
  const r = await server.ask(path + '/stage', 'POST', headers, body);
  if (r.status !== 200) throw Error('stage ' + r.status + ' ' + (await r.text()));
  return r.json();
}
export function grant(secret, kind = 'browser', edit = true) {
  return {
    id: randomUUID(),
    kind,
    edit,
    hash: createHash('sha256').update(Buffer.from(secret, 'base64url')).digest('base64url'),
  };
}

// A sign-in of these tests alone. The runtime asks for its public key where it
// would ask Cloudflare, and no request leaves the computer.
const signer = generateKeyPairSync('rsa', { modulusLength: 2048 });
export const signIn = {
  ACCESS_TEAM: 'trial.cloudflareaccess.com',
  ACCESS_AUD: 'a'.repeat(64),
  ACCESS_PERSON: 'person@example.com',
  ACCESS_OWNER: '1'.repeat(32) + '.access',
};
const part = (value) => Buffer.from(JSON.stringify(value)).toString('base64url');
export function token(who, seconds = 3600, change = {}) {
  const now = Math.floor(Date.now() / 1000);
  const body =
    part({ alg: 'RS256', kid: 'trial', typ: 'JWT' }) +
    '.' +
    part({
      type: 'app',
      aud: [signIn.ACCESS_AUD],
      iss: 'https://' + signIn.ACCESS_TEAM,
      iat: now,
      exp: now + seconds,
      ...(who === 'person'
        ? { email: signIn.ACCESS_PERSON, sub: randomUUID() }
        : {
            common_name: who === 'owner' ? signIn.ACCESS_OWNER : '2'.repeat(32) + '.access',
            sub: '',
          }),
      ...change,
    });
  return body + '.' + createSign('SHA256').update(body).sign(signer.privateKey, 'base64url');
}
const certs = JSON.stringify({
  keys: [{ ...signer.publicKey.export({ format: 'jwk' }), kid: 'trial', alg: 'RS256', use: 'sig' }],
});

// The only listening socket is ephemeral and loopback-only. This adapter
// supplies the HTTPS URL that the production entry point receives at the edge.
const adapter = `
import worker,{Page as LivePage,Index as LiveIndex} from "./worker.mjs";
import door from "./door.mjs";
import {settings} from "./access.mjs";
// Settings that a deployment changed. They outlive an instance, as there.
let changed={};
export class Index extends LiveIndex{
 constructor(ctx,env){
 super(ctx,{...env,...changed});
 this.instance=crypto.randomUUID();
 if(env.FULL==="tomorrow")this.sql.exec("UPDATE budget SET day=day-1");
 if(env.FULL==="true" || env.FULL==="allocated")this.sql.exec("INSERT OR REPLACE INTO budget VALUES(?,?,?,?)",Math.floor(Date.now()/86400000),30000,3000000,60000);
 }
 async fetch(req){
 const trial=req.headers.get("X-Trial-Line");
 if(trial==="instance")return Response.json(this.instance);
 // Every line here was let in so many minutes earlier.
 if(trial?.startsWith("later-")){
 const by=Number(trial.slice(6))*60000;
 for(const ws of this.ctx.getWebSockets("mac")){const a=ws.deserializeAttachment();ws.serializeAttachment({...a,until:a.until-by})}
 return new Response(null,{status:204});
 }
 if(trial==="abort")this.ctx.abort("trial");
 if(trial){
 changed=JSON.parse(trial);
 this.env={...this.env,...changed};
 return new Response(null,{status:204});
 }
 return super.fetch(req);
 }
}
let memory,boots=0,maxPiece=0,reads=0,writes=0,cutUpgrade=false,cutCleanup=false;
globalThis.Go=class extends globalThis.Go {
 run(instance){
 memory=instance.exports.mem;boots++;
 const ready=super.run(instance);
 const call=globalThis.colabTurn;
 globalThis.colabTurn=(db,page,op,input)=>{
 if(op==="expire" && cutCleanup){cutCleanup=false;throw Error("cut")}
 if(op==="upgrade" && cutUpgrade){
 cutUpgrade=false;
 const query=db.query;
 db.query=(q,args)=>{if(q==="DROP TABLE parts")throw Error("cut");return query.call(db,q,args)};
 try{return call(db,page,op,input)}finally{delete db.query}
 }
 const result=call(db,page,op,input);
 maxPiece=Math.max(maxPiece,input.data?.length??0,result.data?.length??0);
 return result;
 };
 return ready;
 }
};
export class Page extends LivePage {
 constructor(ctx,env){
 super(ctx,env);
 if(env.FULL==="true")ctx.storage.kv.delete("balance");
 }
 async alarm(info){
 await super.alarm(info);
 this.cleaned?.();
 }
 charge(db){reads+=db.read;writes+=db.written;super.charge(db)}
 async fetch(req){
 if(this.env.FULL==="partial" && req.headers.has("X-Colab-List"))return new Response(null,{status:503});
 if(req.headers.has("X-Trial-Admission")){
 const counts={};
 const admit=LivePage.prototype.admit.bind(counts);
 for(let i=0;i<700;i++)admit("first");
 return Response.json([counts.count,admit("second")]);
 }
 // Both owner requests must reach the same object before either proceeds.
 if(req.headers.has("X-Trial-Overlap")){
 if(this.release)this.release();
 else await new Promise((resolve,reject)=>{
 const timer=setTimeout(()=>reject(Error("Missing second request")),5000);
 this.release=()=>{clearTimeout(timer);delete this.release;resolve()};
 });
 }
 if(req.headers.has("X-Trial-Sockets"))return Response.json(this.ctx.getWebSockets().map((ws)=>ws.deserializeAttachment()));
 // Settings that change under a page that sleeps, as a deployment does.
 if(req.headers.has("X-Trial-Settings")){
 this.env={...this.env,...JSON.parse(req.headers.get("X-Trial-Settings"))};
 return new Response(null,{status:204});
 }
 const mode=req.headers.get("X-Trial-Mode");
 if(mode){
 this.trial=mode;
 this.came=new Promise((resolve)=>(this.comes=resolve));
 return new Response(null,{status:204});
 }
 if(req.headers.has("X-Colab-List")){
 if(this.trial==="broken")return new Response(null,{status:500});
 if(this.trial==="silent")await new Promise((resolve)=>setTimeout(resolve,20000));
 // Holds the next change or read, which arrives after what is asked later.
 if(this.trial===(req.method==="POST"?"held":"held-read")){
 this.trial="well";
 this.comes();
 const arrives=new Promise((resolve)=>(this.arrive=resolve));
 const answer=arrives.then(()=>super.fetch(req));
 this.held=answer.then(({status})=>status);
 return answer;
 }
 }
 if(req.headers.get("X-Trial-Arrive")==="held"){
 await this.came;
 return new Response(null,{status:204});
 }
 if(req.headers.has("X-Trial-Arrive")){
 this.arrive();
 return Response.json(await this.held);
 }
 if(req.headers.has("X-Trial-Schema")){
 const storage=this.ctx.storage;
 return Response.json({tables:storage.sql.exec("SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE '_cf_%'").toArray(),balance:storage.kv.get("balance")??null,alarm:await storage.getAlarm()});
 }
 // Puts so many small earlier versions there, and tells the rows counted so far.
 if(req.headers.has("X-Trial-Fill")){
 const sql=this.ctx.storage.sql, fill=req.headers.get("X-Trial-Fill"), n=Number(fill);
 if(fill==="old"){
 sql.exec("DROP INDEX version_age; DROP INDEX version_person; ALTER TABLE page DROP COLUMN version_bytes; DROP TABLE standing");
 sql.exec("WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i<5000) INSERT INTO changes SELECT revision+i,at,value FROM c,(SELECT * FROM changes ORDER BY revision DESC LIMIT 1); UPDATE page SET revision=revision+5000");
 // Each block had a row. These are all ASCII.
 const parts=[];
 for(let {id,value} of sql.exec("SELECT id,value FROM packs").toArray()){
 if(!id.startsWith("pack ")){parts.push([id.replace(/^block /,""),value]);continue}
 while(value){
 const [head,a,b]=/^(\\d+) (\\d+) /.exec(value), at=head.length+Number(a), end=at+Number(b);
 parts.push([value.slice(head.length,at),value.slice(at,end)]);
 value=value.slice(end);
 }
 }
 sql.exec("ALTER TABLE page DROP COLUMN trash_count; ALTER TABLE page DROP COLUMN trash_bytes; ALTER TABLE page DROP COLUMN trash_held; DROP TABLE packs; CREATE TABLE parts(id TEXT PRIMARY KEY, value TEXT NOT NULL, size INTEGER NOT NULL) WITHOUT ROWID");
 for(const [id,value] of parts)sql.exec("INSERT INTO parts VALUES(?,?,1)",id,value);
 // The storage fails once while the tables change.
 cutUpgrade=true;
 return new Response(null,{status:204});
 }
 // So many tabs were there in the last days, so many blocks were deleted, and there
 // are all the changes that a page keeps.
 if(fill==="tabs"){
 sql.exec("WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i<?) INSERT INTO writers SELECT 'tab-'||i,'other',1,1,'',? FROM c",Number(req.headers.get("X-Trial-Tabs")),Date.now());
 sql.exec("WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i<?) INSERT INTO trash SELECT 'gone-'||i,?,100,'{}' FROM c WHERE i<=?",Number(req.headers.get("X-Trial-Tabs")),Date.now()+86400000,Number(req.headers.get("X-Trial-Deleted")));
 sql.exec("UPDATE page SET (trash_count,trash_bytes)=(SELECT count(*),coalesce(sum(size),0) FROM trash)");
 sql.exec("WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i<200) INSERT INTO changes SELECT revision+i,at,value FROM c,(SELECT * FROM changes ORDER BY revision DESC LIMIT 1); UPDATE page SET revision=revision+200");
 return new Response(null,{status:204});
 }
 // The storage fails once while the cleanup runs.
 if(fill==="cut"){
 cutCleanup=true;
 return new Response(null,{status:204});
 }
 // So many earlier versions of one block, by whoever changed it last. None is new.
 const block=req.headers.get("X-Trial-Block");
 if(block){
 const {person}=sql.exec("SELECT person FROM versions WHERE id=?",block).one();
 if(!person)throw Error("nobody changed the block");
 sql.exec("UPDATE versions SET at=at-1000000");
 sql.exec("WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i<?) INSERT INTO versions SELECT ?,-i,?-i,?,?,printf('%.*c',400,'v') FROM c",n,block,Date.now()-2000000,person,Number(req.headers.get("X-Trial-Size")));
 sql.exec("UPDATE page SET version_bytes=(SELECT sum(size) FROM versions)");
 return new Response(null,{status:204});
 }
 if(n){
 sql.exec("WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i<?) INSERT INTO versions SELECT 'block-'||(i%60),-i,?-i,'',279,printf('%.*c',400,'v') FROM c",n,Date.now()-1000000);
 sql.exec("UPDATE page SET version_bytes=(SELECT sum(size) FROM versions)");
 }
 const {bytes}=sql.exec("SELECT version_bytes AS bytes FROM page").one();
 const {held,sum}=sql.exec("SELECT count(*) AS held,coalesce(sum(size),0) AS sum FROM versions").one();
 return Response.json({reads,writes,held,sum,bytes});
 }
 const room=req.headers.get("X-Trial-Room");
 if(room){
 const sql=this.ctx.storage.sql;
 if(room==="count"){
 for(let i=1;i<128;i++)sql.exec("INSERT INTO uploads(id,size) VALUES(?,1)",String(i));
 }else sql.exec("UPDATE uploads SET size=?",(64<<20)-24576-(room==="stream"?512<<10:0));
 if(room==="stream"){
 req=new Request(req);
 req.headers.delete("Content-Length");
 }
 const acquire=req.body.getReader.bind(req.body);
 let reads=0,peak=0;
 req.body.getReader=options=>{
 const reader=acquire(options);
 const read=reader.readAtLeast.bind(reader);
 reader.readAtLeast=(...args)=>{
 reads++;
 peak=Math.max(peak,sql.exec("SELECT count(*) AS n FROM chunks").one().n);
 return read(...args);
 };
 return reader;
 };
 const result=await super.fetch(req);
 return Response.json({status:result.status,reads,peak,chunks:sql.exec("SELECT count(*) AS n FROM chunks").one().n});
 }
 const expiry=req.headers.get("X-Trial-Expire");
 if(expiry){
 const storage=this.ctx.storage;
 if(expiry==="arm"){
 const at=Date.now()+2000;
 storage.sql.exec("UPDATE publication SET expires=? WHERE receipt IS NULL",at);
 await storage.setAlarm(at);
 return Response.json(at);
 }
 if(expiry==="time")return Response.json(await storage.getAlarm());
 const chunks=()=>storage.sql.exec("SELECT count(*) AS n FROM chunks").one().n;
 if(chunks())await new Promise((resolve,reject)=>{
 const timer=setTimeout(()=>reject(Error("Cleanup deadline")),10000);
 this.cleaned=()=>{clearTimeout(timer);resolve()};
 });
 return Response.json({chunks:chunks()});
 }
 if(req.headers.get("X-Trial-Wake")==="closed"){
 this.env={...this.env,CLOSED:"true"};
 return new Response(null,{status:204});
 }
 // Arrange an owner action while a real request is between pieces.
 const end=req.headers.get("X-Trial-End");
 const interrupt=async()=>{
 if(end==="interrupt")throw Error("Interrupted");
 const response=await super.fetch(new Request("https://page.invalid"+end,{method:"DELETE",headers:{"X-Colab-Settings":req.headers.get("X-Colab-Settings")}}));
 if(response.status!==204)throw Error("End failed");
 };
 if(end && req.body){
 const acquire=req.body.getReader.bind(req.body);
 req.body.getReader=(options)=>{
 const reader=acquire(options);
 const method=options?"readAtLeast":"read";
 const original=reader[method].bind(reader);
 let calls=0;
 reader[method]=async(...args)=>{
 const piece=await original(...args);
 if(++calls===(options?2:1))await interrupt();
 return piece;
 };
 return reader;
 };
 }
 const result=await super.fetch(req);
 if(end && !req.body && result.status===200){
 await interrupt();
 try{await result.body.getReader().read()}catch{return new Response(null,{status:410})}
 throw Error("Unexpected handoff");
 }
 if(result.status===101)return result;
 const response=new Response(result.body,result);
 response.headers.set("X-Trial-Memory",String(memory?.buffer.byteLength??0));
 response.headers.set("X-Trial-Boots",String(boots));
 response.headers.set("X-Trial-Piece",String(maxPiece));
 response.headers.set("X-Trial-Rows",JSON.stringify({reads,writes}));
 return response;
 }
}
export default {fetch(req,env){
 const url=new URL(req.url);
 url.protocol="https:";
 url.port="";
 url.hostname=req.headers.get("X-Trial-URL")??env.HOST;
 const h=new Headers(req.headers);
 h.set("Host",h.get("X-Trial-Host")??url.host);
 // What Access adds for whoever may enter that part, unless a test says otherwise.
 const given=h.get("X-Trial-Access");
 const part=url.pathname.startsWith("/owner/")?"owner":url.pathname.startsWith("/mcp/")?"agent":"person";
 // A browser names the site that a write or a socket comes from.
 if(part==="person" && (h.get("Upgrade")==="websocket" || req.method!=="GET"))h.set("Origin","https://"+env.HOST);
 const site=h.get("X-Trial-Origin");
 if(site==="none")h.delete("Origin");
 else if(site)h.set("Origin",site);
 if(part==="owner" && !h.has("X-Colab-Registration"))h.set("X-Colab-Registration","7");
 if(h.get("X-Colab-Registration")==="none")h.delete("X-Colab-Registration");
 if(given!=="none")h.set("Cf-Access-Jwt-Assertion",given??JSON.parse(env.TOKENS)[part]);
 h.delete("X-Trial-Access");
 const request=new Request(url,new Request(req,{headers:h}));
 if(h.has("X-Trial-Index")){
 const test=env.INDEX.get(env.INDEX.idFromName("test-"+h.get("X-Trial-Index")));
 request.headers.set("X-Colab-Settings",settings(env));
 return test.fetch(request);
 }
 if(h.has("X-Trial-Line"))return env.INDEX.get(env.INDEX.idFromName("workspace")).fetch(request);
 const config={...env};
  if(h.has("X-Trial-Env"))Object.assign(config,JSON.parse(h.get("X-Trial-Env")));
 if(h.has("X-Trial-Bad"))delete config[h.get("X-Trial-Bad")];
 if(h.has("X-Trial-Door"))return door.fetch(request,{...config,PROOF:"trial"});
 return worker.fetch(request,{...config,GATE:{limit:()=>({success:true})}});
}};
`;

/** keysAfter is how long the first answer with the keys of the sign-in takes, in milliseconds. */
export async function local(dir, bundle, owner, closed = false, full = false, keysAfter = 0) {
  const modules = [
    'adapter.mjs',
    'worker.mjs',
    'access.mjs',
    'door.mjs',
    'limits.mjs',
    'mac.mjs',
    'bridge.mjs',
    'tabs.mjs',
    'files.mjs',
    'wasm_exec.js',
    'page.wasm',
  ];
  mkdirSync(join(dir, 'disk'), { recursive: true });
  // Literal asset paths as with html_handling set to none.
  mkdirSync(join(dir, 'assets'), { recursive: true });
  writeFileSync(join(dir, 'assets/index.html'), '<html><head></head><body>guest app</body></html>');
  for (const name of ['renderer.html', 'mockup-renderer.html'])
    writeFileSync(join(dir, 'assets', name), name);
  for (const name of modules.slice(1)) copyFileSync(join(bundle, name), join(dir, name));
  writeFileSync(join(dir, 'adapter.mjs'), adapter);
  writeFileSync(
    join(dir, 'keys.mjs'),
    `let after = ${keysAfter};
    export default { async fetch(req) {
      const wait = after;
      after = 0;
      if (wait) await new Promise((resolve) => setTimeout(resolve, wait));
      return req.url === 'https://${signIn.ACCESS_TEAM}/cdn-cgi/access/certs'
        ? new Response(${JSON.stringify(certs)}) : new Response(null, { status: 404 });
    } };`
  );
  const tokens = Object.fromEntries(
    ['person', 'owner', 'agent'].map((who) => [who, token(who, 86400)])
  );
  const text = { ...signIn, TOKENS: JSON.stringify(tokens) };
  writeFileSync(
    join(dir, 'local.capnp'),
    `using Workerd = import "/workerd/workerd.capnp";
 const config :Workerd.Config = (
 services = [(name="main",worker = .main),(name="keys",worker = .keys),(name="assets",disk=(path="assets")),(name="disk",disk=(path="disk",writable=true))],
 sockets = [(name="local",address="127.0.0.1:0",http=(),service="main")]);
 const keys :Workerd.Worker = (modules=[(name="keys.mjs",esModule=embed "keys.mjs")],compatibilityDate="2026-12-01");
 const main :Workerd.Worker = (globalOutbound="keys",
 modules=[${modules.map((name) => '(name="' + name + '",' + (name.endsWith('.wasm') ? 'wasm' : 'esModule') + '=embed "' + name + '")').join(',')}],
 compatibilityDate="2026-12-01",limits=(memoryMb=128),
 durableObjectNamespaces=[(className="Page",uniqueKey="local-page",enableSql=true),(className="Index",uniqueKey="local-index",enableSql=true)],
 durableObjectStorage=(localDisk="disk"),bindings=[
 (name="ASSETS",service="assets"),(name="PAGE",durableObjectNamespace="Page"),(name="INDEX",durableObjectNamespace="Index"),
 ${Object.entries(text)
   .map(([name, value]) => `(name="${name}",text=${JSON.stringify(value)})`)
   .join(',')},
 (name="FULL",text="${full}"),(name="HOST",text="${host}"),(name="OWNER_SHA256",text="${sha(owner)}"),(name="REGISTRATION",text="7"),(name="CLOSED",text="${closed}")]);
 `
  );
  const child = spawn(process.env.WORKERD, ['serve', 'local.capnp', '--control-fd=1'], {
    cwd: dir,
    stdio: ['ignore', 'pipe', 'inherit'],
  });
  const finished = once(child, 'exit');
  async function stop() {
    if (child.exitCode === null && child.signalCode === null) {
      child.kill();
      const force = setTimeout(() => child.kill('SIGKILL'), 3000);
      try {
        await finished;
      } finally {
        clearTimeout(force);
      }
    }
  }
  try {
    const lines = createInterface({ input: child.stdout });
    const [line] = await Promise.race([
      once(lines, 'line'),
      finished.then(() => {
        throw Error('runtime exited');
      }),
      deadline(15000, null, { ref: false }).then(() => {
        throw Error('startup deadline');
      }),
    ]);
    const base = 'http://127.0.0.1:' + JSON.parse(line).port;
    const ask = (path, method = 'GET', headers = {}, body) =>
      fetch(base + path, {
        method,
        headers,
        body,
        redirect: 'error',
        signal: AbortSignal.timeout(30000),
      });
    return { ask, base, stop };
  } catch (e) {
    await stop();
    throw e;
  }
}

// slow asks for a file and stops reading after its first bytes. The result reads
// on until the connection is over, and says how many bytes came in all.
export async function slow(base, path, headers = {}) {
  const { hostname, port } = new URL(base);
  const socket = connect(Number(port), hostname);
  const over = once(socket, 'close', { signal: AbortSignal.timeout(20000) });
  let size = 0;
  const begun = new Promise((resolve) =>
    socket.on('data', (data) => {
      if (!size) {
        socket.pause();
        resolve();
      }
      size += data.length;
    })
  );
  const lines = Object.entries(headers).map(([name, value]) => name + ': ' + value);
  socket.write(
    ['GET ' + path + ' HTTP/1.1', 'Host: local', 'Connection: close', ...lines, '', ''].join('\r\n')
  );
  await begun;
  return async () => {
    socket.resume();
    await over;
    return size;
  };
}

/** A tab of whoever signed in: it says nothing of who it is. */
export async function person(base, id, headers = {}) {
  return tab(base, id, undefined, true, headers);
}
export async function tab(base, id, secret, edit = true, headers = {}) {
  const socket = new WebSocket(base.replace('http:', 'ws:') + '/api/guest/' + id, {
    protocols: 'colab-guest-v1',
    headers,
  });
  const send = (value) => socket.send(JSON.stringify(value));
  const frames = [],
    waiting = [];
  let parts = [];
  const ended = new Promise((resolve) =>
    socket.addEventListener('close', (ev) => {
      while (waiting.length) waiting.shift().reject(Error('closed ' + ev.code));
      resolve(ev.code);
    })
  );
  socket.onmessage = ({ data }) => {
    const { type, bytes, index, count } = JSON.parse(data);
    if (index !== parts.length) throw Error('out of order');
    parts.push(Buffer.from(bytes, 'base64url'));
    if (index === count - 1) {
      const item = { type, data: JSON.parse(Buffer.concat(parts).toString()) };
      parts = [];
      if (waiting.length) waiting.shift().resolve(item);
      else frames.push(item);
    }
  };
  const next = async (type) => {
    const item =
      frames.shift() ??
      (await Promise.race([
        new Promise((resolve, reject) => waiting.push({ resolve, reject })),
        deadline(10000, null, { ref: false }).then(() => {
          throw Error('missing ' + type);
        }),
      ]));
    if (item.type !== type) throw Error('expected ' + type + ' received ' + item.type);
    return item.data;
  };
  await once(socket, 'open', { signal: AbortSignal.timeout(10000) });
  if (secret) send({ type: 'open', person: randomUUID(), secret });
  send({ type: 'page-join', writer: edit ? randomUUID() : '', fresh: edit });
  const joined = await next('page-joined');
  const { threads } = await next('threads');
  return { socket, send, next, joined, threads, ended };
}
