const {chromium}=require('playwright')
const assert=require('node:assert/strict')
const path=require('node:path')
;(async()=>{
 const b=await chromium.launch({channel:'msedge',headless:true})
 try{
 const p=await b.newPage()
 p.setDefaultTimeout(4000)
 const errors=[],calls=[]
 p.on('pageerror',err=>errors.push(err.message))
 const m={ID:1,Name:'X580 450',Height:'451',Frame:'M',Code:'CH',Model:'X580'}
 await p.route('**/*',route=>{
 const req=route.request(),url=new URL(req.url()).pathname
 if(url==='/material-trace/')return route.fulfill({path:path.join(__dirname,'web/trace.html')})
 if(/^\/assets\/(theme.css|tokens.css|localization.js|loading.js|translations.json)$/.test(url))return route.fulfill({path:path.join(__dirname,'../../web',path.basename(url))})
 if(url.endsWith('/find'))return route.fulfill({json:[m,{...m,ID:2,Name:'X580 500',Frame:'L',Height:'500'}]})
 if(url.endsWith('/trace')){
 calls.push(req.postDataJSON())
 return route.fulfill({json:{Current:m,Branches:[{Code:'A',Orders:[{status:'RL',workOrderNo:'A1'},{status:'CF',workOrderNo:'A2'}]},{Code:'B',Orders:[]}]}})
 }
 return route.fulfill({status:404,body:''})
 })
 await p.goto('http://workbench.test/material-trace/')
 await p.fill('#keyword','X580')
 await p.click('#search button')
 await p.waitForSelector('#candidates button')
 for(const h of ['451','450','M']){
 await p.fill('#height',h)
 assert.equal(await p.locator('#candidates tr').count(),1)
 }
 assert.equal(calls.length,0)
 await p.click('#candidates button')
 await p.waitForSelector('#parents tr')
 assert.deepEqual(calls,[{MaterialID:1}])
 assert.deepEqual(await p.locator('#parents td:nth-child(6)').allTextContents(),['是','否','—'])
 await p.fill('#barcode','TEST')
 await p.press('#barcode','Enter')
 await p.waitForSelector('#parents tr')
 assert.deepEqual(calls[1],{Barcode:'TEST'})
 await p.evaluate(()=>localStorage.setItem('smom-helper-language','vi'))
 await p.reload()
 await p.waitForFunction(()=>document.querySelector('#scan button').textContent.includes('Tra cứu'))
 assert.deepEqual(errors,[])
 console.log('Material trace UI passed')
 }finally{await b.close()}
})().catch(err=>{console.error(err);process.exitCode=1})