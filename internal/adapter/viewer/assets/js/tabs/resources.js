/* RenCrow Chrono. Display/transport only: all values and time history come from
 * the existing authenticated Viewer resource-monitor endpoint. No demo data. */
(function(root){
'use strict';
const arr=x=>Array.isArray(x)?x:[];
const isNumber=x=>typeof x==='number'&&Number.isFinite(x)&&x>=0;
const num=x=>isNumber(x)?x:null;
const fmt=(n,suffix,digits=1)=>isNumber(n)?n.toFixed(digits)+suffix:'未取得';
const bytes=n=>fmt(isNumber(n)?n/1073741824:null,' GiB');
const throughput=n=>fmt(isNumber(n)?n/1048576:null,' MiB/s',2);
const network=n=>fmt(isNumber(n)?n*8/1000000:null,' Mbps',2);
const ratio=(u,t)=>isNumber(u)&&isNumber(t)&&t>0&&u<=t?u/t*100:null;
const max=xs=>{const ys=xs.filter(isNumber);return ys.length?Math.max(...ys):null};
const sumKnown=xs=>xs.length&&xs.every(isNumber)?xs.reduce((a,b)=>a+b,0):null;
const ts=x=>typeof x==='string'?Date.parse(x):NaN;
const validAt=(x,now,age)=>Number.isFinite(ts(x))&&ts(x)<=now+5000&&now-ts(x)<=age;
const statusClass=s=>s==='オンライン'?'online':s==='未取得（前回値）'||s==='取得中（前回値）'||s==='単発取得（常設未接続）'?'stale':s==='未登録'?'unregistered':'unknown';
const jst=x=>{if(!Number.isFinite(ts(x)))return'未取得';return new Intl.DateTimeFormat('ja-JP',{timeZone:'Asia/Tokyo',year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false}).format(new Date(x))+' JST'};
const clock=n=>new Intl.DateTimeFormat('ja-JP',{timeZone:'Asia/Tokyo',hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false}).format(new Date(n));
const labels=['端末/状態','CPU/%','CPU/℃','FAN/rpm','GPU/%','GPU/℃','VRAM/%','RAM/%','容量/GiB','空き/GiB','Disk/台','最高/℃','読込/MB·s⁻¹','書込/MB·s⁻¹','IO/照合','受信/Mb·s⁻¹','送信/Mb·s⁻¹','RTT/ms','損失/%','リンク/Gb·s⁻¹','受・送/%','モデル','LLM','tok/s'];
const names=['総合','熱源','演算','記憶','通信'];
const focuses=[[],[2,3,5,11],[1,4,6,21,22,23],[6,7,8,9,10,11,12,13,14],[15,16,17,18,19,20]];
function quality(n,now,at=n.sampled_at,age=30000){return n.status==='オンライン'&&validAt(at,now,age)?'current':'stale'}
function metric(v,q,unit='',digits=0,extra={}){return {value:isNumber(v)?v:null,quality:isNumber(v)?q:'missing',unit,digits,...extra}}
function words(v,q='current',extra={}){return{value:typeof v==='string'&&v.length?v:null,quality:typeof v==='string'&&v.length?q:'missing',unit:'',digits:0,...extra}}
const phys=n=>arr(n.disks).filter(d=>d.kind!=='I/O counter'&&d.kind!=='RAID logical');
const ioDisks=n=>arr(n.disks).filter(d=>d.kind!=='RAID logical'&&(isNumber(d.read_bytes_s)||isNumber(d.write_bytes_s)||isNumber(d.combined_bytes_s)));
const gpuKey=g=>g.id?String(g.id):g.name?'snapshot-name:'+g.name:'';
const modelKey=m=>String(m.name||'');
const modelLabel=m=>m.observed_model||((m.name||'モデル名未取得')+'（設定名）');
const cpuTemp=n=>max(arr(n.temperatures).filter(t=>t.kind==='cpu').map(t=>t.temperature_c));
const vram=g=>g?.memory_kind==='dedicated'?ratio(g.used_bytes,g.total_bytes):null;
function decode(m){
 if(!m||!['生成中','推論中'].includes(m.status))return {value:null,basis:''};
 if(isNumber(m.decode_tps))return {value:m.decode_tps,basis:m.basis||'実測decode'};
 // Some engines expose an actual aggregate rather than a single request.
 // The number is never labeled as a single request, nor a lifetime/prefill rate.
 if(isNumber(m.decode_tps_engine)&&m.basis==='現在のエンジン集約実測')return {value:m.decode_tps_engine,basis:'エンジン集計実測（単一要求ではない）'};
 return {value:null,basis:''};
}
function activeRate(n,now){
 const values=arr(n.llms).map(m=>({m,...decode(m)})).filter(x=>isNumber(x.value));
 // A single observed rate only. Do not sum models or requests.
 values.sort((a,b)=>Number(validAt(b.m.sampled_at,now,12000))-Number(validAt(a.m.sampled_at,now,12000))||b.value-a.value);
 return values[0]||null;
}
function chooseNIC(n){
 return arr(n.network).filter(a=>isNumber(a.rx_bytes_s)||isNumber(a.tx_bytes_s)).slice().sort((a,b)=>((b.rx_bytes_s??0)+(b.tx_bytes_s??0))-((a.rx_bytes_s??0)+(a.tx_bytes_s??0)))[0]||null;
}
function diskTotal(n,key){
 const all=arr(n.disks).filter(d=>d.kind!=='RAID logical');
 // Unmatched physical sensors must not be added again to their separate OS
 // IO counter. A partial sum is not a known total: mark it as observed subset.
 const ds=ioDisks(n), values=ds.map(d=>num(d[key]));
 return {v:sumKnown(values),partial:n.disk_inventory!=='complete'||all.some(d=>!isNumber(d[key])&&d.kind!=='I/O counter')||!values.length};
}
function maxTemp(n,now){
 const found=phys(n).filter(d=>isNumber(d.temperature_c)).slice().sort((a,b)=>b.temperature_c-a.temperature_c);
 const latest=found[0];return {v:latest?.temperature_c??null,q:latest?quality(n,now,latest.temperature_sampled_at,330000):'missing',disk:latest};
}
function rowMetrics(n,now){
 const q=quality(n,now),g=arr(n.gpus),m=n.memory,disks=phys(n),dmax=maxTemp(n,now),nic=chooseNIC(n),rate=activeRate(n,now),allLLM=arr(n.llms);
 const rr=diskTotal(n,'read_bytes_s'),wr=diskTotal(n,'write_bytes_s');
 const diskq=key=>q==='current'&&ioDisks(n).filter(d=>isNumber(d[key])).every(d=>validAt(d.io_sampled_at||n.sampled_at,now,30000))?'current':'stale';
 const matched=disks.filter(d=>isNumber(d.read_bytes_s)&&isNumber(d.write_bytes_s)).length;
 const lan=nic?.name||'NIC未取得';
 const nicUse=dir=>isNumber(nic?.[dir])&&isNumber(nic?.link_speed_bps)&&nic.link_speed_bps>0?nic[dir]*8/nic.link_speed_bps*100:null;
 const recentLLM=allLLM.filter(x=>validAt(x.sampled_at,now,12000));
 const llmStatus=allLLM.length?(recentLLM.length?recentLLM.map(x=>x.status||'未取得').join(' / '):allLLM.map(x=>x.status||'未取得').join(' / ')):'観測元未登録';
 const llmq=!allLLM.length||recentLLM.length===allLLM.length?'current':'stale';
 const base={at:n.sampled_at};
 return [words(String(n.id),q),metric(n.cpu_pct,q,'%',0,base),metric(cpuTemp(n),q,'℃',1,base),metric(max(arr(n.fans).map(a=>a.rpm)),q,'rpm',0,base),metric(max(g.map(a=>a.utilization_pct)),q,'%',0,{...base,note:'GPU別最大使用率'}),metric(max(g.map(a=>a.temperature_c)),q,'℃',1,{...base,note:'取得済GPU別最高温度'}),g.length&&g.every(a=>a.memory_kind==='shared')?words('共有RAM',q,{...base,note:'ユニファイドメモリ。専用VRAMではない'}):metric(max(g.map(vram)),q,'%',0,{...base,note:'専用VRAM、GPU別最大使用率。共有RAMは除外'}),metric(ratio(m?.used_bytes,m?.total_bytes),q,'%',0,{...base,note:m?.definition||'OSの実測RAM定義'}),metric(isNumber(m?.total_bytes)?m.total_bytes/1073741824:null,q,'GiB',1,base),metric(isNumber(m?.total_bytes)&&isNumber(m?.used_bytes)&&m.used_bytes<=m.total_bytes?(m.total_bytes-m.used_bytes)/1073741824:null,q,'GiB',1,{...base,note:m?.definition?.includes('PhysMem')?'内訳上の未使用容量。再利用可能キャッシュを含む可用余裕は別指標。':m?.definition||'OSの実測RAM定義'}),metric(disks.length||n.disk_inventory==='complete'?disks.length:null,q,'台',0,{...base,partial:n.disk_inventory!=='complete',note:'取得済物理デバイス。I/O別行・RAID論理除外'}),metric(dmax.v,dmax.q,'℃',1,{at:dmax.disk?.temperature_sampled_at,note:'取得済ディスクの最高温度'}),metric(isNumber(rr.v)?rr.v/1e6:null,diskq('read_bytes_s'),'MB/s',2,{partial:rr.partial,note:'識別済OS/物理I/Oの実測合計。* は一部取得'}),metric(isNumber(wr.v)?wr.v/1e6:null,diskq('write_bytes_s'),'MB/s',2,{partial:wr.partial,note:'識別済OS/物理I/Oの実測合計。* は一部取得'}),words(disks.length?matched+'/'+disks.length+(arr(n.disks).some(d=>d.kind==='I/O counter')?' +別':''):null,q,{note:'物理I/O照合数。別行は独立OSカウンタ'}),metric(isNumber(nic?.rx_bytes_s)?nic.rx_bytes_s*8/1e6:null,q,'Mb/s',2,{...base,note:lan}),metric(isNumber(nic?.tx_bytes_s)?nic.tx_bytes_s*8/1e6:null,q,'Mb/s',2,{...base,note:lan}),metric(n.rtt_ms,q,'ms',1,base),metric(n.loss_pct,q,'%',1,base),metric(isNumber(nic?.link_speed_bps)&&nic.link_speed_bps>0?nic.link_speed_bps/1e9:null,q,'Gb/s',2,{...base,note:lan}),words(isNumber(nicUse('rx_bytes_s'))&&isNumber(nicUse('tx_bytes_s'))?nicUse('rx_bytes_s').toFixed(1)+'/'+nicUse('tx_bytes_s').toFixed(1):null,q,{note:lan+' の受信/送信・実リンク速度比率'}),words(allLLM.map(modelLabel).join(' / '),llmq,{note:allLLM.map(a=>a.engine||'エンジン未取得').join(' / ')}),words(llmStatus,llmq),metric(rate?.value,rate&&validAt(rate.m.sampled_at,now,12000)?'current':'stale','tok/s',1,{at:rate?.m.sampled_at,note:rate?rate.m.name+' · '+rate.basis:'生成速度未取得・待機時に計測生成なし',aggregate:!!rate&&rate.basis.includes('集計')})];
}
function findGPU(list,id){const a=arr(list).filter(g=>gpuKey(g)===id);return id&&a.length===1?a[0]:null}
function findLLM(list,id){return id?arr(list).find(m=>modelKey(m)===id)||null:null}
function tracesFor(history,gpuID,llmID,now){
 const rules=[['cpu','CPU 負荷','%',100,2,p=>p.cpu_pct],['ct','CPU 温度','℃',110,1,p=>p.cpu_temperature_c],['ram','RAM','%',100,3,p=>p.ram_pct],['gpu','GPU 負荷','%',100,2,p=>gpuID.startsWith('snapshot-name:')?null:findGPU(p.gpus,gpuID)?.utilization_pct],['gt','GPU 温度','℃',110,1,p=>gpuID.startsWith('snapshot-name:')?null:findGPU(p.gpus,gpuID)?.temperature_c],['v','VRAM','%',100,3,p=>gpuID.startsWith('snapshot-name:')?null:vram(findGPU(p.gpus,gpuID))],['speed','LLM','tok/s',32,2,p=>decode(findLLM(p.llms,llmID)).value]];
 return rules.map(([key,name,unit,minimum,group,get])=>{
  const map=new Map();for(const p of arr(history?.samples)){
   const a=ts(key==='speed'?findLLM(p.llms,llmID)?.sampled_at:p.at),v=get(p);
   if(!Number.isFinite(a)||a<now-60000||a>now+500||!isNumber(v))continue;
   map.set(a,{at:a,value:v});
  }
  const points=[...map.values()].sort((a,b)=>a.at-b.at);
  const bound=max(points.map(p=>p.value));const maxAxis=Math.max(minimum,bound===null?minimum:Math.ceil(bound/10)*10);
  const segments=[];let groupPoints=[];
  for(const p of points){if(groupPoints.length&&p.at-groupPoints.at(-1).at>2500){if(groupPoints.length>1)segments.push(groupPoints);groupPoints=[]}groupPoints.push(p)}
  if(groupPoints.length>1)segments.push(groupPoints);
  return{key,name,unit,maxAxis,group,points,segments};
 });
}
function threshold(s,node,kind,device,value){
 if(!isNumber(value))return'';
 const settings=arr(s.warnings).filter(t=>t.node_id===String(node.id)&&t.metric===kind&&(t.device_id===device||!t.device_id));
 // A per-device setting wins; ambiguous duplicates are never guessed.
 const specific=settings.filter(t=>t.device_id===device&&device); const candidates=specific.length?specific:settings.filter(t=>!t.device_id);const t=candidates.length===1?candidates[0]:null;
 if(!t)return'';if(isNumber(t.critical)&&value>=t.critical)return'hot';if(isNumber(t.warn)&&value>=t.warn)return'warn';return'';
}
function display(v,suffix=false,stalePrefix=true){
 if(v.value===null)return'—';
 if(typeof v.value==='string')return (stalePrefix&&v.quality==='stale'?'前 ':'')+v.value;
 return(stalePrefix&&v.quality==='stale'?'前 ':'')+v.value.toFixed(v.digits)+(suffix&&v.unit?' '+v.unit:'')+(v.partial?'*':'')+(v.aggregate?'集':'');
}
if(typeof module!=='undefined'&&module.exports)module.exports={isNumber,fmt,bytes,throughput,network,ratio,jst,statusClass,rowMetrics,tracesFor,threshold,decode,display};
if(typeof document==='undefined')return;
const $=s=>document.querySelector(s);
if(!$('#chrono-board')){
 let mounted=false;
 root.refreshResourceMonitor=()=>{
  const f=$('#resourceMonitorFrame');if(!f)return false;
  if(!mounted){f.src=f.dataset.src;mounted=true;f.addEventListener('load',()=>{try{f.contentWindow?.refreshChrono?.()}catch{}})}
  else try{f.contentWindow?.refreshChrono?.()}catch{}
  return true;
 };
 root.addEventListener('message',e=>{const f=$('#resourceMonitorFrame');if(e.origin===location.origin&&e.source===f?.contentWindow&&e.data?.type==='rencrow-chrono-size'&&Number.isFinite(e.data.height)&&e.data.height>300&&e.data.height<30000)f.style.height=Math.ceil(e.data.height)+'px'});
 return;
}
const S={sel:0,mode:0,angle:0,hold:false,snapshot:{nodes:[],history:[]},time:Date.now(),pending:false,error:false,gpuByHost:new Map(),llmByHost:new Map()};
const el=(tag,cls,text)=>{const x=document.createElement(tag);if(cls)x.className=cls;if(text!==undefined)x.textContent=String(text);return x};
const svg=(tag,attributes)=>{const x=document.createElementNS('http://www.w3.org/2000/svg',tag);for(const [k,v] of Object.entries(attributes))x.setAttribute(k,String(v));return x};
const navNodes=[],busNodes=[],panels=[];
let activeFetch=null;
function nodeAt(i){const n=arr(S.snapshot.nodes).find(n=>String(n.id)===String(201+i))||{id:String(201+i),status:'未登録・未取得'};return S.error&&n.sampled_at?{...n,status:'未取得（前回値）'}:n;}
function nodeLabel(n){return n.status==='オンライン'?(quality(n,S.time)==='current'?'稼働':'前回値'):n.status==='単発取得（常設未接続）'?'単発・前回':n.status==='取得中'?'取得中':n.status==='取得中（前回値）'||n.status==='未取得（前回値）'?'前回値':n.status==='オフライン'?'オフライン':n.status==='ホスト鍵確認待ち'?'鍵未確認':n.status==='未登録'||n.status==='未登録・未取得'?'未登録':'取得不可';}
function chosenGPU(n){const a=arr(n.gpus);let id=S.gpuByHost.get(n.id);if(id!==undefined&&findGPU(a,id))return findGPU(a,id);const first=a.find(g=>gpuKey(g)&&findGPU(a,gpuKey(g)));if(first){S.gpuByHost.set(n.id,gpuKey(first));return first}return a[0]||null}
function chosenLLM(n){const a=arr(n.llms);let id=S.llmByHost.get(n.id);if(id&&a.some(m=>modelKey(m)===id))return findLLM(a,id);const first=a.find(m=>modelKey(m));if(first){S.llmByHost.set(n.id,modelKey(first));return first}return null}
function setSelect(i){const next=(i%7+7)%7;let delta=(next-S.sel+7)%7;if(delta>3)delta-=7;S.angle+=delta*360/7;S.sel=next;$('#dial').style.setProperty('--rot',S.angle+'deg');draw();if(!matchMedia('(prefers-reduced-motion: reduce)').matches)$('main .grid').animate([{opacity:.45,transform:'translateY(3px)'},{opacity:1,transform:'none'}],180);}
function setMode(i){S.mode=i;draw();if(!matchMedia('(prefers-reduced-motion: reduce)').matches)$('#bus').animate([{opacity:.5,transform:'translateY(3px)'},{opacity:1,transform:'none'}],200)}
for(let i=0;i<7;i++){
 const b=el('button','',201+i);b.type='button';b.onclick=()=>setSelect(i);$('#servers').append(b);navNodes.push(b);
 const r=el('button','node');r.type='button';r.onclick=()=>setSelect(i);$('#bus').append(r);busNodes.push(r);
}
names.forEach((name,i)=>{const b=el('button','',name);b.type='button';b.onclick=()=>setMode(i);$('#modes').append(b);panels.push(b)});
$('#dial').onclick=()=>setSelect(S.sel+1);$('#dial').addEventListener('wheel',e=>{e.preventDefault();if(e.deltaY)setSelect(S.sel+Math.sign(e.deltaY))},{passive:false});
$('#alarm').onclick=()=>{if(!S.hold)refresh(true)};
$('#hold').onclick=()=>{S.hold=!S.hold;$('#hold').textContent=S.hold?'再開':'一時停止';$('#hold').setAttribute('aria-pressed',String(S.hold));draw();if(!S.hold)refresh(true)};
addEventListener('keydown',e=>{if(e.ctrlKey||e.altKey||e.metaKey||e.target?.matches('input,textarea,select,[contenteditable]'))return;if(/^[1-7]$/.test(e.key)){e.preventDefault();setSelect(+e.key-1)}else if(e.key==='ArrowLeft'||e.key==='ArrowRight'){e.preventDefault();setSelect(S.sel+(e.key==='ArrowRight'?1:-1))}});
function heading(target,text,sub){target.replaceChildren(document.createTextNode(text),el('small','',sub))}
function metricCell(v,i,warning=''){
 const cls=[focuses[S.mode].includes(i)?'focus':'',v.quality==='missing'?'miss':v.quality==='stale'?'stale':'',warning,[21,22].includes(i)?'llm-text':''].filter(Boolean).join(' ');
 const c=el('span',cls,display(v,false,false));c.dataset.quality=v.quality;c.title=[v.note,v.at?'取得 '+jst(v.at):'',v.quality==='missing'?'未取得・非対応/非搭載の区別は観測元による':v.quality==='stale'?'前回取得・現在値ではありません':''].filter(Boolean).join(' | ');return c;
}
function warningForCell(n,m,i){
 if(m.quality!=='current')return'';
 if(i===2)return threshold(S.snapshot,n,'cpu_temp','',m.value);
 if(i===1)return threshold(S.snapshot,n,'cpu','',m.value);
 if(i===7)return threshold(S.snapshot,n,'ram','',m.value);
 if(i===4||i===5||i===6){const type=i===4?'gpu':i===5?'gpu_temp':'vram';const vals=arr(n.gpus).map(g=>threshold(S.snapshot,n,type,g.id||'',i===4?g.utilization_pct:i===5?g.temperature_c:vram(g)));return vals.includes('hot')?'hot':vals.includes('warn')?'warn':''}
 if(i===11){const vals=phys(n).filter(d=>quality(n,S.time,d.temperature_sampled_at,330000)==='current').map(d=>threshold(S.snapshot,n,'disk_temp',String(d.name||''),d.temperature_c));return vals.includes('hot')?'hot':vals.includes('warn')?'warn':''}
 return'';
}
function overview(){
 const head=$('#bus .head');head.replaceChildren(...labels.map((s,i)=>{const c=el('span',focuses[S.mode].includes(i)?'focus':'');const [a,b]=s.split('/');c.append(a);if(b)c.append(el('br'),b);return c}));
 let active=0,warnings=0;
 busNodes.forEach((r,i)=>{const n=nodeAt(i),metrics=rowMetrics(n,S.time);navNodes[i].classList.toggle('active',i===S.sel);navNodes[i].setAttribute('aria-pressed',String(i===S.sel));r.className='node'+(S.sel===i?' sel':'')+(n.status==='オフライン'?' off':'');r.setAttribute('aria-pressed',String(S.sel===i));r.setAttribute('aria-label',String(n.id)+' '+nodeLabel(n));r.title=[n.status,n.sampled_at?'取得 '+jst(n.sampled_at):'取得時刻未確認'].join(' | ');
 const first=el('span','');first.append(String(n.id),el('small','',nodeLabel(n)));first.title=r.title;
 const cells=metrics.slice(1).map((m,j)=>{const w=warningForCell(n,m,j+1);if(w)warnings++;return metricCell(m,j+1,w)});
 r.replaceChildren(first,...cells);if(quality(n,S.time)==='current')active++;});
 heading($('#title'),'全端末 ｜ '+names[S.mode],`実測 ${active}/7　/　注意・異常 ${warnings}項目　/　未取得あり`);
}
function panelValue(parent,label,m,warning=''){
 const v=el('span');v.append(label);const cls=[warning==='hot'?'alert':warning==='warn'?'caution':'',m.quality==='stale'?'caution':''].filter(Boolean).join(' ');
 const value=el('em',cls,display(m,true));value.title=[m.note,m.at?jst(m.at):'',m.quality==='stale'?'前回値':''].filter(Boolean).join(' | ');v.append(value);parent.append(v);
}
function detailPanels(n,r){
 const values=[[[ '端末',words(String(n.id))],['状態',words(nodeLabel(n))],['LLM',r[21].value!==null?r[21]:r[22]]],[['CPU',r[2]],['GPU',r[5]],['Disk 最高',r[11]]],[['CPU',r[1]],['GPU',r[4]],['生成',r[23]]],[['RAM',r[7]],['空き',r[9]],['VRAM',r[6]]],[['受信 ↓',r[15]],['送信 ↑',r[16]],['RTT',r[17]]]];
 const indexes=[[-1,-1,21],[2,5,11],[1,4,23],[7,9,6],[15,16,17]];
 panels.forEach((b,i)=>{b.classList.toggle('active',i===S.mode);b.setAttribute('aria-pressed',String(i===S.mode));b.replaceChildren(el('b','',names[i]));values[i].forEach(([k,m],j)=>panelValue(b,k,m,warningForCell(n,m,indexes[i][j])))});
 $('#detail').textContent='▶ '+n.id+' / '+nodeLabel(n)+'　CPU '+display(r[2],true)+'　GPU '+display(r[5],true)+'　DISK MAX '+display(r[11],true)+'　↓ '+display(r[15],true)+' ↑ '+display(r[16],true)+'　'+display(r[23],true)+'　｜　取得 '+jst(n.sampled_at)+(n.source?'　'+n.source:'')+(isNumber(n.memory?.pressure_free_pct)?'　RAM: '+n.memory.definition+' / OS可用余裕指標 '+n.memory.pressure_free_pct.toFixed(0)+'%':'');
}
function diskKind(d){if(d.kind==='I/O counter')return'独立OS I/O';if(d.kind==='RAID logical')return'RAID論理';if(d.bus&&/nvme/i.test(d.bus))return'NVMe';return d.kind&&!['unknown','Unspecified'].includes(d.kind)?d.kind:'種別未取得'}
function diskTable(n){
 const physical=phys(n);const q=quality(n,S.time);heading($('#drives'),n.id+' 物理ディスク',(n.disk_inventory==='complete'?String(physical.length).padStart(2,'0'):physical.length?physical.length+'*':'未取得')+' UNITS ・ MB/s');
 const tbody=$('tbody');tbody.replaceChildren();
 for(const d of arr(n.disks)){
  const tr=el('tr');const title=el('td','',d.name||'識別名未取得');title.append(el('small','', ' '+diskKind(d)));title.title=[d.model,d.mapping,d.health,d.total_bytes?bytes(d.total_bytes):''].filter(Boolean).join(' | ');tr.append(title);
  const t=metric(d.temperature_c,quality(n,S.time,d.temperature_sampled_at,330000),'℃',1,{at:d.temperature_sampled_at});
  const ioq=quality(n,S.time,d.io_sampled_at||n.sampled_at,30000),rw=[metric(isNumber(d.read_bytes_s)?d.read_bytes_s/1e6:null,ioq,'MB/s',2,{at:d.io_sampled_at}),metric(isNumber(d.write_bytes_s)?d.write_bytes_s/1e6:null,ioq,'MB/s',2,{at:d.io_sampled_at})];
  for(const x of [t,...rw,metric(ratio(d.used_bytes,d.total_bytes),q,'%',1),metric(isNumber(d.available_bytes)?d.available_bytes/1e12:null,q,'TB',2)]){
   const isTemp=x===t;const warning=isTemp&&x.quality==='current'?threshold(S.snapshot,n,'disk_temp',String(d.name||''),x.value):'';const c=el('td',x.quality==='missing'?'miss':x.quality==='stale'?'stale':warning,display(x,isTemp||x.unit==='%'));c.title=[x.at?'取得 '+jst(x.at):'',x.quality==='missing'?'対応不明・物理値未確定':x.quality==='stale'?'前回値':'',d.mapping||''].filter(Boolean).join(' | ');tr.append(c);
  }
  tbody.append(tr);
 }
 if(!arr(n.disks).length){const tr=el('tr');const td=el('td','miss',nodeLabel(n)+'：ディスク情報未取得');td.colSpan=6;tr.append(td);tbody.append(tr)}
 const partial=arr(n.disks).filter(d=>d.kind==='I/O counter').length;
 $('#note').textContent='温度取得 '+physical.filter(d=>isNumber(d.temperature_c)).length+'/'+(physical.length||'未取得')+'　｜　'+(partial?'I/O対応未確定 '+partial+'件は別行。　':'')+'* は取得済み台数/一部。容量・使用量は論理と分離。前＝前回値。'+(arr(n.disks).some(d=>isNumber(d.combined_bytes_s))?' 読書合計のみ取得した装置は詳細へ。':'');
 const list=$('#device-details');list.replaceChildren();const line=t=>list.append(el('div','',t));
 if(n.cpu_model)line('CPU '+n.cpu_model);if(n.memory)line('RAM '+bytes(n.memory.used_bytes)+' / '+bytes(n.memory.total_bytes)+' ｜ '+(n.memory.definition||'OS実測')+(isNumber(n.memory.pressure_free_pct)?' ｜ OS可用余裕指標 '+fmt(n.memory.pressure_free_pct,'%',0):'')+' ｜ 取得 '+jst(n.sampled_at));for(const f of arr(n.fans))line('FAN '+(f.name||f.id||'')+' '+fmt(f.rpm,' rpm',0));
 for(const g of arr(n.gpus)){line('GPU '+(g.id?g.id+' / ':'')+(g.name||'識別未取得')+' ｜ '+fmt(g.utilization_pct,'%')+' / '+fmt(g.temperature_c,' ℃')+' ｜ '+(g.memory_kind==='dedicated'?'専用VRAM '+bytes(g.used_bytes)+' / '+bytes(g.total_bytes):g.memory_kind==='shared'?'共有RAM '+bytes(g.used_bytes)+'（専用VRAMなし）':'VRAM種別未取得')+(isNumber(g.fan_pct)?' ｜ FAN '+fmt(g.fan_pct,'%',0)+'（rpmでない）':''));}
 if(!arr(n.llms).length)line('LLM：観測元未登録（稼働・停止は未確認）');
 for(const m of arr(n.llms)){const v=decode(m);line('LLM '+modelLabel(m)+' / '+(m.engine||'エンジン未取得')+' / '+(m.status||'未取得')+' ｜ decode '+fmt(v.value,' tok/s')+' '+v.basis+' ｜ prefill '+fmt(num(m.prefill_tps)??num(m.prefill_tps_engine),' tok/s')+(isNumber(m.prefill_tps_engine)?'（engine集計）':'')+' ｜ 取得 '+jst(m.sampled_at)+(m.model_sampled_at?' ｜ モデル確認 '+jst(m.model_sampled_at):'')+(isNumber(m.request_count)?' ｜ 処理中 '+m.request_count+'件':''));if(isNumber(m.decode_tps_engine)||isNumber(m.prefill_tps_engine))line('エンジン集約指標（瞬時・要求別未確認） '+fmt(m.decode_tps_engine,' decode tok/s')+' / '+fmt(m.prefill_tps_engine,' prefill tok/s'));if(isNumber(m.decode_tps_lifetime)||isNumber(m.prefill_tps_lifetime))line('累積実測（現在値ではない） '+fmt(m.decode_tps_lifetime,' decode tok/s')+' / '+fmt(m.prefill_tps_lifetime,' prefill tok/s'));}
 for(const d of arr(n.disks)){line('Disk '+(d.name||'識別未取得')+' / '+diskKind(d)+' / '+(d.model||'モデル未取得')+' ｜ '+bytes(d.total_bytes)+' ｜ '+(d.mapping||'I/O照合状態未取得'));if(isNumber(d.combined_bytes_s))line(d.name+' 読書合計のみ '+fmt(d.combined_bytes_s/1e6,' MB/s',2));}
 for(const a of arr(n.network))line('NIC '+(a.name||'')+' ｜ ↓ '+network(a.rx_bytes_s)+' ↑ '+network(a.tx_bytes_s)+' ｜ link '+fmt(isNumber(a.link_speed_bps)?a.link_speed_bps/1e9:null,' Gb/s',2));
 for(const v of arr(n.volumes))line('論理 '+(v.name||'Volume')+' '+bytes(v.used_bytes)+' / '+bytes(v.total_bytes)+'、空き '+bytes(v.available_bytes)+(v.device?' ｜ '+v.device:''));
 if(!list.childNodes.length)line('機器・モデル詳細未取得');
}
function graph(n){
 const currentGPU=chosenGPU(n),currentLLM=chosenLLM(n),gid=gpuKey(currentGPU||{}),mid=modelKey(currentLLM||{}),hist=arr(S.snapshot.history).find(h=>String(h.id)===String(n.id));
 heading($('#scope'),n.id+' 稼働推移',S.hold?'一時停止':'直近 60 秒');
 const controls=$('#trace-selectors');const previousControl=controls.contains(document.activeElement)?document.activeElement.dataset.key:null;controls.replaceChildren();
 function controller(a,key,active,func,kind){if(a.length<2)return;a.forEach(x=>{if(!key(x)||a.filter(v=>key(v)===key(x)).length!==1)return;const b=el('button',key(x)===active?'active':'',kind+' '+(x.name||key(x)));b.type='button';b.dataset.key=kind+':'+key(x);b.title=(x.id||'')+' '+(x.name||'');b.setAttribute('aria-pressed',String(key(x)===active));b.onclick=()=>{func(key(x));draw()};controls.append(b)})}
 controller(arr(n.gpus),gpuKey,gid,v=>S.gpuByHost.set(n.id,v),'GPU');controller(arr(n.llms),modelKey,mid,v=>S.llmByHost.set(n.id,v),'LLM');if(previousControl){[...controls.querySelectorAll('button')].find(b=>b.dataset.key===previousControl)?.focus({preventScroll:true})}
 const q=quality(n,S.time),rate=decode(currentLLM),lq=validAt(currentLLM?.sampled_at,S.time,12000)?'current':'stale';
 const vals=[metric(n.cpu_pct,q,'%',0),metric(cpuTemp(n),q,'℃',1),metric(ratio(n.memory?.used_bytes,n.memory?.total_bytes),q,'%',0),metric(currentGPU?.utilization_pct,q,'%',0),metric(currentGPU?.temperature_c,q,'℃',1),metric(vram(currentGPU),q,'%',0),metric(rate.value,lq,'tok/s',1,{note:rate.basis})];
 const chart=$('#traces');chart.replaceChildren();
 tracesFor(hist,gid,mid,S.time).forEach((trace,i)=>{
  const now=S.time;const val=vals[i];const vmax=Math.max(trace.maxAxis,isNumber(val.value)?Math.ceil(val.value/10)*10:trace.maxAxis);const w=warningForCell(n,val,[1,2,7,4,5,6,23][i]);
  const color=w==='hot'?'#ff846f':w==='warn'?'#ffd26e':trace.group===1?'#cef98a':trace.group===3?'#82ead6':'#77ffab';
  const row=el('div','trace'+(S.mode===trace.group?' mark':''));row.title='縦軸 0–'+vmax+' '+trace.unit+'・実測欠落は空白・'+trace.points.length+'点';row.append(el('label','',trace.name));
  const picture=svg('svg',{'aria-hidden':'true',viewBox:'0 0 600 38',preserveAspectRatio:'none'});picture.style.color=color;
  const xy=p=>[Math.max(0,Math.min(600,(p.at-(now-60000))/100)),36-34*p.value/vmax];
  trace.segments.forEach(segment=>picture.append(svg('polyline',{fill:'none',stroke:'currentColor','stroke-width':1.3,'stroke-linejoin':'round','vector-effect':'non-scaling-stroke',points:segment.map(p=>xy(p).map(v=>v.toFixed(2)).join(',')).join(' ')})));
  trace.points.forEach(p=>{const [x,y]=xy(p);picture.append(svg('circle',{cx:x.toFixed(2),cy:y.toFixed(2),r:1.3,fill:'currentColor'}))});row.append(picture);
  let missing=i===5&&currentGPU?.memory_kind==='shared'?'共有RAM':i===6&&currentLLM?currentLLM.status||'未取得':'未取得';
  const output=el('output',val.quality==='missing'?'status':val.quality==='stale'?'stale-text':'');
  if(val.value===null)output.textContent=missing;else{if(val.quality==='stale')output.append(el('small','stale-mark','前 '));output.append(display(val,false,false),el('small','trace-unit',' '+trace.unit));output.style.color=val.quality==='stale'?'#ffd26e':color}
  output.title=[val.note,trace.points.length+'実測点',trace.points.length===0?'60秒履歴未取得':''].filter(Boolean).join(' | ');row.append(output);chart.append(row);
 });
}
function draw(){
 if(!S.hold)S.time=Date.now();$('time').textContent=clock(S.time)+' JST';
 const mark=S.error?'取得失敗 / 前回値':S.hold?'表示一時停止':S.snapshot.pending?'実測 / 取得中':S.snapshot.stale?'実測 / 一部未取得':S.snapshot.nodes?.length?(S.snapshot.nodes.some(n=>quality(n,S.time)==='current')?'実測 / キャッシュ':'実測 / 前回値'):'実測 / 未設定';$('#capture-status').textContent=mark;
 overview();const n=nodeAt(S.sel),r=rowMetrics(n,S.time);detailPanels(n,r);diskTable(n);graph(n);
}
function isVisible(){if(document.hidden)return false;try{if(root.frameElement)return root.frameElement.ownerDocument.getElementById('panel-resources')?.classList.contains('active')}catch{return false}return true}
async function refresh(force=false){
 if(S.hold||(!force&&!isVisible())||activeFetch)return activeFetch;
 const ctl=new AbortController();const timer=setTimeout(()=>ctl.abort(),8000);
 activeFetch=(async()=>{try{const res=await fetch('/viewer/resource-monitor',{method:'GET',credentials:'same-origin',cache:'no-store',signal:ctl.signal});if(!res.ok)throw new Error('HTTP '+res.status);const snapshot=await res.json();if(!snapshot||!Array.isArray(snapshot.nodes))throw new Error('invalid snapshot');if(!S.hold){S.snapshot=snapshot;S.error=false;draw()}return true}catch{if(!S.hold){S.error=true;draw()}return false}finally{clearTimeout(timer);activeFetch=null}})();return activeFetch;
}
root.refreshChrono=refresh;draw();refresh(true);setInterval(()=>{if(!S.hold&&isVisible()){refresh()}},1000);
if(root.parent!==root&&typeof ResizeObserver!=='undefined'){
 let last=0;const send=()=>{const h=Math.ceil(document.body.getBoundingClientRect().height);if(h!==last){last=h;root.parent.postMessage({type:'rencrow-chrono-size',height:h},location.origin)}};new ResizeObserver(send).observe(document.body);send();
}
})(typeof window!=='undefined'?window:globalThis);
