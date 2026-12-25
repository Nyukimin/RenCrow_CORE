const {chromium}=require(process.env.RENCROW_CHRONO_PLAYWRIGHT||'playwright');
const assert=require('node:assert/strict');
const fs=require('node:fs');const path=require('node:path');
const [url,out]=process.argv.slice(2);
(async()=>{
 const browser=await chromium.launch({...(process.env.RENCROW_CHRONO_CHROME?{executablePath:process.env.RENCROW_CHRONO_CHROME}:{}),headless:true,args:['--disable-gpu','--disable-background-networking','--disable-sync','--disable-component-update','--no-first-run']});
 try{
 for(const [name,width,height] of [['PC',1440,1050],['mobile',390,844]]){
  const context=await browser.newContext({viewport:{width,height},deviceScaleFactor:1,isMobile:name==='mobile',hasTouch:name==='mobile'});const page=await context.newPage();let reads=0,phase='';const errors=[];page.on('pageerror',e=>errors.push(String(e)));
  await page.route('**/*',async route=>{const req=route.request(),u=new URL(req.url());if(u.origin!==url||!['GET','HEAD'].includes(req.method()))return route.fulfill({status:403,body:''});if(u.pathname==='/viewer/resource-monitor'){reads++;
   if(process.env.RENCROW_CHRONO_SYNTHETIC==='1'&&phase){const response=await route.fetch();const payload=await response.json();const old=payload.nodes.find(x=>x.id==='204');if(phase==='offline')Object.assign(old,{status:'オフライン',cpu_pct:null,sampled_at:null});if(phase==='unknown')Object.assign(old,{status:'取得不可・稼働不明',cpu_pct:null,sampled_at:null});if(phase==='online')Object.assign(old,{status:'オンライン',cpu_pct:0,sampled_at:new Date().toISOString()});return route.fulfill({response,json:payload})}
   return route.continue()}if(u.pathname==='/viewer'||u.pathname.startsWith('/viewer/assets/')||u.pathname==='/viewer/runtime-config'||u.pathname==='/reference')return route.continue();return route.fulfill({status:404,contentType:'application/json',body:'{}'})});
  await page.goto(url+'/viewer?tab=resources',{waitUntil:'domcontentloaded',timeout:20000});
  const f=page.frameLocator('#resourceMonitorFrame');await f.locator('#bus .node').first().waitFor({timeout:20000});await f.locator('#modes button').first().waitFor();
  await page.waitForTimeout(1000);
  assert.equal(await f.locator('#bus .node').count(),7);assert.equal(await f.locator('#bus .head span').count(),24);assert.equal(await f.locator('#modes button').count(),5);assert.equal(await f.locator('#traces .trace').count(),7);
  for(let i=0;i<7;i++){
   await f.locator('#servers button').nth(i).click();assert.equal(await f.locator('#bus .sel').count(),1);assert.match(await f.locator('#scope').innerText(),new RegExp(String(201+i)));
   for(let m=0;m<5;m++){await f.locator('#modes button').nth(m).click();assert.equal(await f.locator('#modes button.active').count(),1);assert.equal(await f.locator('#traces .trace').count(),7);assert.equal(await f.locator('#modes button').count(),5)}
  }
  await f.locator('#servers button').nth(0).click();await f.locator('#modes button').first().click();
  await page.waitForTimeout(400);
  const screenshot=async(filename)=>{
   // Capture actual frame document; it is the approved design, isolated from unrelated chat UI.
   const frame=page.frames().find(f=>f.url().includes('/viewer/assets/pages/resource-monitor.html'));
   const size=await frame.evaluate(()=>({w:document.body.getBoundingClientRect().width,h:document.body.getBoundingClientRect().height,scroll:document.documentElement.scrollWidth,viewport:innerWidth,rows:document.querySelectorAll('.node').length,rot:document.querySelector('#dial').style.getPropertyValue('--rot'),font:document.fonts.check('18px Chrono','123'),cells:[...document.querySelectorAll('#bus .node')].map(n=>n.childElementCount),hist:document.querySelectorAll('.trace').length}));
   assert.equal(size.rows,7);assert.equal(size.hist,7);assert.ok(size.font);assert.ok(size.cells.every(x=>x===24));assert.ok(size.scroll<=size.viewport+2,JSON.stringify(size));
   return size;
  };
  let initial=await screenshot('Chrono_'+name+'_201_previous.png');
  const frame=page.frames().find(f=>f.url().includes('/viewer/assets/pages/resource-monitor.html'));
  const ioCount=await f.locator('tbody tr').count();
  if(process.env.RENCROW_CHRONO_EXPECT_201==='9+1')assert.equal(ioCount,10,'9 observed physical + independent IO row');
  await f.locator('#dial').click();assert.match(await f.locator('#scope').innerText(),/202/);await f.locator('#dial').hover();await page.mouse.wheel(0,100);await page.waitForTimeout(100);assert.match(await f.locator('#scope').innerText(),/203/);
  await f.locator('#dial').focus();await page.keyboard.press('ArrowRight');assert.match(await f.locator('#scope').innerText(),/204/);await page.keyboard.press('5');assert.match(await f.locator('#scope').innerText(),/205/);
  await f.locator('#device-info summary').click();await page.waitForTimeout(300);let detail=await f.locator('#device-details').innerText();assert.ok(detail.includes('GPU'));
  await screenshot('Chrono_'+name+'_205_previous.png');
  await f.locator('#hold').click();const before=reads;await page.waitForTimeout(2100);assert.equal(reads,before,'pause must not poll UI');assert.match(await f.locator('#capture-status').innerText(),/一時停止/);await f.locator('#hold').click();await page.waitForTimeout(1200);assert.ok(reads>before);
  if(process.env.RENCROW_CHRONO_SYNTHETIC==='1'){
   await f.locator('#servers button').nth(4).click();const choices=f.locator('#trace-selectors button').filter({hasText:'GPU '});assert.equal(await choices.count(),2);await choices.nth(0).click();const a=await f.locator('.trace').nth(3).locator('output').innerText();await choices.nth(1).click();const b=await f.locator('.trace').nth(3).locator('output').innerText();assert.notEqual(a,b);assert.ok(await f.locator('#traces svg polyline').count()>0,'real-time history paths fixture');assert.match(await f.locator('.trace').nth(6).getAttribute('title'),/0–140/);
   phase='offline';await f.locator('#alarm').click();await f.locator('#bus .node').nth(3).filter({hasText:'オフライン'}).waitFor({timeout:4000});assert.match(await f.locator('#bus .node').nth(3).getAttribute('class'),/off/);
   phase='unknown';await f.locator('#alarm').click();await f.locator('#bus .node').nth(3).filter({hasText:'取得不可'}).waitFor({timeout:4000});assert.doesNotMatch(await f.locator('#bus .node').nth(3).getAttribute('class'),/ off/);
   phase='online';await f.locator('#alarm').click();await f.locator('#bus .node').nth(3).filter({hasText:'稼働'}).waitFor({timeout:4000});assert.equal(await f.locator('#bus .node').nth(3).locator('span').nth(1).innerText(),'0');
   phase='';console.log(name,'synthetic GPU switch, seven history traces, dynamic axis, offline/unknown/reconnect true zero PASS');
  }
  const sticky=await frame.evaluate(()=>{const bus=document.querySelector('#bus');bus.scrollLeft=500;const row=document.querySelector('#bus .node span:first-child');return Math.abs(row.getBoundingClientRect().left-bus.getBoundingClientRect().left)<4});assert.ok(sticky,'sticky node cell');
  assert.equal(await page.locator('.input-bar').isVisible(),false,'composer overlays resource tab');
  if(errors.length)throw Error('page JS errors '+errors.join(';').slice(0,800));console.log(name,JSON.stringify(initial),'35 host/mode combinations, controls, pause, sticky, js0, resourceGETs',reads);

  if(process.env.RENCROW_CHRONO_SCREENSHOTS==='1'){
   // The actual entry point was verified above; the same embedded document is
   // rendered separately here at native width to capture the entire design.
   await page.goto(url+'/viewer/assets/pages/resource-monitor.html',{waitUntil:'domcontentloaded'});
   await page.locator('#bus .node').first().waitFor();await page.waitForTimeout(700);
   for(const id of [201,205,207]){
    await page.locator('#servers button').nth(id-201).click();await page.waitForTimeout(250);
    if(id===205){await page.locator('#device-info summary').click();await page.waitForTimeout(100)}
    if(id===207&&await page.locator('#device-info').getAttribute('open')===null){await page.locator('#device-info summary').click()}
    await page.screenshot({path:path.join(out,'RenCrow_Chrono_'+name+'_'+id+'_観測記録.png'),fullPage:true,timeout:12000});
   }
   if(process.env.RENCROW_CHRONO_REFERENCE){await page.goto(url+'/reference',{waitUntil:'domcontentloaded'});await page.waitForTimeout(300);await page.screenshot({path:path.join(out,'RenCrow_Chrono_'+name+'_承認モック比較.png'),fullPage:true,timeout:12000});}
  }
  if(process.env.RENCROW_CHRONO_SYNTHETIC==='1'&&name==='PC'){
   await page.goto(url+'/viewer/assets/pages/resource-monitor.html',{waitUntil:'domcontentloaded'});await page.locator('#bus .node').first().waitFor();await page.waitForTimeout(400);await page.locator('#servers button').nth(4).click();await page.locator('#hold').click();await page.waitForTimeout(300);await page.evaluate(()=>{document.getElementById('capture-status').textContent='合成試験 / 実測ではない';document.querySelector('#title small').textContent='合成入力 7/7 / 実機計測ではない'});await page.screenshot({path:path.join(out,'RenCrow_Chrono_合成グラフ試験専用.png'),fullPage:true,timeout:8000});
  }
  await context.close();
 }
 }finally{await browser.close()}
})().catch(e=>{console.error(e.stack);process.exit(1)});
