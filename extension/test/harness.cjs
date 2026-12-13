const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { createRequire } = require('node:module');
const root = path.resolve(__dirname, '..');
function load(vscode = {}, overrides = {}) {
  const localRequire=createRequire(path.join(root,'package.json'));
  const sandbox={require:name=>name==='vscode'?vscode:(overrides[name] || localRequire(name)),module:{exports:{}},__dirname:root,console,setTimeout,clearTimeout,setInterval,clearInterval,process,Buffer};
  vm.runInNewContext(fs.readFileSync(path.join(root,'extension-v2.js'),'utf8')+'\nmodule.exports.testApi={webviewHtml,CortexController,resolveExecutable,configArgs,idleChatFor,openNewChat,spawnChatController,controllers,MAX_CHATS,setActive:c=>{activeController=c;},getActive:()=>activeController,setCtx:(c,o)=>{extensionContext=c;extensionOutput=o;}};',sandbox,{filename:'extension-v2.js'});
  return sandbox.module.exports.testApi;
}
const theme=':root{--vscode-sideBar-background:#181818;--vscode-editor-background:#181818;--vscode-editor-foreground:#e0e0e0;--vscode-foreground:#e0e0e0;--vscode-descriptionForeground:#aaa;--vscode-input-background:#242424;--vscode-list-hoverBackground:#282828;--vscode-button-background:#0078d4;--vscode-button-foreground:#fff;--vscode-focusBorder:#4daafc;--vscode-errorForeground:#f48771;--vscode-testing-iconPassed:#73c991;--vscode-textLink-foreground:#4daafc;--vscode-textCodeBlock-background:#202020;--vscode-dropdown-background:#242424;--vscode-font-size:13px;--vscode-font-family:Arial;--vscode-editor-font-family:Consolas}';
function html() { return load().webviewHtml({cspSource:'https://fixture.invalid'}).replace('</style>',theme+'</style>'); }
function fixture() {
  const now = new Date().toISOString();
  return {messages:[],busy:false,events:[],meta:{status:'Ready',cwd:'C:\\projects\\cortex',sessionPath:'test-session',sessionTitle:'Cortex',model:'example-model',provider:'configured-provider',usage:{prompt:1200,completion:240},sessions:Array.from({length:4},(_,i)=>({path:'session-'+i,title:['Review session lifecycle','Fix a failing test','Explore this codebase','Add a new feature'][i],cwd:'C:\\projects\\cortex',started_at:now,turn:i+1}))}};
}
module.exports={root,load,html,fixture};
