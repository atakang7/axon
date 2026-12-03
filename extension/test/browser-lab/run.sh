#!/bin/sh
# run.sh <name> <prompt>  -> runs Cortex (pinned model, isolated prefs), prints summary metrics from its trace
cd "$(dirname "$0")"; export XDG_CONFIG_HOME="${LAB_XDG:?set LAB_XDG}"
start=$(date +%s); L="$PWD/$1.log"; mkdir -p "$LAB_XDG/../ws-$1"; (cd "$LAB_XDG/../ws-$1" && timeout ${LAB_TIMEOUT:-420} cortex -prompt "$2") > "$L" 2>&1; end=$(date +%s)
T=$(grep -o 'trace: .*jsonl' "$1.log" | head -1 | sed 's/trace: //')
node -e '
const fs=require("fs");const L=fs.readFileSync(process.argv[1],"utf8").trim().split("\n").map(l=>{try{return JSON.parse(l)}catch{return{}}});
const run=L.find(x=>x.kind==="run");let calls=0,tin=0,tout=0;const tools=[];
for(const x of L){const w=x.wire;if(x.kind==="wire_reply"&&w){calls++;const u=w.usage||w.reply?.usage||{};tin+=u.prompt_tokens||u.input_tokens||0;tout+=u.completion_tokens||u.output_tokens||0;}
 if(x.kind==="tool_call"||x.kind==="tool_use"){const t=x.tool||x.call||x;tools.push((t.name||"?")+" "+JSON.stringify(t.input||t.args||t.arguments||"").slice(0,90));}}
console.log("model:",run?.run?.model,"| calls:",calls,"| in:",tin,"out:",tout);tools.forEach(t=>console.log("  "+t));' "$T"
echo "seconds: $((end-start))"; echo "--- answer:"; tail -6 "$1.log"
