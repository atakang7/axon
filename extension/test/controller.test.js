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
