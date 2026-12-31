const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { createRequire } = require('node:module');
const root = path.resolve(__dirname, '..');
// Loads the extension's own modules afresh, with vscode and any overridden
// module replaced everywhere they are required.
function load(vscode = {}, overrides = {}) {
  const loaded = new Map();
  const run = file => {
    if (loaded.has(file)) return loaded.get(file).exports;
    const module = { exports: {} };
    loaded.set(file, module);
    const native = createRequire(file);
    const local = name => name === 'vscode' ? vscode : overrides[name] || (name.startsWith('.') ? run(native.resolve(name)) : native(name));
    vm.runInThisContext(`(function(require,module,exports,__dirname){${fs.readFileSync(file, 'utf8')}\n})`, { filename: file })(local, module, module.exports, path.dirname(file));
    return module.exports;
  };
  return Object.assign({}, ...['webview-html', 'axon-cli', 'editor', 'chats', 'chat/chat', 'chat/runtime-process', 'extension-v2'].map(name => run(path.join(root, `${name}.js`))));
}
const theme=':root{--vscode-sideBar-background:#181818;--vscode-editor-background:#181818;--vscode-editor-foreground:#e0e0e0;--vscode-foreground:#e0e0e0;--vscode-descriptionForeground:#aaa;--vscode-input-background:#242424;--vscode-list-hoverBackground:#282828;--vscode-button-background:#0078d4;--vscode-button-foreground:#fff;--vscode-focusBorder:#4daafc;--vscode-errorForeground:#f48771;--vscode-testing-iconPassed:#73c991;--vscode-textLink-foreground:#4daafc;--vscode-textCodeBlock-background:#202020;--vscode-dropdown-background:#242424;--vscode-font-size:13px;--vscode-font-family:Arial;--vscode-editor-font-family:Consolas}';
function html() { return load().webviewHtml({cspSource:'https://fixture.invalid'}).replace('</style>',theme+'</style>'); }
function fixture() {
  const now = new Date().toISOString();
  return {messages:[],busy:false,events:[],meta:{status:'Ready',cwd:'C:\\projects\\axon',sessionPath:'test-session',sessionTitle:'Axon',model:'example-model',provider:'configured-provider',usage:{prompt:1200,completion:240},sessions:Array.from({length:4},(_,i)=>({path:'session-'+i,title:['Review session lifecycle','Fix a failing test','Explore this codebase','Add a new feature'][i],cwd:'C:\\projects\\axon',started_at:now,turn:i+1}))}};
}
module.exports={root,load,html,fixture};
