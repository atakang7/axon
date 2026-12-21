package control

// boardHTML is a zero-dependency live Fleet & WorkCard Board served directly
// by any axon-node daemon at /board (desktop or mobile over Tailscale).
const boardHTML = `<!doctype html>
<html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Axon Board</title>
<style>
  :root{--bg:#0b0d10;--panel:#14181f;--border:#232a36;--text:#e8edf5;--muted:#8a95a8;--accent:#4ade80;--warn:#fbbf24;--err:#f87171}
  *{box-sizing:border-box} body{margin:0;background:var(--bg);color:var(--text);font:14px/1.5 system-ui,-apple-system,sans-serif;padding:20px;max-width:1040px;margin-inline:auto}
  header{display:flex;justify-content:space-between;align-items:center;margin-bottom:20px}
  h1{font-size:18px;margin:0;display:flex;align-items:center;gap:10px}
  .dot{width:9px;height:9px;border-radius:50%;background:var(--accent);box-shadow:0 0 10px var(--accent)}
  .section{margin-bottom:26px} .label{font-size:11px;text-transform:uppercase;letter-spacing:.08em;color:var(--muted);margin-bottom:10px}
  .grid{display:grid;gap:12px}
  .card{background:var(--panel);border:1px solid var(--border);border-radius:12px;padding:14px 16px}
  .card.resolved{opacity:.55}
  .row{display:flex;justify-content:space-between;align-items:center;gap:10px;flex-wrap:wrap}
  .pill{font-size:11px;padding:2px 8px;border-radius:99px;background:#1e2530;color:var(--muted)}
  .pill.working,.pill.review,.pill.decision{color:var(--warn)} .pill.done,.pill.idle{color:var(--accent)} .pill.error{color:var(--err)}
  .headline{font-weight:600;font-size:15px;margin:6px 0 4px} .summary{color:var(--muted);margin:0 0 10px}
  .artifacts{display:flex;flex-wrap:wrap;gap:10px;margin:10px 0}
  .artifacts img{max-width:300px;max-height:200px;border-radius:8px;border:1px solid var(--border);display:block}
  .artifacts a{color:#7dd3fc;text-decoration:none;font-size:13px;background:#1b2330;padding:5px 10px;border-radius:8px}
  .reply-bar{display:flex;gap:8px;margin-top:10px}
  input{flex:1;background:#0d1016;border:1px solid var(--border);color:var(--text);border-radius:8px;padding:8px 10px;font:inherit}
  button{background:#1f2937;border:1px solid var(--border);color:var(--text);border-radius:8px;padding:7px 12px;cursor:pointer;font:inherit}
  button.ok{background:#14532d;border-color:#166534} button.stop{background:#450a0a;border-color:#7f1d1d}
  .empty{color:var(--muted);padding:16px;border:1px dashed var(--border);border-radius:12px;text-align:center}
</style></head><body>
<header><h1><span class="dot"></span>Axon Board</h1><span id="conn" class="pill">connecting…</span></header>
<div class="section"><div class="label">Live Agents</div><div id="agents" class="grid"></div></div>
<div class="section"><div class="label">Work Cards</div><div id="cards" class="grid"></div></div>
<script>
const esc = s => String(s||'').replace(/[&<>"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]));
async function refresh(){
  const [agents, cards] = await Promise.all([
    fetch('/v1/agents').then(r=>r.json()).catch(()=>[]),
    fetch('/v1/cards').then(r=>r.json()).catch(()=>[])
  ]);
  document.getElementById('agents').innerHTML = agents.length ? agents.map(a =>
    '<div class="card"><div class="row"><strong>'+esc(a.name||a.id)+'</strong><span class="pill '+esc(a.status)+'">'+esc(a.status)+(a.current_tool?' · '+esc(a.current_tool):'')+'</span></div>'+
    '<div class="summary">'+esc(a.project||a.cwd)+' · '+esc(a.model||'default')+(a.last_summary?' — '+esc(a.last_summary):'')+'</div></div>'
  ).join('') : '<div class="empty">No active agents</div>';
  document.getElementById('cards').innerHTML = cards.length ? cards.map(c => {
    const arts = (c.artifacts||[]).map(a => a.type==='image'
      ? '<a target="_blank" href="/v1/artifact?path='+encodeURIComponent(a.path)+'"><img src="/v1/artifact?path='+encodeURIComponent(a.path)+'" alt="'+esc(a.caption)+'"></a>'
      : '<a target="_blank" href="'+esc(a.href||('/v1/artifact?path='+encodeURIComponent(a.path)))+'">'+esc(a.caption||a.href||a.path)+'</a>'
    ).join('');
    const bar = c.status==='open'
      ? '<div class="reply-bar"><input id="in-'+esc(c.id)+'" placeholder="'+esc(c.question||'Reply or steer this agent…')+'"><button class="ok" onclick="sendReply(\''+esc(c.id)+'\',\'approve\')">Approve</button><button onclick="sendReply(\''+esc(c.id)+'\',\'\')">Send</button><button class="stop" onclick="sendReply(\''+esc(c.id)+'\',\'stop\')">Stop</button></div>'
      : '<div class="summary">Replied: '+esc(c.reply)+'</div>';
    return '<div class="card '+esc(c.status)+'"><div class="row"><span class="pill '+esc(c.kind)+'">'+esc(c.kind)+' · '+esc(c.project||c.agent_id)+'</span><span class="pill">'+esc(c.status)+'</span></div>'+
      '<div class="headline">'+esc(c.headline)+'</div>'+(c.summary?'<p class="summary">'+esc(c.summary)+'</p>':'')+(arts?'<div class="artifacts">'+arts+'</div>':'')+bar+'</div>';
  }).join('') : '<div class="empty">No work cards yet — agents will post screenshots, previews, and decisions here.</div>';
}
async function sendReply(id, action){
  const el = document.getElementById('in-'+id);
  const text = el ? el.value.trim() : '';
  await fetch('/v1/cards/'+encodeURIComponent(id)+'/reply', {method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({text, action})});
  refresh();
}
const es = new EventSource('/v1/events');
es.onopen = () => { document.getElementById('conn').textContent = 'live'; refresh(); };
es.onmessage = () => refresh();
es.onerror = () => { document.getElementById('conn').textContent = 'reconnecting…'; };
refresh();
</script></body></html>`
