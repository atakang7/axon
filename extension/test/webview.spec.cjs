const { test, expect }=require('@playwright/test');
const fs=require('node:fs');
const { html,fixture }=require('./harness.cjs');
async function mount(page, state=fixture(),saved={}) {
  await page.evaluate(saved=>{window.sent=[];window.saved=saved;window.acquireVsCodeApi=()=>({postMessage:m=>window.sent.push(m),getState:()=>window.saved,setState:s=>{window.saved=s;}});},saved);
  await page.setContent(html());
  await emit(page,{type:'hydrate',state});
}
async function emit(page,message){await page.evaluate(m=>window.postMessage(m,'*'),message);await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))));}
test('history fills the panel instead of collapsing into a clipped row',async({page})=>{
  await mount(page);await page.getByRole('button',{name:'Back to chats'}).click();
  await expect(page.locator('.chat-row')).toHaveCount(4);
  const main=await page.locator('main').boundingBox();expect(main.height).toBeGreaterThan(750);
  const last=await page.getByRole('button',{name:'Add a new feature'}).boundingBox();expect(last.y+last.height).toBeLessThan(940);
  await page.screenshot({path:'test-results/history-fixed.png'});
});
test('the composer remains reachable at narrow widths and short heights',async({page})=>{
  await mount(page);for(const size of [{width:320,height:640},{width:474,height:400},{width:474,height:940}]){
    await page.setViewportSize(size);await expect(page.getByRole('textbox',{name:'Message Cortex'})).toBeVisible();
    const box=await page.locator('#composerWrap').boundingBox();expect(box.height).toBeGreaterThan(65);expect(box.y+box.height).toBeLessThanOrEqual(size.height+1);
    expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
  }
  await page.screenshot({path:'test-results/conversation-fixed.png'});
});
test('send, IME composition, stop, streaming and final response work',async({page})=>{
  const state=fixture();await mount(page,state);const prompt=page.getByRole('textbox',{name:'Message Cortex'});await prompt.fill('Explain this project');
  await prompt.dispatchEvent('keydown',{key:'Enter',isComposing:true});expect(await page.evaluate(()=>window.sent.filter(m=>m.type==='ask').length)).toBe(0);
  await prompt.press('Enter');expect(await page.evaluate(()=>window.sent.filter(m=>m.type==='ask').length)).toBe(1);await expect(prompt).toHaveValue('');
  await emit(page,{type:'message',message:{id:'user-1',role:'user',content:'Explain this project'}});
  await emit(page,{type:'message',message:{id:'assistant-1',role:'assistant',content:'',status:'running',events:[]}});
  await emit(page,{type:'meta',meta:{...state.meta,status:'Writing response'},busy:true});
  await expect(page.getByRole('button',{name:'Stop current turn'})).toBeVisible();await page.getByRole('button',{name:'Stop current turn'}).click();expect(await page.evaluate(()=>window.sent.some(m=>m.type==='cancel'))).toBe(true);
  await emit(page,{type:'assistantDelta',id:'assistant-1',text:'The project uses a small runtime.'});
  await expect(page.locator('.message.assistant')).toContainText('small runtime');
  await emit(page,{type:'messageUpdate',message:{id:'assistant-1',role:'assistant',content:'The project uses a small runtime.',status:'done',events:[]}});
  await emit(page,{type:'meta',meta:state.meta,busy:false});await expect(page.getByRole('button',{name:'Send message'})).toBeVisible();
});
test('completed messages keep their DOM identity while a response streams',async({page})=>{
  const state=fixture();state.messages=[{id:'previous',role:'assistant',content:'Previous answer.',status:'done',events:[]},{id:'current',role:'assistant',content:'New',status:'running',events:[]}];await mount(page,state);
  await page.evaluate(()=>{window.previousNode=document.querySelector('[data-message-id="previous"]');});
  await emit(page,{type:'assistantDelta',id:'current',text:' answer.'});
  expect(await page.evaluate(()=>window.previousNode===document.querySelector('[data-message-id="previous"]'))).toBe(true);
});
test('history selection from Activity restores a visible conversation',async({page})=>{
  await mount(page);await page.getByRole('tab',{name:'Activity'}).click();await emit(page,{type:'sessionHistory',messages:[{id:'restored',role:'assistant',content:'Restored conversation',status:'done',events:[]}]});
  await expect(page.getByRole('tab',{name:'Conversation',exact:true})).toHaveAttribute('aria-selected','true');
  await expect(page.locator('.message.assistant')).toContainText('Restored conversation');await expect(page.getByRole('textbox',{name:'Message Cortex'})).toBeVisible();
});
test('search and drafts survive live state updates and controls restore focus',async({page})=>{
  const state=fixture();await mount(page,state,{draft:'Unsent draft'});await expect(page.getByRole('textbox',{name:'Message Cortex'})).toHaveValue('Unsent draft');
  await page.getByRole('button',{name:'Back to chats'}).click();const search=page.getByRole('searchbox',{name:'Search saved conversations'});await search.fill('test');await emit(page,{type:'meta',meta:state.meta,busy:false});await expect(search).toBeFocused();await expect(search).toHaveValue('test');await expect(page.locator('.chat-row')).toHaveCount(1);
  await page.keyboard.press('Alt+1');await page.getByRole('button',{name:'Cortex controls',exact:true}).click();await expect(page.getByRole('dialog')).toBeVisible();await page.keyboard.press('Shift+Tab');expect(await page.locator('#sheet').evaluate(e=>e.contains(document.activeElement))).toBe(true);await page.keyboard.press('Escape');await expect(page.getByRole('button',{name:'Cortex controls',exact:true})).toBeFocused();
});
test('runtime errors are visible and offer an actual reconnect action',async({page})=>{
  const state=fixture();state.meta.error='Runtime could not start.';await mount(page,state);await expect(page.getByRole('alert')).toContainText('Runtime could not start.');await page.getByRole('button',{name:'Reconnect',exact:true}).click();expect(await page.evaluate(()=>window.sent.some(m=>m.type==='restart'))).toBe(true);
});
test('markdown code is readable and runtime events remain inspectable',async({page})=>{
  const state=fixture();state.messages=[{id:'code',role:'assistant',content:'Use this command:\n\n```sh\ngo test ./...\n```',status:'done',events:[{id:'tool',kind:'tool',name:'exec',args:{command:'go test ./...'},result:'ok',status:'done'}]}];state.events=[{id:'event',kind:'future_kind',time:new Date().toISOString(),text:'preserved event'}];await mount(page,state);
  await expect(page.locator('pre code')).toHaveText('go test ./...');await expect(page.getByRole('button',{name:'Copy code block'})).toBeVisible();
  await page.getByRole('tab',{name:/Activity/}).click();await expect(page.getByText('future kind',{exact:true})).toBeVisible();await page.getByText('future kind',{exact:true}).click();await expect(page.getByRole('region').or(page.locator('.event-card[open] pre')).last()).toContainText('future_kind');
});
test('conversation and activity have no serious accessibility violations',async({page})=>{
  await mount(page);await page.evaluate(fs.readFileSync(require.resolve('axe-core/axe.min.js'),'utf8'));
  for(const view of ['Conversation','Activity']) { await page.getByRole('tab',{name:new RegExp('^'+view)}).click();const result=await page.evaluate(()=>axe.run(document,{runOnly:{type:'tag',values:['wcag2a','wcag2aa','wcag21aa']}}));expect(result.violations.map(v=>({id:v.id,nodes:v.nodes.map(n=>n.target)}))).toEqual([]); }
});
test('the pruner control shows the free review pool and offers only free models',async({page})=>{
  const state=fixture();Object.assign(state.meta,{provider:'openrouter',model:'paid/main',prunerProvider:'openrouter',pruner:'a/one:free + b/two:free',prunerModels:['a/one:free','b/two:free'],providers:{openrouter:['paid/main','a/one:free','b/two:free']}});
  state.messages=[{id:'r',role:'assistant',content:'done',status:'done',events:[{id:'read',kind:'tool',name:'read',args:{files:[{path:'a/x.go'},{path:'b/y.go'}]},result:'ok',status:'done'}]}];
  await mount(page,state);await expect(page.getByText('2 files: x.go, y.go')).toBeVisible();
  await page.getByRole('button',{name:'Cortex controls',exact:true}).click();await page.getByRole('button',{name:'Setup',exact:true}).click();
  const pruner=page.getByRole('combobox',{name:'Context pruner'});
  await expect(pruner.locator('option:checked')).toHaveText('Free review pool: a/one:free + b/two:free');
  await expect(pruner.locator('option:not([disabled])')).toHaveText(['a/one:free','b/two:free']);
});
test('the goal bar shows each criterion and its proof state',async({page})=>{
  const state=fixture();state.meta.goal={goal:'m1',intent:'send the apk to the phone',criteria:[{id:'K1',text:'phone apk has the local size',state:'met',evidence:'m9',oracle:'ssh phone stat'},{id:'K2',text:'apk installs',state:'failed',evidence:'m12'}]};
  await mount(page,state);
  await expect(page.getByText('Goal: send the apk to the phone')).toBeVisible();
  await expect(page.getByLabel('K1 met: phone apk has the local size')).toHaveText('K1 ✓');
  await expect(page.getByLabel('K2 failed: apk installs')).toHaveText('K2 ✗');
  const none=fixture();await mount(page,none);await expect(page.locator('#goal')).toBeHidden();
});
test('models: favorites, search, and providers with the automatic choice',async({page})=>{
  const state=fixture();Object.assign(state.meta,{provider:'openrouter',model:'z-ai/glm-5.2',favorites:['z-ai/glm-5.2'],route:'baidu/fp8',routeAuto:true,openrouter:true});
  await mount(page,state);
  await page.getByRole('button',{name:'Cortex controls',exact:true}).click();await page.getByRole('button',{name:'Setup',exact:true}).click();
  expect(await page.evaluate(()=>window.sent.some(m=>m.type==='modelsSearch'))).toBe(true);
  await emit(page,{type:'modelResults',data:{favorites:[{id:'z-ai/glm-5.2',name:'Z.ai: GLM 5.2',prompt:3.4e-8,completion:7e-6}],models:[{id:'qwen/qwen3-coder',name:'Qwen3 Coder',prompt:2e-7,completion:8e-7}]}});
  await emit(page,{type:'endpointResults',data:{model:'z-ai/glm-5.2',auto:'baidu/fp8',profile:{input:30000,output:1500,hit_rate:0.6},endpoints:[
    {tag:'wafer/us',prompt:3.4e-8,completion:7e-6,cache_read:3.3e-8,cost_per_request:0.0115,eligible:true,uptime:100},
    {tag:'baidu/fp8',prompt:1.9e-7,completion:5.9e-7,cache_read:3.5e-8,cost_per_request:0.0038,eligible:true,uptime:100},
    {tag:'tiny',prompt:1e-8,completion:1e-8,cache_read:0,cost_per_request:0.0001,eligible:false,uptime:-1}]}});
  await expect(page.getByRole('button',{name:'Remove from favorites: z-ai/glm-5.2'})).toBeVisible();
  await expect(page.getByRole('button',{name:'Auto: cheapest for your usage baidu/fp8 · $0.0038/request'})).toHaveAttribute('aria-pressed','true');
  await expect(page.getByRole('button',{name:/^tiny /})).toBeDisabled();
  await page.getByRole('button',{name:'Use qwen/qwen3-coder'}).click();
  expect(await page.evaluate(()=>window.sent.some(m=>m.type==='selectModel'&&m.model==='qwen/qwen3-coder'))).toBe(true);
  await page.getByRole('button',{name:/^wafer\/us /}).click();
  expect(await page.evaluate(()=>window.sent.some(m=>m.type==='selectRoute'&&m.route==='wafer/us'))).toBe(true);
  const search=page.getByRole('searchbox',{name:'Search OpenRouter models'});await search.fill('qwen');
  await expect.poll(()=>page.evaluate(()=>window.sent.filter(m=>m.type==='modelsSearch').pop()?.query)).toBe('qwen');
});
test('the free filter asks for free models and the pruner offers every free model',async({page})=>{
  const state=fixture();Object.assign(state.meta,{provider:'openrouter',model:'z-ai/glm-5.2',favorites:[],openrouter:false,providers:{openrouter:['z-ai/glm-5.2']}});
  await mount(page,state);
  await page.getByRole('button',{name:'Cortex controls',exact:true}).click();await page.getByRole('button',{name:'Setup',exact:true}).click();
  await emit(page,{type:'modelResults',data:{models:[{id:'a/x',name:'A X',prompt:1e-6,completion:2e-6}],free:[{id:'nvidia/nemotron-3.5-super-vl:free',name:'Nemotron'},{id:'dots-studio/dots-3-note-preview:free',name:'Dots'}]}});
  await page.getByRole('button',{name:'Free',exact:true}).click();
  await expect.poll(()=>page.evaluate(()=>window.sent.filter(m=>m.type==='modelsSearch').pop()?.filter)).toBe('free');
  await emit(page,{type:'modelResults',data:{models:[{id:'z/coder:free',name:'Z Coder (free)',prompt:0,completion:0}],free:[{id:'nvidia/nemotron-3.5-super-vl:free',name:'Nemotron'},{id:'dots-studio/dots-3-note-preview:free',name:'Dots'}]}});
  await expect(page.getByRole('button',{name:'Use z/coder:free'})).toBeVisible();
  await expect(page.getByText('z/coder:free · in free · out free/M')).toBeVisible();
  const pruner=page.getByRole('combobox',{name:'Context pruner'});
  await expect(pruner.locator('option',{hasText:'dots-studio/dots-3-note-preview:free'})).toHaveCount(1);
});
test('dictation partials replace each other and a second dictation starts clean',async({page})=>{
  await mount(page);const prompt=page.getByRole('textbox',{name:'Message Cortex'});await prompt.fill('Fix');
  await prompt.evaluate(el=>{el.selectionStart=el.selectionEnd=el.value.length;});
  await emit(page,{type:'dictationState',recording:true,disabled:false,host:true});
  for(const text of ['the','the login','the login bug']) await emit(page,{type:'dictationPartial',text});
  await expect(prompt).toHaveValue('Fix the login bug');
  await emit(page,{type:'dictationState',recording:false,disabled:false});
  await emit(page,{type:'dictationFinal',text:'the login bug.'});
  await expect(prompt).toHaveValue('Fix the login bug.');
  await page.getByRole('button',{name:'Dictate'}).click();
  expect(await page.evaluate(()=>window.sent.filter(m=>m.type==='dictationStart').length)).toBe(1);
  await emit(page,{type:'dictationState',recording:true,disabled:false,host:true});
  await emit(page,{type:'dictationPartial',text:'now'});await emit(page,{type:'dictationFinal',text:'now.'});
  await expect(prompt).toHaveValue('Fix the login bug. now.');
});
test('router models show variable pricing, not free',async({page})=>{
  const state=fixture();Object.assign(state.meta,{provider:'openrouter',model:'z-ai/glm-5.2',favorites:[],openrouter:false,providers:{openrouter:['z-ai/glm-5.2']}});
  await mount(page,state);
  await page.getByRole('button',{name:'Cortex controls',exact:true}).click();await page.getByRole('button',{name:'Setup',exact:true}).click();
  await emit(page,{type:'modelResults',data:{models:[{id:'openrouter/auto',name:'Auto Router',prompt:0,completion:0,variable:true}],free:[]}});
  await expect(page.getByText('openrouter/auto · variable pricing: bills the model it routes to')).toBeVisible();
});
