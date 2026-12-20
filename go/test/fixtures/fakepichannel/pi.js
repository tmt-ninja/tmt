// Native tmt-cli tests/pi_paste_delivery.rs enrolled_pi_delivers_original_request_and_fences_a_replaced_session
// fake Pi with a gate before session_start. The test prepends a shebang to a private copy of node named pi,
// so the foreground and socket peer is a real process named pi.
(async()=>{
  const fs = require('node:fs'), path = require('node:path');
  if(process.argv.includes('--version')) { console.log('1.6.1'); return; }
  // Pi's cli/setup.js publishes this title before loading extensions.
  // Linux comm, used to attribute the hook caller, otherwise reflects Node's main thread.
  process.title = 'pi';
  process.env.PI_CODING_AGENT = 'true';
  process.env.AI_AGENT = 'pi';
  const root=process.env.TMT_TEST_ROOT;
  const callbacks=new Map();
  let session='ace3e386-fa75-4420-a4fd-e377545441c7';
  let pending;
  const ctx={mode:'tui',signal:new AbortController().signal,isIdle:()=>!fs.existsSync(path.join(root,'busy')),sessionManager:{getSessionId:()=>session}};
  function emit(name,e){ for(const fn of callbacks.get(name)||[]) fn(e,ctx); }
  const pi={on(name,fn){if(!callbacks.has(name))callbacks.set(name,[]);callbacks.get(name).push(fn);},
    registerCommand(){},sendUserMessage(text,options){
      fs.appendFileSync(path.join(root,'submissions'),JSON.stringify({text,options})+'\n');
      pending = {message:{role:'user',content:[{type:'text',text}]}};
      if(ctx.isIdle()) emit('message_start',pending);
      else {
        emit('message_start',{message:{role:'assistant',content:text}});
        emit('message_start',{message:{role:'user',content:text+' changed'}});
      }
    }};
  for(let i=2;i<process.argv.length;i++) if(process.argv[i]==='--extension')
    (await import(require('node:url').pathToFileURL(process.argv[++i]))).default(pi);
  // Subscribe before checking so admission can finish on either side of startup.
  await new Promise((resolve, reject) => {
    const admitted = path.join(root, 'pi-admitted');
    const watcher = fs.watch(root, check);
    watcher.once('error', reject);
    function check() {
      if (!fs.existsSync(admitted)) return;
      watcher.close();
      if (fs.readFileSync(admitted, 'utf8') !== String(process.pid)) {
        reject(new Error('Pi foreground PID mismatch'));
        return;
      }
      resolve();
    }
    check();
  });
  emit('session_start',{reason:'startup'});
  fs.writeFileSync(path.join(root,'ready'),'1');
  process.stdin.on('data',bytes=>{
    fs.appendFileSync(path.join(root,'input'),bytes);
    if(bytes.toString().includes('TURN-ON')){
      emit('before_agent_start',{messageType:'user',prompt:'fixture turn'});fs.writeFileSync(path.join(root,'in-turn'),'1');
    }
    if(bytes.toString().includes('TURN-OFF')){
      emit('agent_settled',{aborted:false});fs.writeFileSync(path.join(root,'turn-over'),'1');
    }
    if(bytes.toString().includes('BLOCK')) {
      emit('ui_prompt_start',{}); fs.writeFileSync(path.join(root,'blocked'),'1');
    }
    if(bytes.toString().includes('START') && pending) emit('message_start',pending);
    if(bytes.toString().includes('SWITCH')){
      emit('session_shutdown',{reason:'new'});
      session='505873ec-e67a-4b7f-83d4-f474334ed029';
      emit('session_start',{reason:'new'});fs.writeFileSync(path.join(root,'switched'),'1');
    }
    if(bytes.toString().includes('QUIT')) process.exit();
  });
})().catch(e=>{ console.error(e);process.exitCode=1; });
