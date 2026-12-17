const {chromium}=require('playwright'),assert=require('node:assert/strict')
;(async()=>{
const b=await chromium.launch({channel:'msedge'})
try{
 const p=await b.newPage(),requests=[],errors=[]
 p.setDefaultTimeout(3000)
 p.on('pageerror',e=>errors.push(e.message))
 p.on('dialog',d=>d.accept())
 await p.route('**/*',route=>{
 const path=new URL(route.request().url()).pathname

 if(path.endsWith('/fast25')){
 const body=route.request().postDataJSON()
 requests.push(body)
 const data=body.barcodes.split('\n').map(barcode=>({barcode,message:'反馈内容'.repeat(40),evidence:'PROC-'.repeat(42),completed:true,nextProcess:'IPQC',canMeasure:!body.probe,status:body.probe?'ScanAccepted':'readOnly'}))
 if(!body.probe)data.unshift({total:data.length,probePolicy:{allowed:true,employee:'EMP0001'}})
 return route.fulfill({body:[...data,{done:true,batch:'batch-test'}].map(x=>JSON.stringify(x)).join('\n')+'\n'})
 }
 if(path.endsWith('/status.html')||path.endsWith('/i18n.js'))return route.fulfill({path:'internal/ncr/web/'+path.split('/').pop()})
 return route.fulfill({body:''})
 })
 await p.goto('http://127.0.0.1:8901/ncr/status.html')
 await p.fill('#barcodes','DEMO01\nDEMO02\nDEMO01')
 await p.click('#submit')
 await p.locator('#rows input').first().waitFor()
 await p.locator('#rows tr:first-child td:nth-child(6)').click()
 assert.ok((await p.locator('#fast-detail').textContent()).includes('反馈内容'.repeat(40)))
 await p.locator('#rows input').nth(1).check()
 await p.click('#measure')
 await p.waitForFunction(()=>document.querySelectorAll('#rows input').length===2&&document.querySelector('#barcodes').value.includes('DEMO01')&&!document.querySelector('#submit').disabled)
 assert.deepEqual(requests,[{barcodes:'DEMO01\nDEMO02',probe:false,parallelism:6},{barcodes:'DEMO02',probe:true,parallelism:6,batch:'batch-test'}])
 assert.deepEqual(errors,[])
 console.log('query and selected probe passed')
}finally{await b.close()}
})()
