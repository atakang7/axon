// node call.cjs <command> '<json params>'  -> prints result text + char count
const http=require("http");const [cmd,p="{}"]=process.argv.slice(2);
const params={groupKey:"cortex-lab",groupTitle:"Cortex · lab",...JSON.parse(p)};
const body=JSON.stringify({command:cmd,params,timeoutMs:30000});
const req=http.request({host:"127.0.0.1",port:19335,path:"/call",method:"POST",headers:{"Content-Type":"application/json","Content-Length":Buffer.byteLength(body)}},res=>{let d="";res.on("data",c=>d+=c);res.on("end",()=>{let j;try{j=JSON.parse(d)}catch{j={raw:d}};const t=j.result?.text??JSON.stringify(j);console.log(t);console.error(`[chars=${t.length}]`);});});
req.end(body);
