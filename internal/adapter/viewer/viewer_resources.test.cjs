const test=require('node:test'),assert=require('node:assert/strict');
const fs=require('node:fs'),path=require('node:path');
const ui=require('./assets/js/tabs/resources.js');
test('unknown vs measured zero; units',()=>{
 assert.equal(ui.fmt(null,'%'),'未取得');
 assert.equal(ui.fmt(0,'%'),'0.0%');
 assert.equal(ui.bytes(1073741824),'1.0 GiB');
 assert.equal(ui.network(125000),'1.00 Mbps');
 assert.equal(ui.ratio(20,0),null);
 assert.equal(ui.ratio(50,100),50);
});
test('JST midnight, prior observation and unregistered labels',()=>{
 assert.match(ui.jst('2026-12-24T15:00:00Z'),/2026\/12\/25.*00:00:00 JST/);
 assert.equal(ui.jst(null),'未取得');
 assert.equal(ui.statusClass('未取得（前回値）'),'stale');
 assert.equal(ui.statusClass('未登録'),'unregistered');
 assert.equal(ui.statusClass('ホスト鍵確認待ち'),'unknown');
});
test('Viewer entry and data-only read',()=>{
 const html=fs.readFileSync(path.join(__dirname,'viewer.html'),'utf8');
 const asset=fs.readFileSync(path.join(__dirname,'assets/js/tabs/resources.js'),'utf8');
 assert.match(html,/data-tab="resources"/);assert.match(html,/value="resources"/);assert.match(html,/id="panel-resources"/);
 assert.match(asset,/method:'GET',credentials:'same-origin',cache:'no-store'/);
 assert.doesNotMatch(asset,/innerHTML|location\.reload|method:'POST'/);
});
