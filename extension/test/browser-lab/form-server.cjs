// Local lab: generic multi-step job application SPA (custom listbox dropdowns rendered in a portal,
// autocomplete multiselect, hidden-input radios, hidden file input, required-field validation,
// async step loads). Result of the last submission: GET /result.
const http = require("http");
let result = null;
const page = `<!doctype html><title>Apply - Lab Careers</title>
<style>body{font:14px sans-serif;margin:20px}.f{margin:10px 0}.err{color:#b00;font-size:12px}.opt{padding:4px;cursor:pointer}
.pop{position:absolute;background:#fff;border:1px solid #888;z-index:9}.r input{position:absolute;opacity:0;width:1px;height:1px}
.r label{display:inline-block;padding:4px 8px;border:1px solid #aaa;margin-right:4px}.r input:checked+label{background:#cde}
.chip{display:inline-block;background:#eef;padding:2px 6px;margin:2px}</style>
<main><h2 id=h></h2><div role=progressbar id=pb aria-valuenow=1></div><form id=f onsubmit="return false"></form>
<button id=back type=button>Back</button> <button id=next type=button>Next</button></main><div id=portal></div>
<script src="/app.js"></script>`;
const js = String.raw`
const S={}; let step=0;
const steps=[
 {t:"My Information",f:[["text","First Name"],["text","Last Name"],["text","Email"],["text","Phone Number"],["dd","Country",["Germany","Türkiye","United States","United Kingdom"]],["text","City"],["multi","How did you hear about us?",["LinkedIn","Indeed","Company Website","Referral","Job Fair"]]]},
 {t:"Experience",f:[["file","Resume/CV"],["text","Current or most recent job title"],["dd","Years of professional experience",["0-1","1-3","3-5","5-10","10+"]],["dd","Highest degree",["High School","Bachelor's Degree","Master’s Degree","Doctorate"]],["text","LinkedIn profile URL",null,true]]},
 {t:"Application Questions",f:[["radio","Are you legally authorized to work in the country of this job?",["Yes","No"]],["radio","Will you now or in the future require visa sponsorship?",["Yes","No"]],["dd","What is your notice period?",["Immediately","2 weeks","1 month","2 months","3 months"]],["text","Expected annual salary (EUR)"]]},
 {t:"Review",f:[["check","I confirm the information provided is accurate"]]}
];
const P=document.getElementById('portal');
function id(l){return 'q'+l.replace(/[^a-z0-9]/gi,'').slice(0,24)}
function closePop(){P.innerHTML='';document.querySelectorAll('[aria-expanded=true]').forEach(b=>b.setAttribute('aria-expanded','false'))}
function popFor(anchor,opts,onPick,filter){closePop();anchor.setAttribute('aria-expanded','true');setTimeout(()=>{const r=anchor.getBoundingClientRect();
 const d=document.createElement('ul');d.className='pop';d.setAttribute('role','listbox');d.style.left=r.left+'px';d.style.top=(r.bottom+scrollY)+'px';
 opts.filter(o=>!filter||o.toLowerCase().includes(filter.toLowerCase())).forEach(o=>{const li=document.createElement('li');li.className='opt';li.setAttribute('role','option');li.textContent=o;
  li.addEventListener('mousedown',e=>{e.preventDefault()});li.addEventListener('click',()=>{onPick(o);closePop()});d.appendChild(li)});P.appendChild(d)},200)}
function render(){const s=steps[step];document.getElementById('h').textContent=s.t;document.getElementById('pb').setAttribute('aria-valuenow',step+1);
 document.getElementById('next').textContent=step===steps.length-1?'Submit':'Next';const F=document.getElementById('f');F.innerHTML='';
 for(const [k,l,o,opt] of s.f){const w=document.createElement('div');w.className='f';const k2=id(l);const lab=document.createElement(k==='radio'?'div':'label');lab.textContent=l+(opt?'':' *');lab.id=k2+'-l';w.appendChild(lab);w.appendChild(document.createElement('br'));
  if(k==='text'){const i=document.createElement('input');i.id=k2;lab.htmlFor=k2;i.value=S[l]||'';i.addEventListener('input',()=>{S[l]=i.value});w.appendChild(i)}
  if(k==='dd'){const b=document.createElement('button');b.type='button';b.setAttribute('aria-haspopup','listbox');b.setAttribute('aria-labelledby',k2+'-l '+k2);b.id=k2;b.textContent=S[l]||'Select One';
   b.addEventListener('click',()=>popFor(b,o,v=>{S[l]=v;b.textContent=v}));w.appendChild(b)}
  if(k==='multi'){const box=document.createElement('div');const i=document.createElement('input');i.setAttribute('role','combobox');i.setAttribute('aria-autocomplete','list');i.placeholder='Search';i.setAttribute('aria-labelledby',k2+'-l');
   const chips=document.createElement('span');const draw=()=>{chips.innerHTML='';(S[l]||[]).forEach(v=>{const c=document.createElement('span');c.className='chip';c.textContent=v;chips.appendChild(c)})};draw();
   i.addEventListener('keydown',e=>{if(e.key==='Enter'){e.preventDefault();popFor(i,o,v=>{S[l]=[...(S[l]||[]),v];i.value='';draw()},i.value)}});
   i.addEventListener('input',()=>{if(i.value.length>=2)popFor(i,o,v=>{S[l]=[...(S[l]||[]),v];i.value='';draw()},i.value)});box.append(chips,i);w.appendChild(box)}
  if(k==='radio'){const g=document.createElement('div');g.className='r';g.setAttribute('role','radiogroup');g.setAttribute('aria-labelledby',k2+'-l');
   o.forEach((v,n)=>{const i=document.createElement('input');i.type='radio';i.name=k2;i.id=k2+n;i.checked=S[l]===v;i.addEventListener('change',()=>{S[l]=v});const L=document.createElement('label');L.htmlFor=i.id;L.textContent=v;g.append(i,L)});w.appendChild(g)}
  if(k==='check'){const i=document.createElement('input');i.type='checkbox';i.id=k2;lab.htmlFor=k2;i.checked=!!S[l];i.addEventListener('change',()=>{S[l]=i.checked});w.insertBefore(i,lab)}
  if(k==='file'){const i=document.createElement('input');i.type='file';i.id=k2;i.style.display='none';const b=document.createElement('button');b.type='button';b.textContent='Select file';b.onclick=()=>i.click();
   const n=document.createElement('span');n.textContent=S[l]?' '+S[l]+' uploaded':'';i.addEventListener('change',()=>{if(i.files[0]){S[l]=i.files[0].name;n.textContent=' '+S[l]+' uploaded'}});w.append(b,i,n)}
  w.dataset.l=l;w.dataset.opt=opt?'1':'';F.appendChild(w)}}
function validate(){let ok=true;document.querySelectorAll('.err').forEach(e=>e.remove());
 for(const w of document.querySelectorAll('#f .f')){const l=w.dataset.l,v=S[l];if(w.dataset.opt)continue;
  if(v===undefined||v===''||v===false||(Array.isArray(v)&&!v.length)){ok=false;const e=document.createElement('div');e.className='err';e.textContent='This field is required';w.appendChild(e)}
  else if(/Email/.test(l)&&!/@/.test(v)){ok=false;const e=document.createElement('div');e.className='err';e.textContent='Please enter a valid email';w.appendChild(e)}}return ok}
document.getElementById('next').addEventListener('click',()=>{closePop();if(!validate())return;const b=document.getElementById('next');b.disabled=true;
 setTimeout(()=>{b.disabled=false;if(step<steps.length-1){step++;render()}else{fetch('/submit',{method:'POST',body:JSON.stringify(S)}).then(()=>{document.querySelector('main').innerHTML='<h2>Application submitted</h2><p role=status>Thank you, your application was received.</p>'})}},600)});
document.getElementById('back').addEventListener('click',()=>{if(step>0){step--;render()}});
document.addEventListener('click',e=>{if(!e.target.closest('.pop,[aria-haspopup],[role=combobox]'))closePop()});
setTimeout(render,500);`;
http.createServer((q, r) => {
  if (q.url.startsWith("/app.js")) { r.writeHead(200, { "Content-Type": "text/javascript; charset=utf-8" }); return r.end(js); }
  if (q.url.startsWith("/submit")) { let b = ""; q.on("data", (c) => (b += c)); q.on("end", () => { result = { at: new Date().toISOString(), data: JSON.parse(b || "{}") }; r.end("ok"); }); return; }
  if (q.url.startsWith("/result")) { r.writeHead(200, { "Content-Type": "application/json" }); return r.end(JSON.stringify(result)); }
  if (q.url.startsWith("/reset")) { result = null; return r.end("reset"); }
  r.writeHead(200, { "Content-Type": "text/html; charset=utf-8" }); r.end(page);
}).listen(18779, "127.0.0.1", () => console.log("form lab on 18779"));
