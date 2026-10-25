const { test }=require('node:test');
const assert=require('node:assert/strict');
const { EventEmitter }=require('node:events');
const { PassThrough }=require('node:stream');
const { load }=require('./harness.cjs');
function controller(overrides={}) {
  const vscode={workspace:{workspaceFolders:[],getConfiguration:()=>({get:(key,fallback)=>fallback})}};
  const { CortexController }=load(vscode,overrides);
  return new CortexController({workspaceState:{get:(k,d)=>d,update:async()=>{}}},{append(){},appendLine(){}});
}
test('session or model changes cannot interrupt an active turn',async()=>{
  const c=controller();c.busy=true;
  for(const action of [()=>c.newChat(),()=>c.selectSession('another'),()=>c.selectModel('provider','model'),()=>c.changeCwd('new'),()=>c.resetSession()]) await assert.rejects(action,/Stop the active turn/);
  c.dispose();
});
test('failed session switch preserves the selected session',async()=>{
  const c=controller();c.sessionPath='original';c.meta.sessionPath='original';c.command=async()=>{throw Error('switch rejected');};
  await assert.rejects(()=>c.selectSession('replacement'),/switch rejected/);
  assert.equal(c.sessionPath,'original');assert.equal(c.meta.sessionPath,'original');c.dispose();
});
test('stdout decodes fragmented UTF-8 before parsing protocol records',async()=>{
  const child=new EventEmitter();child.stdout=new PassThrough();child.stderr=new PassThrough();child.kill=()=>{};
  const c=controller({child_process:{spawn:()=>child}});const received=[];
  c.handleProtocol=message=>{received.push(message);c.ready=true;clearTimeout(c.startTimer);c.resolveStart();};
  const started=c.startRuntime();
  const bytes=Buffer.from(JSON.stringify({type:'ready',text:'Türkçe: ğüşiöç ✓'})+'\n');
  for(let i=0;i<bytes.length;i++)child.stdout.write(bytes.subarray(i,i+1));
  await started;assert.equal(received.length,1);assert.equal(received[0].text,'Türkçe: ğüşiöç ✓');c.dispose();
});
function turnController(){
  const c=controller();c.post=()=>{};c.hydrate=()=>{};c.activeAssistantId='a1';
  c.messages=[{id:'a1',role:'assistant',content:'',events:[],status:'running'}];
  return c;
}
const prunes=c=>c.messages[0].events.filter(e=>e.kind==='prune');
test('background category review shows as one pruning activity',()=>{
  const c=turnController();
  c.handleRuntimeEvent({kind:'info',text:'background category review started: 31000 estimated tokens, full active context'});
  assert.equal(prunes(c)[0].status,'running');assert.match(prunes(c)[0].detail,/31000/);
  c.handleRuntimeEvent({kind:'prune_end',prune:{Before:31000,After:12000}});
  assert.equal(prunes(c).length,1);assert.equal(prunes(c)[0].status,'done');assert.equal(prunes(c)[0].detail,'31000 to 12000 tokens');
  c.dispose();
});
test('prune_end without a start still records the pass',()=>{
  const c=turnController();
  c.handleRuntimeEvent({kind:'prune_end',prune:{Before:90000,After:40000,Rejected:['b1']}});
  assert.equal(prunes(c)[0].status,'done');assert.equal(prunes(c)[0].detail,'90000 to 40000 tokens, 1 rejected');c.dispose();
});
test('a review cut off by the end of the turn is marked skipped',()=>{
  const c=turnController();c.loadCanonicalHistory=()=>{};
  c.handleRuntimeEvent({kind:'info',text:'background category review started: 5000 estimated tokens, full active context'});
  c.handleProtocol({type:'turn_complete',ok:true});
  assert.equal(prunes(c)[0].status,'skipped');assert.equal(c.activePruneId,'');c.dispose();
});
test('failed or discarded reviews close the activity, other notices are listed',()=>{
  const c=turnController();
  c.handleRuntimeEvent({kind:'info',text:'background category review started: 5000 estimated tokens, full active context'});
  c.handleRuntimeEvent({kind:'error',text:'category review skipped; context retained',error:'all reviewers failed'});
  assert.equal(prunes(c)[0].status,'error');
  c.handleRuntimeEvent({kind:'info',text:'background category review started: 6000 estimated tokens, full active context'});
  c.handleRuntimeEvent({kind:'info',text:'category review discarded: task or context changed'});
  assert.equal(prunes(c)[1].status,'skipped');
  c.handleRuntimeEvent({kind:'info',text:'context gathered one item per round; asking the model to plan and batch its next lookups'});
  const info=c.messages[0].events.filter(e=>e.kind==='info');
  assert.equal(info.length,1);assert.equal(info[0].status,'done');c.dispose();
});
test('bridge state exposes the free pruner pool',()=>{
  const c=controller();c.hydrate=()=>{};
  c.applyState({pruner_model:'a:free + b:free',pruner_models:['a:free','b:free']});
  assert.deepEqual([...c.meta.prunerModels],['a:free','b:free']);c.dispose();
});
test('folding finished runs shows as one pruning activity with its result',()=>{
  const c=turnController();
  c.handleRuntimeEvent({kind:'info',text:'context folded: 2 finished runs to run cards; originals via recall'});
  assert.equal(prunes(c)[0].name,'Folding finished work');assert.equal(prunes(c)[0].detail,'2 finished runs to run cards');
  c.handleRuntimeEvent({kind:'prune_end',prune:{Before:218000,After:14000}});
  assert.equal(prunes(c).length,1);assert.equal(prunes(c)[0].status,'done');assert.equal(prunes(c)[0].detail,'218000 to 14000 tokens');c.dispose();
});
test('enrichment shows as a trimming activity',()=>{
  const c=turnController();
  c.handleRuntimeEvent({kind:'info',text:'context enriched: 11 blocks trimmed to what the goal needs; originals via recall'});
  assert.equal(prunes(c)[0].name,'Trimming context');assert.equal(prunes(c)[0].detail,'11 blocks trimmed to what the goal needs');
  c.handleRuntimeEvent({kind:'prune_end',prune:{Before:30000,After:12000}});
  assert.equal(prunes(c)[0].status,'done');c.dispose();
});
test('the bridge goal reaches the view and an unproven ending is flagged',()=>{
  const c=turnController();
  c.applyState({goal:{goal:'m1',intent:'send the apk',criteria:[{id:'K1',text:'phone has it',state:'failed',evidence:'m4'}]}});
  assert.equal(c.meta.goal.criteria[0].state,'failed');
  c.activeAssistantId='a1';
  c.handleRuntimeEvent({kind:'info',text:'turn ended with the goal unproven: K1 failed'});
  const flagged=c.messages[0].events.find(e=>e.kind==='error');
  assert.equal(flagged.name,'Goal not proven: K1 failed');c.dispose();
});
test('a configured executable that does not exist falls back to the installed one',()=>{
  const fs=require('node:fs');const os=require('node:os');const path=require('node:path');
  const home=fs.mkdtempSync(path.join(os.tmpdir(),'cortex-home-'));
  const name=process.platform==='win32'?'cortex.exe':'cortex';
  fs.mkdirSync(path.join(home,'.local','bin'),{recursive:true});fs.writeFileSync(path.join(home,'.local','bin',name),'');
  const old=process.env.SNAP_REAL_HOME;process.env.SNAP_REAL_HOME=home;
  try{
    const { resolveExecutable }=load({workspace:{workspaceFolders:[],getConfiguration:()=>({get:(k,f)=>f})}});
    const warnings=[];
    const missing=path.join(home,'AppData','Local','Cortex','bin',name);
    assert.equal(resolveExecutable(missing,w=>warnings.push(w)),path.join(home,'.local','bin',name));
    assert.match(warnings[0],/does not exist; using/);
    const real=path.join(home,'.local','bin',name);
    assert.equal(resolveExecutable(real,w=>warnings.push(w)),real);assert.equal(warnings.length,1);
  }finally{ if(old===undefined) delete process.env.SNAP_REAL_HOME; else process.env.SNAP_REAL_HOME=old; }
});
test('model choice state from the bridge reaches the view',()=>{
  const c=controller();c.hydrate=()=>{};
  c.applyState({model:'z-ai/glm-5.2',favorites:['z-ai/glm-5.2'],route:'baidu/fp8',route_auto:true,openrouter:true});
  assert.deepEqual([...c.meta.favorites],['z-ai/glm-5.2']);assert.equal(c.meta.route,'baidu/fp8');assert.equal(c.meta.routeAuto,true);assert.equal(c.meta.openrouter,true);c.dispose();
});
test('each dictation opens a fresh gateway connection, even after a final result',async()=>{
  const c=controller();const posts=[];c.post=m=>posts.push(m);c.gatewayToken=()=>'token';c.startHostMic=()=>{};
  const sockets=[];c.WebSocket=class{constructor(){this.sent=[];this.readyState=1;sockets.push(this);}send(m){this.sent.push(JSON.parse(m));}close(){this.readyState=3;this.onclose?.({code:1000});}};
  await c.startDictation();const first=sockets[0];first.onopen();
  assert.deepEqual(first.sent.map(m=>m.type),['auth','speech_start']);
  first.onmessage({data:JSON.stringify({type:'speech_ready'})});
  await c.stopDictation();assert.equal(first.sent.at(-1).type,'speech_stop');
  first.onmessage({data:JSON.stringify({type:'speech_final',text:'hello'})});
  assert.equal(first.readyState,3);assert.ok(posts.some(m=>m.type==='dictationFinal'&&m.text==='hello'));
  await c.startDictation();assert.equal(sockets.length,2);assert.equal(c.dictationWs,sockets[1]);
  await c.startDictation();assert.equal(sockets.length,3);assert.equal(sockets[1].readyState,3);assert.equal(c.dictationWs,sockets[2]);
  c.dispose();
});
