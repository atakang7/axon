// Harder lab: paginated orders admin with slow search, detail pages, validated refund dialog. Port 18778.
const http = require("http");
const names = ["Ava Chen","Liam Ortiz","Noah Kim","Mia Patel","Ethan Brooks","Zoe Martin","Lucas Gray","Ella Fox","Owen Hale","Ivy Stone"];
const orders = [];
for (let i = 0; i < 100; i++) orders.push({ id: 5000 + i * 7, name: names[i % 10] + (i >= 10 ? " " + i : ""), total: 50 + (i * 13) % 200, status: "Paid", refunded: 0 });
orders[61].name = "Priya Nair"; orders[61].total = 120;
const esc = (s) => String(s).replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);
const shell = (body) => `<!doctype html><html><head><title>Orders Admin</title><style>body{font-family:sans-serif;margin:20px}table{border-collapse:collapse}td,th{border:1px solid #ccc;padding:4px 8px}[role=dialog]{position:fixed;top:80px;left:30%;background:#fff;border:2px solid #333;padding:16px}[role=alert]{color:#b00}.toast{position:fixed;bottom:20px;right:20px;background:#222;color:#fff;padding:8px}</style></head><body><nav><a href="/orders?page=1">Orders</a> | <a href="/settings">Settings</a></nav>${body}<script src="/app.js"></script></body></html>`;
const appjs = `
const $=(s)=>document.querySelector(s);
function toast(t){const d=document.createElement('div');d.className='toast';d.setAttribute('role','status');d.textContent=t;document.body.appendChild(d);setTimeout(()=>d.remove(),6000);}
const sb=$('#search');
if(sb){sb.addEventListener('keydown',e=>{if(e.key==='Enter'){$('#results').textContent='Searching...';setTimeout(async()=>{const r=await fetch('/api/search?q='+encodeURIComponent(sb.value));const j=await r.json();const ul=$('#results');ul.textContent='';if(!j.length){ul.textContent='No orders match.';return;}for(const o of j){const a=document.createElement('a');a.href='/order/'+o.id;a.textContent='#'+o.id+' '+o.name;ul.appendChild(a);ul.appendChild(document.createElement('br'));}},900);}});}
const rb=$('#refund');
if(rb){rb.addEventListener('click',()=>{setTimeout(()=>{$('#dlg').hidden=false;},500);});
$('#cancel').addEventListener('click',()=>{$('#dlg').hidden=true;});
$('#confirm').addEventListener('click',async()=>{const err=$('#err');err.textContent='';
 const body={amount:$('#amt').value,reason:$('#reason').value,confirm:$('#confirmid').value};
 const r=await fetch(location.pathname+'/refund',{method:'POST',body:JSON.stringify(body)});const j=await r.json();
 if(!j.ok){err.textContent=j.error;return;} $('#dlg').hidden=true;$('#status').textContent=j.status;$('#refd').textContent=j.refunded;toast('Refund of $'+j.amount+' issued');});}
const sf=$('#settings');
if(sf){sf.addEventListener('submit',e=>{e.preventDefault();const p=$('#phone').value;const err=$('#serr');if(!/^\\+\\d{10,14}$/.test(p)){err.textContent='Phone must be in international format, e.g. +14155550123';return;}err.textContent='';fetch("/settings",{method:"POST",body:p}).then(()=>toast("Settings saved"));});}
`;
let saved = {};
http.createServer((q, r) => {
  const u = new URL(q.url, "http://x");
  const H = { "Content-Security-Policy": "script-src 'self'; require-trusted-types-for 'script'", "Content-Type": "text/html" };
  if (u.pathname === "/app.js") { r.writeHead(200, { "Content-Type": "text/javascript" }); return r.end(appjs); }
  if (u.pathname === "/api/search") { const qq = (u.searchParams.get("q") || "").toLowerCase(); r.writeHead(200, { "Content-Type": "application/json" }); return r.end(JSON.stringify(qq.length < 3 ? [] : orders.filter((o) => o.name.toLowerCase().includes(qq)).slice(0, 5))); }
  let m = u.pathname.match(/^\/order\/(\d+)\/refund$/);
  if (m && q.method === "POST") { let b = ""; q.on("data", (c) => (b += c)); q.on("end", () => {
    const o = orders.find((x) => x.id == m[1]); const j = JSON.parse(b || "{}"); const amt = Number(j.amount); let res;
    if (!o) res = { ok: false, error: "Order not found" };
    else if (String(j.confirm).trim() !== String(o.id)) res = { ok: false, error: "Type the order number to confirm" };
    else if (!j.reason) res = { ok: false, error: "Select a reason" };
    else if (!(amt > 0) || amt > o.total - o.refunded) res = { ok: false, error: `Amount exceeds refundable balance ($${o.total - o.refunded})` };
    else { o.refunded += amt; o.status = o.refunded >= o.total ? "Refunded" : "Partially refunded"; res = { ok: true, status: o.status, amount: amt, refunded: o.refunded }; }
    r.writeHead(200, { "Content-Type": "application/json" }); r.end(JSON.stringify(res)); }); return; }
  m = u.pathname.match(/^\/order\/(\d+)$/);
  if (m) { const o = orders.find((x) => x.id == m[1]); r.writeHead(o ? 200 : 404, H); return r.end(shell(!o ? "<h1>Not found</h1>" : `<h1>Order #${o.id}</h1><p>Customer: ${esc(o.name)}</p><p>Total: $${o.total}</p><p>Refunded: $<span id="refd">${o.refunded}</span></p><p>Status: <b id="status">${o.status}</b></p><button id="refund">Refund…</button>
<div id="dlg" role="dialog" aria-label="Refund order" hidden><h2>Refund order</h2><label>Amount <input id="amt" aria-label="Amount"></label><br><label>Reason <select id="reason" aria-label="Reason"><option value="">Choose…</option><option>Damaged</option><option>Late delivery</option><option>Other</option></select></label><br><label>Type order number to confirm <input id="confirmid" aria-label="Confirm order number"></label><div id="err" role="alert"></div><button id="cancel">Cancel</button> <button id="confirm">Issue refund</button></div>`)); }
  if (u.pathname === "/settings") { r.writeHead(200, H); return r.end(shell(`<h1>Settings</h1><form id="settings"><label>Support phone <input id="phone" aria-label="Support phone"></label><div id="serr" role="alert"></div><button>Save</button></form>`)); }
  const page = Math.max(1, Math.min(4, Number(u.searchParams.get("page")) || 1));
  const rows = orders.slice((page - 1) * 25, page * 25).map((o) => `<tr><td><a href="/order/${o.id}">#${o.id}</a></td><td>${esc(o.name)}</td><td>$${o.total}</td><td>${o.status}</td></tr>`).join("");
  r.writeHead(200, H);
  r.end(shell(`<h1>Orders</h1><input id="search" aria-label="Search orders by customer" placeholder="Search customer, press Enter"><div id="results" aria-live="polite"></div><table><tr><th>Order</th><th>Customer</th><th>Total</th><th>Status</th></tr>${rows}</table><p>Page ${page} of 4 ${page < 4 ? `<a href="/orders?page=${page + 1}">Next</a>` : ""}</p>`));
}).listen(18778, "127.0.0.1", () => console.log("admin on 18778"));
