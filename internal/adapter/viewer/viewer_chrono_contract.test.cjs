const test=require('node:test'),assert=require('node:assert/strict');
const ui=require('./assets/js/tabs/resources.js');
const fs=require('node:fs'),path=require('node:path');
const base=path.join(__dirname,'assets');
test('approved Chrono document keeps rotor, five panels and traces, no simulated producer',()=>{
 const target=path.join(base,'pages/resource-monitor.html');
 assert.ok(fs.existsSync(target),'Chrono production document absent');
 const html=fs.readFileSync(target,'utf8');
 const js=fs.readFileSync(path.join(base,'js/tabs/resources.js'),'utf8');
 assert.match(html,/class="rotor"/);assert.match(html,/@font-face\{font-family:Chrono/);
 assert.match(html,/id=modes/);assert.match(html,/id=traces/);assert.match(html,/id=bus/);
 assert.doesNotMatch(js,/Math\.sin|function data\(|\bwave\s*\(/);assert.doesNotMatch(html,/DEMO \/ 模擬値|SIMULATION|異常テスト/);
});
test('24 fields, no fabricated zero, stable GPU representatives and shared memory',()=>{
 const at='2026-12-25T08:00:00Z';
 const n={id:'205',status:'オンライン',sampled_at:at,cpu_pct:0,gpus:[{id:'a',memory_kind:'dedicated',utilization_pct:32,temperature_c:58,total_bytes:16,used_bytes:7},{id:'b',memory_kind:'dedicated',utilization_pct:15,temperature_c:61,total_bytes:16,used_bytes:15},{id:'shared',memory_kind:'shared',total_bytes:128,used_bytes:120}],disks:[{name:'Physical 0',kind:'HDD',read_bytes_s:0,write_bytes_s:0},{name:'OS Disk 1',kind:'I/O counter',read_bytes_s:0,write_bytes_s:0}],memory:{total_bytes:128,used_bytes:64}};
 const row=ui.rowMetrics(n,Date.parse(at));assert.equal(row.length,24);assert.equal(row[1].value,0);assert.equal(row[2].value,null);assert.equal(row[4].value,32);assert.equal(row[5].value,61);assert.equal(row[6].value,93.75);assert.equal(row[10].value,1);assert.equal(row[12].value,0);assert.equal(row[17].value,null);
 assert.equal(ui.rowMetrics({...n,sampled_at:'2026-12-25T07:00:00Z'},Date.parse(at))[1].quality,'stale');
});
test('history uses real sparse samples and independent max axis; no gap interpolation',()=>{
 const now=Date.parse('2026-12-25T08:00:00Z');
 const points=ui.tracesFor({samples:[{at:new Date(now-55000).toISOString(),cpu_pct:0},{at:new Date(now-5000).toISOString(),cpu_pct:99},{at:new Date(now-4000).toISOString(),cpu_pct:90}]},'','',now);
 assert.equal(points.length,7);assert.equal(points[0].points.length,3);assert.equal(points[0].segments.length,1);assert.equal(points[0].segments[0].length,2);assert.equal(points[1].points.length,0);
});

test('active engine gauge is not a currently verified request; verified zero and tall axis',()=>{
 const t='2026-12-25T08:00:00Z',n=Date.parse(t);
 assert.equal(ui.decode({status:'生成中',decode_tps_engine:25,basis:'エンジン集約実測（要求別・瞬時速度未確認）'}).value,null);
 assert.equal(ui.decode({status:'生成中',decode_tps:0}).value,0);
 assert.equal(ui.decode({status:'待機中',decode_tps:20}).value,null);
 const h={samples:[{at:t,llms:[{name:'M',status:'生成中',sampled_at:t,decode_tps:137.3}]}]};
 const tr=ui.tracesFor(h,'','M',n)[6];assert.equal(tr.maxAxis,140);assert.equal(tr.points[0].value,137.3);
 assert.equal(ui.threshold({warnings:[]},{id:'201'},'disk_temp','Physical 1',54),'');
 assert.equal(ui.threshold({warnings:[{node_id:'201',metric:'disk_temp',device_id:'Physical 1',warn:45,critical:60}]},{id:'201'},'disk_temp','Physical 1',54),'warn');
 assert.equal(ui.threshold({warnings:[{node_id:'201',metric:'disk_temp',device_id:'Physical 2',warn:40,critical:45}]},{id:'201'},'disk_temp','Physical 1',54),'');
});
