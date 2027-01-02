const { test }=require('node:test');
const assert=require('node:assert/strict');
const { EventEmitter }=require('node:events');
const { PassThrough }=require('node:stream');
const { load }=require('./harness.cjs');
const { Dictation }=require('../dictation');
const { applyRuntimeEvent }=require('../chat/runtime-events');
function controller(overrides={}) {
  const vscode={workspace:{workspaceFolders:[],getConfiguration:()=>({get:(key,fallback)=>fallback})}};
  const { Chat }=load(vscode,overrides);
  return new Chat({workspaceState:{get:(k,d)=>d,update:async()=>{}}},{append(){},appendLine(){}});
}
test('session or model changes cannot interrupt an active turn',async()=>{
  const c=controller();c.busy=true;
  for(const action of [()=>c.sessions.startNew(),()=>c.sessions.select('another'),()=>c.settings.selectModel('provider','model'),()=>c.sessions.changeCwd('new'),()=>c.sessions.reset()]) await assert.rejects(action,/Stop the active turn/);
  c.dispose();
});
test('failed session switch preserves the selected session',async()=>{
  const c=controller();c.sessions.current='original';c.meta.sessionPath='original';c.command=async()=>{throw Error('switch rejected');};
  await assert.rejects(()=>c.sessions.select('replacement'),/switch rejected/);
  assert.equal(c.sessionPath,'original');assert.equal(c.meta.sessionPath,'original');c.dispose();
});
test('stdout decodes fragmented UTF-8 before parsing protocol records',async()=>{
  const { c,agent,received }=await connected();
  const bytes=Buffer.from(JSON.stringify({method:'session/update',params:{sessionId:'s1',update:{sessionUpdate:'agent_message_chunk',content:{type:'text',text:'Türkçe: ğüşiöç ✓'}}}})+'\n');
  for(let i=0;i<bytes.length;i++)agent.child.stdout.write(bytes.subarray(i,i+1));
  await tick();
  assert.deepEqual(plain(received.at(-1)),{type:'event',event:{kind:'token',text:'Türkçe: ğüşiöç ✓'}});c.kill();
});
const tick=()=>new Promise(r=>setTimeout(r,5));
const plain=(v)=>JSON.parse(JSON.stringify(v));
// A made-up axon that answers what the process asks it over ACP.
function fakeAgent(answers={}) {
  const child=new EventEmitter();Object.assign(child,{stdin:new PassThrough(),stdout:new PassThrough(),stderr:new PassThrough(),kill(){}});
  const asked=[];const say=m=>child.stdout.write(JSON.stringify({jsonrpc:'2.0',...m})+'\n');
  const all={initialize:()=>({agentCapabilities:{_meta:{axon:{}}}}),
    'session/new':p=>({sessionId:p._meta.axon.path==='b.json'?'s2':'s1',_meta:{axon:{state:{model:'m',session:{path:p._meta.axon.path||'folder.json'}}}}}),
    'session/list':()=>({sessions:[{sessionId:'s1',cwd:'/w',title:'One',_meta:{axon:{path:'folder.json',turn:2}}}]}),...answers};
  child.stdin.on('data',d=>{for(const line of d.toString().split('\n').filter(Boolean)){
    const m=JSON.parse(line);asked.push(m);if(m.id===undefined)continue;
    try{const r=(all[m.method]||(()=>({})))(m.params,say);if(r!==undefined)say({id:m.id,result:r});}catch(e){say({id:m.id,error:{code:-32000,message:e.message}});}
  }});
  return {child,asked,say};
}
async function connected(answers,session='') {
  const agent=fakeAgent(answers);const received=[];
  const { RuntimeProcess }=load({},{child_process:{spawn:()=>agent.child}});
  const c=new RuntimeProcess({message:m=>received.push(m),log(){},output(){},trace(){},failed(){},closed(){}});
  await c.start('axon',['window'],{cwd:'/w'},session);
  return {c,agent,received};
}
test('a chat speaks ACP: it opens its session, asks, streams and ends the turn',async()=>{
  const { c,agent,received }=await connected({'session/prompt':(p,say)=>{
    const on=u=>say({method:'session/update',params:{sessionId:'s1',update:u}});
    say({method:'_axon/state',params:{sessionId:'s1',busy:true}});
    on({sessionUpdate:'tool_call',toolCallId:'t1',title:'read',rawInput:{path:'a.txt'}});
    say({method:'_axon/event',params:{sessionId:'s1',event:{kind:'tool_call',turn:1,tool:{ID:'t1',Name:'read'}}}});
    on({sessionUpdate:'tool_call_update',toolCallId:'t1',status:'completed',rawOutput:'hello'});
    say({method:'_axon/event',params:{sessionId:'s1',event:{kind:'tool_result',turn:1,tool:{ID:'t1',Name:'read'}}}});
    say({method:'session/update',params:{sessionId:'other',update:{sessionUpdate:'agent_message_chunk',content:{type:'text',text:'not ours'}}}});
    say({method:'_axon/state',params:{sessionId:'s1',busy:false,state:{session:{path:'folder.json'}}}});
    return {stopReason:'end_turn'};
  }});
  assert.equal(received[0].type,'ready');assert.equal(received[0].state.model,'m');
  await c.command('step',{text:'hi',files:[__filename]});await tick();
  const prompt=agent.asked.find(m=>m.method==='session/prompt').params;
  assert.deepEqual(prompt.prompt.map(b=>b.type),['text','resource_link']);assert.match(prompt.prompt[1].uri,/^file:\/\//);
  const events=received.filter(m=>m.type==='event').map(m=>m.event);
  assert.deepEqual(plain(events.map(e=>[e.kind,e.tool.Args,e.tool.Result])),[['tool_call',{path:'a.txt'},null],['tool_result',null,'hello']]);
  assert.equal(received.find(m=>m.type==='turn_complete').ok,true);
  assert.deepEqual(plain(received.filter(m=>m.type==='sessions').at(-1).items[0]),{id:'s1',cwd:'/w',title:'One',path:'folder.json',turn:2,current:true});
  await c.command('switch_session',{path:'b.json'});
  assert.deepEqual(agent.asked.filter(m=>m.method==='session/close').map(m=>m.params.sessionId),['s1']);
  await c.command('cancel');await tick();assert.equal(agent.asked.at(-1).params.sessionId,'s2');c.kill();
});
test('a refused request and an axon that is too old are both said',async()=>{
  const { c }=await connected({'session/prompt':()=>{throw Error('no model');},'_axon/undo':()=>{throw Error('nothing to undo');}});
  await assert.rejects(c.command('step',{text:'hi'}),/no model/);
  await assert.rejects(c.command('undo'),/nothing to undo/);c.kill();
  await assert.rejects(connected({initialize:()=>({agentCapabilities:{}})}),/update axon/i);
});
function turnController(){
  const c=controller();c.post=()=>{};c.hydrate=()=>{};c.transcript.activeId='a1';
  c.transcript.messages=[{id:'a1',role:'assistant',content:'',events:[],status:'running'}];
  return c;
}
const prunes=c=>c.transcript.messages[0].events.filter(e=>e.kind==='prune');
test('a checkpoint shows as one activity with its result',()=>{
  const c=turnController();
  applyRuntimeEvent(c,{kind:'prune_start',prune:{Before:41000}});
  assert.equal(prunes(c)[0].name,'Checkpoint');assert.equal(prunes(c)[0].status,'running');assert.equal(c.meta.status,'Checkpoint');
  applyRuntimeEvent(c,{kind:'prune_end',prune:{Before:41000,After:12000}});
  assert.equal(prunes(c).length,1);assert.equal(prunes(c)[0].status,'done');assert.equal(prunes(c)[0].detail,'41000 to 12000 tokens');
  c.dispose();
});
test('a failed checkpoint closes as an error and other notices are listed',()=>{
  const c=turnController();
  applyRuntimeEvent(c,{kind:'prune_start',prune:{Before:41000}});
  applyRuntimeEvent(c,{kind:'info',text:'prune skipped: checkpoint failed (the model did not call the checkpoint tool); folding by rule instead'});
  assert.equal(prunes(c)[0].status,'error');assert.match(prunes(c)[0].detail,/did not call the checkpoint tool/);assert.equal(c.transcript.pruneId,'');
  applyRuntimeEvent(c,{kind:'info',text:'context gathered one item per round; asking the model to plan and batch its next lookups'});
  const info=c.transcript.messages[0].events.filter(e=>e.kind==='info');
  assert.equal(info.length,1);assert.equal(info[0].status,'done');c.dispose();
});
test('a checkpoint cut off by the end of the turn is marked skipped',()=>{
  const c=turnController();c.sessions.loadHistory=()=>{};
  applyRuntimeEvent(c,{kind:'prune_start',prune:{Before:5000}});
  c.receive({type:'turn_complete',ok:true});
  assert.equal(prunes(c)[0].status,'skipped');assert.equal(c.transcript.pruneId,'');c.dispose();
});
test('bridge state carries the checkpoint model, the explorer and the trigger',()=>{
  const c=controller();c.hydrate=()=>{};
  c.applyState({pruner_model:'',explorer_provider:'openrouter',explorer_model:'cheap/one',prune_mode:'extreme',checkpoint_tokens:20000,checkpoints:3});
  assert.equal(c.meta.pruner,'');assert.equal(c.meta.explorer,'cheap/one');assert.equal(c.meta.explorerProvider,'openrouter');
  assert.equal(c.meta.checkpointTokens,20000);assert.equal(c.meta.checkpoints,3);assert.equal(c.meta.prunerModels,undefined);c.dispose();
});
test('choosing an explorer sends select_explorer, an empty choice turns it off',async()=>{
  const c=controller();const sent=[];c.command=async(type,payload)=>{sent.push([type,payload]);};
  await c.settings.selectExplorer('openrouter','cheap/one');await c.settings.selectExplorer('','');await c.settings.selectPruner('','');
  assert.deepEqual(JSON.parse(JSON.stringify(sent)),[['select_explorer',{provider:'openrouter',model:'cheap/one'}],['select_explorer',{provider:'',model:''}],['select_pruner',{provider:'',model:''}]]);
  c.dispose();
});
test('prune_end without a start still records the pass',()=>{
  const c=turnController();
  applyRuntimeEvent(c,{kind:'prune_end',prune:{Before:90000,After:40000,Rejected:['b1']}});
  assert.equal(prunes(c)[0].status,'done');assert.equal(prunes(c)[0].detail,'90000 to 40000 tokens, 1 rejected');c.dispose();
});
test('folding finished runs shows as one pruning activity with its result',()=>{
  const c=turnController();
  applyRuntimeEvent(c,{kind:'info',text:'context folded: 2 finished runs to run cards; originals via recall'});
  assert.equal(prunes(c)[0].name,'Folding finished work');assert.equal(prunes(c)[0].detail,'2 finished runs to run cards');
  applyRuntimeEvent(c,{kind:'prune_end',prune:{Before:218000,After:14000}});
  assert.equal(prunes(c).length,1);assert.equal(prunes(c)[0].status,'done');assert.equal(prunes(c)[0].detail,'218000 to 14000 tokens');c.dispose();
});
test('the bridge goal reaches the view and an unproven ending is flagged',()=>{
  const c=turnController();
  c.applyState({goal:{goal:'m1',intent:'send the apk',criteria:[{id:'K1',text:'phone has it',state:'failed',evidence:'m4'}]}});
  assert.equal(c.meta.goal.criteria[0].state,'failed');
  c.transcript.activeId='a1';
  applyRuntimeEvent(c,{kind:'info',text:'turn ended with the goal unproven: K1 failed'});
  const flagged=c.transcript.messages[0].events.find(e=>e.kind==='error');
  assert.equal(flagged.name,'Goal not proven: K1 failed');c.dispose();
});
test('a configured executable that does not exist falls back to the installed one',()=>{
  const fs=require('node:fs');const os=require('node:os');const path=require('node:path');
  const home=fs.mkdtempSync(path.join(os.tmpdir(),'axon-home-'));
  const name=process.platform==='win32'?'axon.exe':'axon';
  fs.mkdirSync(path.join(home,'.local','bin'),{recursive:true});fs.writeFileSync(path.join(home,'.local','bin',name),'');
  const old=process.env.SNAP_REAL_HOME;process.env.SNAP_REAL_HOME=home;
  try{
    const { resolveExecutable }=load({workspace:{workspaceFolders:[],getConfiguration:()=>({get:(k,f)=>f})}});
    const warnings=[];
    const missing=path.join(home,'AppData','Local','Axon','bin',name);
    assert.equal(resolveExecutable(missing,w=>warnings.push(w)),path.join(home,'.local','bin',name));
    assert.match(warnings[0],/does not exist; using/);
    const real=path.join(home,'.local','bin',name);
    assert.equal(resolveExecutable(real,w=>warnings.push(w)),real);assert.equal(warnings.length,1);
  }finally{ if(old===undefined) delete process.env.SNAP_REAL_HOME; else process.env.SNAP_REAL_HOME=old; }
});
test('model choice state from the bridge reaches the view',()=>{
  const c=controller();c.hydrate=()=>{};
  c.applyState({model:'z-ai/glm-5.2',favorites:['z-ai/glm-5.2'],route:'baidu/fp8',route_chosen:true,openrouter:true,model_controls:[{key:'magic_turbo',kind:'bool',label:'Magic turbo',quick:true}],model_options:{magic_turbo:true}});
  assert.deepEqual([...c.meta.favorites],['z-ai/glm-5.2']);assert.equal(c.meta.route,'baidu/fp8');assert.equal(c.meta.routeChosen,true);assert.equal(c.meta.openrouter,true);
  assert.equal(c.meta.modelControls.length,1);assert.equal(c.meta.modelControls[0].key,'magic_turbo');assert.equal(c.meta.modelOptions.magic_turbo,true);c.dispose();
});
test('setModelOpts forwards plug options to set_model_opts',async()=>{
  const c=controller();c.hydrate=()=>{};const sent=[];
  c.command=async(type,payload)=>{sent.push([type,payload]);return {};};
  await c.settings.setModelOpts({options:{magic_turbo:true}});
  assert.deepEqual(JSON.parse(JSON.stringify(sent)),[['set_model_opts',{options:{magic_turbo:true}}]]);
  c.dispose();
});
test('model catalog and endpoint requests retain the selected provider',async()=>{
  const c=controller();const sent=[];c.post=()=>{};
  c.command=async(type,payload)=>{sent.push([type,payload]);return {data:{}};};
  await c.models.search('sonnet','all','anthropic');
  await c.models.loadEndpoints('z-ai/glm-5.2','openrouter');
  assert.deepEqual(JSON.parse(JSON.stringify(sent)),[
    ['models',{provider:'anthropic',query:'sonnet',filter:''}],
    ['endpoints',{provider:'openrouter',model:'z-ai/glm-5.2'}]
  ]);
  c.dispose();
});
test('each dictation opens a fresh gateway connection, even after a final result',async()=>{
    const posts=[];const sockets=[];class FakeSocket{constructor(){this.sent=[];this.readyState=1;sockets.push(this);}send(m){this.sent.push(JSON.parse(m));}close(){this.readyState=3;this.onclose?.({code:1000});}}
  const d=new Dictation({config:()=>({get:(k,f)=>k==='dictationToken'?'token':f}),post:m=>posts.push(m),log(){},showError(){},WebSocket:FakeSocket});d.startHostMic=()=>{};
  await d.start();const first=sockets[0];first.onopen();
  assert.deepEqual(first.sent.map(m=>m.type),['auth','speech_start']);
  first.onmessage({data:JSON.stringify({type:'speech_ready'})});
  await d.stop();assert.equal(first.sent.at(-1).type,'speech_stop');
  first.onmessage({data:JSON.stringify({type:'speech_final',text:'hello'})});
  assert.equal(first.readyState,3);assert.ok(posts.some(m=>m.type==='dictationFinal'&&m.text==='hello'));
  await d.start();assert.equal(sockets.length,2);assert.equal(d.ws,sockets[1]);
  await d.start();assert.equal(sockets.length,3);assert.equal(sockets[1].readyState,3);assert.equal(d.ws,sockets[2]);
});
test('context is asked of the runtime between turns and deferred during one',async()=>{
  const c=controller();const posted=[];c.post=m=>posted.push(m);
  c.command=async type=>({data:{tokens:1,blocks:[],type}});
  c.busy=true;await c.loadContext();
  c.busy=false;await c.loadContext();
  assert.deepEqual(JSON.parse(JSON.stringify(posted)),[{type:'contextResults',data:null,busy:true},{type:'contextResults',data:{tokens:1,blocks:[],type:'context'},busy:false}]);
  c.dispose();
});
test('bridge state carries the explorer pool',()=>{
  const c=controller();c.hydrate=()=>{};
  c.applyState({explorer_model:'free/a',explorer_models:['free/b','free/c']});
  assert.equal(c.meta.explorer,'free/a');assert.deepEqual([...c.meta.explorerModels],['free/b','free/c']);c.dispose();
});
test('a new chat starts the view clean',async()=>{
  const c=controller();const posted=[];c.post=m=>posted.push(m);c.command=async()=>({});
  c.transcript.messages=[{id:'m1',role:'user',content:'old'}];c.transcript.activeId='a1';
  c.meta.usage={prompt:500,lastPrompt:9000,lastCompletion:300};c.meta.notice='old notice';c.meta.error='old error';
  await c.sessions.startNew();
  assert.equal(c.transcript.messages.length,0);assert.equal(c.transcript.activeId,'');
  assert.equal(c.meta.usage.lastPrompt,0);assert.equal(c.meta.usage.lastCompletion,0);
  assert.equal(c.meta.notice,'');assert.equal(c.meta.error,'');
  const history=posted.find(m=>m.type==='sessionHistory');assert.ok(history,'the view was not told to drop the old thread');assert.equal(history.messages.length,0);
  c.dispose();
});
test('a new chat reuses the empty chat instead of adding another',async()=>{
  const c=controller();const sent=[];c.post=()=>{};c.command=async(type,p)=>{sent.push(p.path);return {};};
  c.sessions.current='/s/empty.json';await c.sessions.startNew();
  assert.equal(sent.length,0,'an empty chat was left for another one');assert.equal(c.sessionPath,'/s/empty.json');
  c.sessions.current='/s/old.json';c.transcript.messages=[{id:'m1',role:'user',content:'old'}];
  c.meta.sessions=[{path:'/s/old.json',cwd:c.cwd(),turn:3},{path:'/s/other.json',cwd:'/elsewhere',turn:0},{path:'/s/empty.json',cwd:c.cwd(),turn:0}];
  await c.sessions.startNew();
  assert.deepEqual(sent,['/s/empty.json']);c.dispose();
});
test('explorer steps land on their explore row and survive a history reload',()=>{
  const c=turnController();
  c.transcript.messages[0].events.push({id:'scout-1',kind:'tool',name:'explore',status:'running'});
  applyRuntimeEvent(c,{kind:'tool_progress',tool:{ID:'scout-1',Name:'explore'},text:'free/a is exploring'});
  applyRuntimeEvent(c,{kind:'tool_progress',tool:{ID:'scout-1',Name:'explore'},text:'Read README.md'});
  applyRuntimeEvent(c,{kind:'tool_progress',tool:{ID:'other',Name:'explore'},text:'ignored'});
  assert.deepEqual([...c.transcript.messages[0].events[0].steps],['free/a is exploring','Read README.md']);
  assert.equal(c.meta.status,'Explore: Read README.md');
  const fs=require('node:fs'),os=require('node:os'),path=require('node:path');
  const file=path.join(fs.mkdtempSync(path.join(os.tmpdir(),'cx-')),'s.json');
  fs.writeFileSync(file,JSON.stringify({messages:[{id:'m1',role:'user',content:'q'},{id:'m2',role:'assistant',tool_calls:[{id:'scout-1',function:{name:'explore',arguments:'{}'}}]},{id:'m3',role:'tool',tool_call_id:'scout-1',content:'facts'}]}));
  c.ledger={rows:[{kind:'tool_progress',tool:{ID:'scout-1'},text:'Read README.md'},{kind:'tool_progress',tool:{ID:'scout-1'},text:'Reported 2 facts'}]};
  c.sessions.loadHistory(file);
  const row=c.transcript.messages.flatMap(m=>m.events||[]).find(e=>e.id==='scout-1');
  assert.deepEqual([...row.steps],['Read README.md','Reported 2 facts']);
  c.ledger=undefined;c.dispose();
});

test('each model reply keeps its own thinking, text and calls, in order',()=>{
  const c=turnController();
  const ev=(e)=>applyRuntimeEvent(c,e);
  ev({kind:'api_call'});ev({kind:'reasoning',text:'look first'});
  ev({kind:'tool_call',tool:{ID:'a',Name:'read_file',Args:'{}'}});ev({kind:'tool_call',tool:{ID:'b',Name:'grep',Args:'{}'}});
  ev({kind:'api_call'});ev({kind:'reasoning',text:'now edit'});ev({kind:'token',text:'Editing.'});
  ev({kind:'tool_call',tool:{ID:'c',Name:'edit',Args:'{}'}});
  ev({kind:'api_call'});ev({kind:'reasoning',text:'done'});ev({kind:'token',text:'Fixed.'});
  const m=c.transcript.messages.find((x)=>x.id===c.transcript.activeId);
  assert.deepEqual(m.events.map((e)=>[e.kind,e.reply,e.text||e.name]),[
    ['thinking',1,'look first'],['tool',1,'read_file'],['tool',1,'grep'],
    ['thinking',2,'now edit'],['text',2,'Editing.'],['tool',2,'edit'],['thinking',3,'done']]);
  assert.equal(m.content,'Fixed.');
  c.dispose();
});


test('the context limit becomes a -context-limit flag, and -1 leaves it to the config',()=>{
  const { configArgs }=load();
  const config=values=>({get:(key,fallback)=>key in values?values[key]:fallback});
  // The default is "not set here", so no flag: axon falls back to axon.yaml
  // and then to axon's own model.context_limit.
  assert.deepEqual([...configArgs(config({}))],[]);
  // 0 is a real request for no ceiling at all and must be passed through.
  assert.deepEqual([...configArgs(config({contextLimit:0}))],['-context-limit','0']);
  // A count is passed with -config, which still comes first.
  assert.deepEqual([...configArgs(config({contextLimit:250000,configPath:'C:/cfg/axon.yaml'}))],
    ['-config','C:/cfg/axon.yaml','-context-limit','250000']);
  // The agent behind the window is a pick: nothing picked is Coder.
  assert.deepEqual([...configArgs(config({agent:'C:/agents/axon.yaml'}))],['-agent','C:/agents/axon.yaml']);
  // Nonsense is ignored rather than spawning axon with a flag it rejects.
  assert.deepEqual([...configArgs(config({contextLimit:'nope'}))],[]);
  assert.deepEqual([...configArgs(config({contextLimit:-5}))],[]);
});

test('each chat owns its own axon process and session file',()=>{
  const spawned=[];
  const spawn=(exe,args,opts)=>{const c=new EventEmitter();c.stdout=new PassThrough();c.stderr=new PassThrough();c.stdin=new PassThrough();c.kill=()=>{};spawned.push({exe,args,env:opts.env});return c;};
  const { Chat }=load({workspace:{workspaceFolders:[],getConfiguration:()=>({get:(k,f)=>f})}},{child_process:{spawn}});
  const mk=(id)=>new Chat({workspaceState:{get:(k,d)=>d,update:async()=>{}}},{append(){},appendLine(){}},id);
  const first=mk('axon.chatView'), second=mk('axon.secondaryChatView');
  const paths=[];
  for(const chat of [first,second]){const start=chat.runtime.start.bind(chat.runtime);chat.runtime.start=(exe,args,opts,session)=>{paths.push(session);return start(exe,args,opts,session);};}
  first.sessions.pin();first.restart().catch(()=>{});
  second.sessions.pin();second.restart().catch(()=>{});

  assert.equal(spawned.length,2,'each chat starts one process');
  const [a,b]=paths;assert.equal(spawned[1].env.AXON_SESSION_PATH,undefined);
  assert.ok(b,'the second chat pins a session file of its own');
  assert.notEqual(a,b,'two chats must not write the same session file');
  assert.equal(spawned[0].exe,spawned[1].exe);

  first.dispose();second.dispose();
});

test('a chat starts its runtime once, on first show',async()=>{
  let starts=0;
  const child=new EventEmitter();child.stdout=new PassThrough();child.stderr=new PassThrough();child.kill=()=>{};
  const { Chat }=load({workspace:{workspaceFolders:[],getConfiguration:()=>({get:(k,f)=>f})}},{child_process:{spawn:()=>{starts++;return child;}}});
  const c=new Chat({workspaceState:{get:(k,d)=>d,update:async()=>{}}},{append(){},appendLine(){}});
  c.restart=async()=>{starts++;};
  await c.initialize();await c.initialize();await c.initialize();
  assert.equal(starts,1,'showing the chat again must not restart its runtime');
  c.dispose();
});

test('a new chat opens in the idle chat, never interrupting a running turn',async()=>{
  const { idleChatFor }=load({workspace:{workspaceFolders:[],getConfiguration:()=>({get:(k,f)=>f})}});
  const working={chatId:'axon.chatView',busy:true};
  const idle={chatId:'axon.secondaryChatView',busy:false};
  assert.equal(idleChatFor(working,[working,idle]),idle,'the busy chat must be left alone');
  assert.equal(idleChatFor(idle,[working,idle]),idle,'an idle chat starts its own new chat');
  const both=[{busy:true},{busy:true}];
  assert.equal(idleChatFor(both[0],both),undefined,'with both mid-turn there is nothing to open');
});

test('a busy chat still refuses to switch session underneath a running turn',async()=>{
  const c=controller();
  let switched=false;
  c.busy=true;
  c.command=async()=>{switched=true;};
  c.context={workspaceState:{get:(k,d)=>d,update:async()=>{}}};
  // Routing sends the new chat to an idle chat; on a busy one the switch is
  // still refused, because swapping the session mid-turn would corrupt it.
  await assert.rejects(()=>c.sessions.startNew(),/Stop the active turn/);
  assert.equal(switched,false,'a busy chat must not switch sessions mid-turn');
});

test('image attachments require a vision-capable model while file attachments work on any model',async()=>{
  const c=controller();c.ensureLedger=()=>{};
  try {
    const calls=[];
    c.command=async(type,payload)=>{calls.push({type,payload});return {ok:true};};
    c.applyState({provider:'openrouter',model:'deepseek/deepseek-v3',vision:false,session:{cwd:'C:\\p'}});
    assert.equal(c.meta.vision,false);
    await assert.rejects(()=>c.ask('check screenshot',{images:['C:\\p\\shot.png'],files:[]}),/does not support image input/);
    assert.equal(calls.length,0);
    await c.ask('check log',{images:[],files:['C:\\p\\app.log']});
    assert.deepEqual(JSON.parse(JSON.stringify(calls[0])),{type:'step',payload:{text:'check log',files:['C:\\p\\app.log']}});
    c.busy=false;
    c.applyState({provider:'anthropic',model:'claude-sonnet-4.5',vision:true,session:{cwd:'C:\\p'}});
    assert.equal(c.meta.vision,true);
    await c.ask('compare UI',{images:['C:\\p\\ui.png'],files:['C:\\p\\spec.md']});
    assert.deepEqual(JSON.parse(JSON.stringify(calls[1])),{type:'step',payload:{text:'compare UI',images:['C:\\p\\ui.png'],files:['C:\\p\\spec.md']}});
  } finally {
    c.dispose();
  }
});

test('every image a call takes or looks at shows on its row, live and after a reload',()=>{
  const fs=require('node:fs'),os=require('node:os'),path=require('node:path');
  const dir=fs.mkdtempSync(path.join(os.tmpdir(),'cx-img-'));
  const png=name=>{const f=path.join(dir,name);fs.writeFileSync(f,'png');return f;};
  const c=turnController();c.meta.cwd=dir;
  const journal=[];c.recordEvent=e=>journal.push(e);
  const posts=[];c.post=m=>posts.push(m);
  const names=id=>(c.transcript.messages.flatMap(m=>m.events||[]).find(e=>e.id===id).images||[]).map(i=>i.name).join(' ');
  const call=(id,name,args)=>applyRuntimeEvent(c,{kind:'tool_call',tool:{ID:id,Name:name,Args:JSON.stringify(args)}});
  const done=(id,name,result)=>applyRuntimeEvent(c,{kind:'tool_result',tool:{ID:id,Name:name,Result:result}});

  call('s','screenshot',{target:'index.html'});
  const desktop=png('desktop.png');
  applyRuntimeEvent(c,{kind:'tool_progress',tool:{ID:'s',Name:'screenshot'},text:`[screenshot saved to ${desktop}]`});
  assert.equal(names('s'),'desktop.png','not shown while the call still runs');
  assert.equal(c.transcript.messages[0].events[0].steps,undefined);
  assert.ok(!JSON.stringify(posts).includes('base64'),'pixels must not ride on message updates');
  const phone=png('phone.png');
  const shot=JSON.stringify({results:[{file:desktop},{file:phone}]})+`\n[screenshot saved to ${desktop}]`;
  done('s','screenshot',shot);
  assert.equal(names('s'),'desktop.png phone.png');

  call('v','view_image',{path:'phone.png'});assert.equal(names('v'),'phone.png');
  call('b','brother',{prompt:'ok?',artifacts:[desktop,'notes.md']});assert.equal(names('b'),'desktop.png');

  const old=png('old.png');fs.utimesSync(old,1,1);
  call('x','bash',{command:'node render.js'});png('made.png');
  done('x','bash','exit_code: 0\nold.png\nwrote made.png');
  assert.equal(names('x'),'made.png');
  call('g','glob',{pattern:'*.png'});done('g','glob','made.png');assert.equal(names('g'),'');

  const file=path.join(dir,'s.json');
  const tool=(id,name,args,content)=>[{id:'a'+id,role:'assistant',tool_calls:[{id,function:{name,arguments:JSON.stringify(args)}}]},{id:'r'+id,role:'tool',tool_call_id:id,content}];
  fs.writeFileSync(file,JSON.stringify({cwd:dir,messages:[{id:'u',role:'user',content:'q'},...tool('s','screenshot',{},shot),...tool('v','view_image',{path:'phone.png'},'shown'),...tool('x','bash',{command:'node render.js'},'wrote made.png')]}));
  c.ledger={rows:journal.filter(e=>e.kind==='tool_progress'&&e.tool.ID==='x')};
  c.sessions.loadHistory(file);
  assert.equal(names('s'),'desktop.png phone.png');assert.equal(names('v'),'phone.png');assert.equal(names('x'),'made.png');
  c.ledger=undefined;c.dispose();
});
test('files a turn makes or downloads get a card, live and after a reload',async()=>{
  const fs=require('node:fs'),os=require('node:os'),path=require('node:path');
  const dir=fs.mkdtempSync(path.join(os.tmpdir(),'cx-files-')),downloads=path.join(dir,'Downloads'),sub=path.join(dir,'sub');
  fs.mkdirSync(downloads);fs.mkdirSync(sub);
  const put=(folder,name,data='data')=>{const f=path.join(folder,name);fs.writeFileSync(f,data);return f;};
  put(downloads,'mine.pdf');
  const c=turnController();c.meta.cwd=dir;c.downloads.dir=downloads;c.busy=true;
  c.transcript.messages[0].createdAt=new Date().toISOString();
  const journal=[];c.recordEvent=e=>journal.push(e);
  const names=id=>(c.transcript.messages.flatMap(m=>m.events||[]).find(e=>e.id===id).files||[]).map(f=>f.name).sort().join(', ');
  const call=(id,name,args)=>applyRuntimeEvent(c,{kind:'tool_call',tool:{ID:id,Name:name,Args:JSON.stringify(args)}});
  const done=(id,name,result)=>applyRuntimeEvent(c,{kind:'tool_result',tool:{ID:id,Name:name,Result:result}});

  const old=put(dir,'old.pdf');
  const stat=fs.statSync;fs.statSync=(f,...r)=>{assert.ok(!/^[\\/]{2}/.test(String(f)),'touched a network path: '+f);const s=stat(f,...r);if(f===old)s.mtimeMs=s.birthtimeMs=1;return s;};
  try{
    call('x','bash',{command:'cd sub && curl -O https://example.com/a/data.zip && python "make report.py"'});
    put(sub,'data.zip');put(dir,'my report.pdf');put(dir,'main.go');
    done('x','bash','old.pdf main.go\nsaved "my report.pdf"');
    assert.equal(names('x'),'data.zip, my report.pdf');

    c.downloads.watch();
    call('k','click',{uid:'1'});
    put(downloads,'Unconfirmed 1.crdownload');put(downloads,'empty.pdf','');
    c.downloads.scan();assert.equal(names('k'),'');assert.equal(c.downloads.watching.pending,true);
    fs.renameSync(path.join(downloads,'Unconfirmed 1.crdownload'),path.join(downloads,'invoice [1].pdf'));
    for(let i=0;i<40&&!names('k');i++)await new Promise(r=>setTimeout(r,25));
    assert.equal(names('k'),'invoice [1].pdf','the folder watcher did not show the download');

    put(dir,'out.json');c.transcript.messages[0].content='Done: `out.json`, see also old.pdf';
    c.sessions.loadHistory=()=>{};
    c.receive({type:'turn_complete',ok:true});
    assert.equal(names('k'),'invoice [1].pdf, out.json');assert.equal(c.downloads.watching,undefined);

    delete c.sessions.loadHistory;
    const file=put(dir,'s.json',JSON.stringify({cwd:dir,messages:[{id:'u',role:'user',content:'q'},{id:'a',role:'assistant',tool_calls:[{id:'k',function:{name:'click',arguments:'{}'}}]},{id:'r',role:'tool',tool_call_id:'k',content:'ok'}]}));
    c.ledger={rows:journal.filter(e=>e.kind==='tool_progress'),close(){}};
    c.sessions.loadHistory(file);
    assert.equal(names('k'),'invoice [1].pdf, out.json');assert.equal(c.transcript.messages[1].events[0].steps,undefined);
  }finally{fs.statSync=stat;c.ledger=undefined;c.dispose();}
});
test('a program is only shown in its folder, never started',async()=>{
  const fs=require('node:fs'),os=require('node:os'),path=require('node:path');
  const dir=fs.mkdtempSync(path.join(os.tmpdir(),'cx-open-')),did=[];
  const vscode={workspace:{workspaceFolders:[],getConfiguration:()=>({get:(k,f)=>f})},Uri:{file:f=>f},
    env:{openExternal:async f=>did.push('open '+path.basename(f))},commands:{executeCommand:async(n,f)=>did.push(n+' '+path.basename(f))}};
  const { openFile }=load(vscode);
  for(const name of ['a.pdf','setup.exe','run.bat']){fs.writeFileSync(path.join(dir,name),'x');await openFile(path.join(dir,name));}
  assert.deepEqual(did,['open a.pdf','revealFileInOS setup.exe','revealFileInOS run.bat']);
});

test('after an axon switch an idle chat restarts at once and a working one when its turn ends',async()=>{
  const { Chat }=load({workspace:{workspaceFolders:[],getConfiguration:()=>({get:(k,f)=>f})}});
  const make=()=>{const c=new Chat({workspaceState:{get:(k,d)=>d,update:async()=>{}}},{append(){},appendLine(){}});c.restarts=0;c.restart=async()=>{c.restarts++;};return c;};
  const idle=make(),working=make(),unopened=make();
  idle.started=working.started=true;working.busy=true;
  for(const c of [idle,working,unopened]) c.restartWhenIdle();
  assert.deepEqual([idle.restarts,working.restarts,unopened.restarts],[1,0,0]);
  working.busy=false;
  await new Promise(r=>setTimeout(r,1100));
  assert.equal(working.restarts,1);
  assert.equal(idle.effectiveEnv('').AXON_NO_AUTO_UPDATE,'1','the UI asks; its runtime must not update by itself');
  for(const c of [idle,working,unopened]) c.dispose();
});
