// Local lab: Gmail-like page with strict CSP (no eval), list noise, modal composer, toast.
const http=require("http");
const rows=Array.from({length:60},(_,i)=>`<div class=row role=link tabindex=0><b>Sender ${i}</b> Subject line number ${i} — long preview text that repeats and wastes tokens in snapshots ${"lorem ".repeat(8)}</div>`).join("");
const page=`<!doctype html><title>Inbox - Lab Mail</title><main><button id=compose>Compose</button><a href="#sent">Sent</a><a href="#drafts">Drafts</a>${rows}<div id=list></div></main>
<script src="/app.js"></script>`;
const js=`
const P=trustedTypes.createPolicy('lab',{createHTML:s=>s});const sent=[],drafts=[];let dlg=null;
function toast(t){const d=document.createElement('div');d.setAttribute('role','alert');d.textContent=t;document.body.appendChild(d);setTimeout(()=>d.remove(),4000);}
document.getElementById('compose').onclick=()=>{ if(dlg) return; setTimeout(()=>{
 dlg=document.createElement('div');dlg.setAttribute('role','dialog');dlg.setAttribute('aria-label','New Message');
 dlg.innerHTML=P.createHTML('<input aria-label="To recipients" role="combobox"><input name="subjectbox" aria-label="Subject"><div aria-label="Message Body" contenteditable="true" role="textbox"></div><div role="button" aria-label="Send ‪(Ctrl-Enter)‬" class="send">Send</div><div role="button" aria-label="Save &amp; close">x</div>');
 document.body.appendChild(dlg);
 const send=dlg.querySelector('.send');let down=false;
 send.addEventListener('mousedown',()=>down=true);
 send.addEventListener('mouseup',()=>{ if(!down) return; down=false; const to=dlg.querySelector('input').value.trim();
   if(!/@/.test(to)){toast('Please specify at least one recipient.');return;}
   sent.push({to,subject:dlg.querySelector('[name=subjectbox]').value,body:dlg.querySelector('[contenteditable]').innerText}); dlg.remove();dlg=null;toast('Message sent');render();});
 dlg.querySelector('[aria-label^="Save"]').onclick=()=>{drafts.push(1);dlg.remove();dlg=null;toast('Draft saved');};
 dlg.addEventListener('keydown',e=>{ if(e.ctrlKey&&e.key==='Enter') send.dispatchEvent(new MouseEvent('mousedown')),send.dispatchEvent(new MouseEvent('mouseup'));});
},400);};
function render(){document.getElementById('list').innerHTML=P.createHTML(location.hash==='#sent'?sent.map(s=>'<div class=sentrow>SENT to '+s.to+': '+s.subject+'</div>').join(''):'');}
addEventListener('hashchange',render);window.__lab={sent,drafts};`;
http.createServer((q,r)=>{const csp={"Content-Security-Policy":"script-src 'self'; require-trusted-types-for 'script'"};
 if(q.url.startsWith("/app.js")){r.writeHead(200,{"Content-Type":"text/javascript",...csp});return r.end(js);}
 r.writeHead(200,{"Content-Type":"text/html",...csp});r.end(page);}).listen(18777,"127.0.0.1",()=>console.log("lab on 18777"));
