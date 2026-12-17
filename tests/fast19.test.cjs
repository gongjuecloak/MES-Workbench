const {test}=require('node:test')
const assert=require('node:assert/strict')
const {chromium}=require('playwright')
const path=require('node:path')
test('Fast25 query, selected probe, edits and stop',async t=>{
 const b=await chromium.launch({channel:'msedge'})
 try{
  for(const language of ['zh-CN','zh-TW','vi']){
   const page=await b.newPage()
   page.setDefaultTimeout(4500)
   const requests=[],errors=[]
   page.on('pageerror',e=>errors.push(e.message))
   await page.addInitScript(lang=>localStorage.setItem('smom-helper-language',lang),language)
   await page.route('**/*',async route=>{
    const u=new URL(route.request().url()).pathname

    if(u==='/ncr/status'||u==='/ncr/i18n.js')return route.fulfill({path:path.join(__dirname,'../internal/ncr/web',u.endsWith('status')?'status.html':'i18n.js')})
    if(u!=='/ncr/api/query/fast25')return route.fulfill({body:''})
    const req=route.request().postDataJSON()
    requests.push(req)
    if(req.barcodes==='STOP01')return
    const data=req.barcodes.split('\n').map((barcode,i)=>({barcode,completed:i!==1,process:'成型水检',
     nextProcess:'预型自检',target:i===1?'成型水检':'预型自检',source:'预计下一工序',
     canMeasure:!req.probe&&barcode!=='DEMO03',status:req.probe?'Rejected':'readOnly',
     message:req.probe?'SN已满【82361】':'',evidence:'PROC-227'}))
    if(!req.probe)data.unshift({total:data.length,probePolicy:{allowed:true,employee:'EMP0001'}})
    await route.fulfill({body:[...data,{done:true,batch:'offline-01',note:'ok'}].map(x=>JSON.stringify(x)).join('\n')+'\n'})
   })
   await page.goto('http://127.0.0.1:8901/ncr/status')
   await page.fill('#barcodes','demo01，DEMO01; demo02 DEMO03')
   await page.press('#barcodes','Enter')
   await page.waitForSelector('#rows input')
   assert.equal(requests.length,1)
   assert.equal(requests[0].probe,false)
   assert.equal(requests[0].barcodes,'DEMO01\nDEMO02\nDEMO03')
   assert.equal(await page.locator('#rows input').nth(2).isDisabled(),true)
   assert.equal(await page.locator('#rows tr').nth(1).locator('td').nth(6).textContent(),'成型水检')
   assert.deepEqual(await page.evaluate(()=>window.workbenchSuccessCodes()),[])
   await page.locator('#rows input').nth(1).check()
   await page.click('#measure')
   await page.waitForSelector('#rows tr[data-state=Rejected]')
   assert.equal(requests[1].batch,'offline-01')
   assert.equal(requests[1].barcodes,'DEMO02')
   assert.equal(requests[1].probe,true)
   assert.ok((await page.locator('#rows').textContent()).includes('82361'))
   assert.deepEqual(await page.evaluate(()=>window.workbenchSuccessCodes()),[])
   await page.fill('#barcodes','STOP01')
   assert.equal(await page.isDisabled('#measure'),true)
   await page.click('#submit')
   await page.click('#stop')
   await page.waitForFunction(()=>!document.querySelector('#submit').disabled)
   assert.equal(await page.isDisabled('#measure'),true)
   assert.deepEqual(errors,[])
   await page.close()
  }
 }finally{await b.close()}
})
