const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');const os=require('node:os');const path=require('node:path');const {once}=require('node:events');
const {EventLedger}=require('../event-ledger');
test('journal preserves every raw event, restores history and isolates sessions',async()=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'cortex-ledger-'));
 const log=new EventLedger(dir,'session-a');
 log.append({kind:'turn_start',turn:1});
 for(let i=0;i<3;i++)log.append({kind:'token',turn:1,text:'part'+i});
 log.append({kind:'future_event',turn:1,data:{preserved:true}});
 assert.equal(log.rows.length,3);assert.equal(log.rows[1].chunks,3);assert.equal(log.rows[1].text,'part0part1part2');
 const file=log.path;log.close();await once(log.stream,'close');
 const raw=fs.readFileSync(file,'utf8').trim().split('\n').map(JSON.parse);
 assert.equal(raw.length,5);assert.equal(raw[4].data.preserved,true);
 const restored=new EventLedger(dir,'session-a');assert.equal(restored.rows.length,3);assert.equal(restored.rows[1].chunks,3);
 const other=new EventLedger(dir,'session-b');assert.equal(other.rows.length,0);assert.notEqual(other.path,file);
 restored.close();other.close();await Promise.all([once(restored.stream,'close'),once(other.stream,'close')]);
 fs.rmSync(dir,{recursive:true,force:true});
});
