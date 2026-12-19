const { chromium } = require('playwright-core')
const fs=require('fs')
const profiles={local:[0,-1],good:[20,50],mobile:[80,10],slow:[150,3]}
const origin=process.env.FT_WEB_ORIGIN
async function main(){
 const exe=process.env.CHROMIUM_PATH||chromium.executablePath()
 const browser=await chromium.launch({executablePath:exe,headless:true})
 try{
 console.log('Chromium',browser.version())
 const page=await browser.newPage({viewport:{width:390,height:844}})
 await page.goto(origin)
 const c=await page.context().newCDPSession(page)
 await c.send('Network.enable')
 await c.send('Network.setCacheDisabled',{cacheDisabled:true})
 let events=new Map()
 c.on('Network.requestWillBeSent',e=>{
 if(e.request.url.includes('/media/'))events.set(e.requestId,{id:new URL(e.request.url).pathname,bytes:0,range:e.request.headers.Range||''})
 })
 c.on('Network.responseReceived',e=>{const v=events.get(e.requestId);if(v)v.status=e.response.status})
 c.on('Network.dataReceived',e=>{const v=events.get(e.requestId);if(v)v.bytes+=e.dataLength})
 const net=async profile=>{
 const [latency,mbps]=profiles[profile]
 await c.send('Network.emulateNetworkConditions',{offline:false,latency,downloadThroughput:mbps<0?-1:mbps*125000,uploadThroughput:-1})
 }
 async function urls(){const r=await fetch(origin+'/urls');return r.json()}
 await page.evaluate(()=>{
 window.create=()=>{const v=document.createElement('video');v.muted=true;v.playsInline=true;v.style.cssText='width:100vw;height:100vh;position:absolute;inset:0;object-fit:contain';document.body.append(v);return v}
 window.free=v=>{v.pause();v.removeAttribute('src');v.load();v.remove()}
 window.frame=(v,url)=>new Promise((resolve,reject)=>{
 const t=performance.now()
 const deadline=setTimeout(()=>reject(Error('first frame timeout '+v.readyState)),12000)
 v.onerror=()=>reject(Error('video error '+v.error.code))
 v.requestVideoFrameCallback(()=>{clearTimeout(deadline);resolve(performance.now()-t)})
 if(url)v.src=url
 v.play().catch(reject)
 })
 })
 const first=async(url)=>{
 events.clear()
 const ms=await page.evaluate(async url=>{const v=create();window.active=v;return await frame(v,url)},url)
 const list=Array.from(events.values()).map(v=>({...v}))
 await page.evaluate(()=>free(window.active))
 return {ms,requests:list.length,bytes:list.reduce((a,v)=>a+v.bytes,0),list}
 }
 await first((await urls())[12])
 if(process.argv[2]==='media'){
 fs.writeFileSync('frames.jsonl','')
 for(const profile of Object.keys(profiles)){
 await net(profile)
 for(let i=0;i<8;i++){
 const all=await urls()
 for(const fast of [i%2,1-i%2]){
 const row={profile,round:i,fast,...await first(all[12*fast+i])}
 fs.appendFileSync('frames.jsonl',JSON.stringify(row)+'\n')
 }
 }
 console.log(profile,'done')
 }
 }else if(process.argv[2]==='memory') await resources(page,net,urls,c)
 else await pools(page,net,urls,events)
 }finally{await browser.close()}
}
main().catch(e=>{console.error(e.message.slice(0,250));process.exitCode=1})
async function pools(page,net,urls,events){
 const revised=process.argv[2]==='revised'
 const dest=revised?'revised.jsonl':'switch.jsonl'
 fs.writeFileSync(dest,'')
 const nap=n=>new Promise(r=>setTimeout(r,n))
 for(const profile of ['mobile','slow']){
 await net(profile)
 for(let round=0;round<2;round++){
 for(let i=0;i<(revised?1:4);i++){
 const mode=revised?(profile==='mobile'?'settle3':'settle1'):['single','pair','three','adaptive'][(i+round*2)%4]
 events.clear()
 const result=await page.evaluate(async({links,mode})=>{
 const sleep=n=>new Promise(r=>setTimeout(r,n))
 const capacity=(mode==='single'||mode==='settle1')?1:mode==='pair'?2:3
 const slots=Array.from({length:capacity},()=>({v:create(),id:-1}))
 const clear=s=>{s.v.onerror=null;s.v.pause();s.v.removeAttribute('src');s.v.load();s.id=-1}
 const out=[]
 let high=0,stalls=0,prev=-1
 const order=[0,1,2,1,2,3,4,5,6,7,8,9]
 function bind(id,keep){
 let s=slots.find(s=>s.id===id)
 if(!s){
 s=slots.find(s=>s.id<0)||slots.find(s=>!keep.includes(s.id))
 if(!s)throw Error('no free slot')
 clear(s);s.id=id;s.v.preload='auto';s.v.src=links[id]
 }
 return s
 }
 for(const id of order){
 if([5,6,7].includes(id)){
 for(const s of slots)s.v.pause()
 if(mode!=='adaptive'&&!mode.startsWith('settle')){
  const next=bind(id,[])
  next.v.style.visibility='visible'
  next.v.play().catch(()=>{})
  if(capacity>1)bind(id+1,[id])
 }
 if(mode==='settle3')for(const s of slots)if(s.id!==prev&&s.id>=0)clear(s)
 await sleep(80);continue
 }
 for(const s of slots){s.v.pause();s.v.style.visibility='hidden'}
 const start=performance.now()
 const hit=slots.some(s=>s.id===id&&s.v.readyState>=2)
 if(mode==='settle3')for(const s of slots)if(s.id>=0&&s.id!==prev&&s.id!==id)clear(s)
 const s=bind(id,capacity>1?[prev]:[])
 s.v.style.visibility='visible'
 const v=s.v
 v.onwaiting=null
 const first=new Promise((resolve,reject)=>{
 const timeout=setTimeout(()=>reject(Error('switch timeout '+mode+' '+id)),10000)
 const ready=()=>{clearTimeout(timeout);resolve(performance.now()-start)}
 if(hit)requestAnimationFrame(()=>requestAnimationFrame(ready))
 else v.requestVideoFrameCallback(ready)
 })
 await v.play()
 const ms=await first
 v.onwaiting=()=>{if(!v.paused)stalls++}
 out.push({id,ms,hit})
 const dwell=[5,6,7].includes(id)?80:900
 if(mode==='adaptive')await sleep(300)
 if(mode==='settle3')await sleep(100)
 const reserve=capacity===3?[id,prev]:[id]
 for(const other of slots)if(!reserve.includes(other.id)&&other.id!==id+1&&other.id>=0)clear(other)
 if(capacity>1&&(mode!=='adaptive'||(v.buffered.length&&v.buffered.end(0)-v.currentTime>=2))){
 bind(id+1,reserve)
 }
 high=Math.max(high,document.querySelectorAll('video[src]').length)
 await sleep(Math.max(0,dwell-(performance.now()-start)))
 prev=id
 }
 slots.forEach(s=>free(s.v))
 return {out,high,stalls,remaining:document.querySelectorAll('video').length}
 },{mode,links:(await urls()).slice(12)})
 await nap(150)
 const shown=new Set(result.out.map(r=>r.id))
 let bytes=0,waste=0;const perId={}
 for(const x of events.values()){
 const id=parseInt(x.id.split('/').pop(),10);if(!Number.isInteger(id))throw Error('invalid media path');perId[id]=(perId[id]||0)+x.bytes;bytes+=x.bytes;if(!shown.has(id))waste+=x.bytes
 }
 const row={mode,profile,round,...result,perId,bytes,waste,requests:events.size}
 fs.appendFileSync(dest,JSON.stringify(row)+'\n')
 console.log(mode,profile,round,result.high,bytes,waste)
 }
 }
 }
}
async function resources(page,net,urls,cdp){
 await net('mobile')
 await cdp.send('Performance.enable')
 const rows=[]
 const check=async n=>{
 await cdp.send('HeapProfiler.collectGarbage')
 const counters=await cdp.send('Memory.getDOMCounters')
 const stats=(await cdp.send('Performance.getMetrics')).metrics
 const dom=await page.evaluate(()=>({videos:document.querySelectorAll('video').length,bound:document.querySelectorAll('video[src]').length,playing:[...document.querySelectorAll('video')].filter(v=>!v.paused).length}))
 rows.push({n,...counters,...dom,heap:stats.find(x=>x.name==='JSHeapUsedSize').value})
 console.log(rows.at(-1))
 }
 await page.evaluate(()=>{window.pool=Array.from({length:3},create)})
 await check(0)
 for(let start=0;start<1000;start+=50){
 await page.evaluate(async({start,links})=>{
 for(let i=start;i<start+50;i++){
 const v=pool[i%3]
 v.onerror=null
 v.pause();v.removeAttribute('src');v.load()
 v.preload='auto'
 if(i%25===24){await frame(v,links[i%12]);v.pause()}
 else{v.src=links[i%12];await new Promise(r=>setTimeout(r,8))}
 }
 },{start,links:(await urls()).slice(12)})
 if([100,500,1000].includes(start+50))await check(start+50)
 }
 await page.evaluate(()=>{pool.forEach(free);window.pool=null})
 await page.waitForTimeout(400)
 await check('destroy')
 fs.writeFileSync('resources.json',JSON.stringify(rows,null,2))
}
