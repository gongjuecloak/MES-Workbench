// Run with Node, Playwright and Edge. All requests are intercepted locally.
const {chromium}=require('playwright')
const assert=require('node:assert/strict')
const path=require('node:path')
;(async()=>{
  const browser=await chromium.launch({channel:'msedge',headless:true})
  try {
    const p=await browser.newPage()
    p.setDefaultTimeout(4500)
    const errors=[],submitted=[]
    p.on('pageerror',err=>errors.push(err.message))
    let pendingSelections=1
    await p.route('**/*',route=>{
      const req=route.request(),url=new URL(req.url()).pathname
      if(url==='/upgrade/')return route.fulfill({path:path.join(__dirname,'web/index.html')})
      if(/^\/assets\/(theme.css|tokens.css|localization.js|loading.js|translations.json)$/.test(url))
        return route.fulfill({path:path.join(__dirname,'../../web',path.basename(url))})
      if(url==='/upgrade/api/lines')return route.fulfill({json:[{id:1,name:'Line'}]})
      if(url==='/upgrade/api/preview')return route.fulfill({json:{
        id:'mock',total:5,eligible:5,pendingSelections,rows:[],
        groups:[2,3].map(n=>({bomId:n*10,materialCode:'M'+n,barcodeCount:n,planQty:n}))
      }})
      if(url==='/upgrade/api/apply'){
        submitted.push(req.postDataJSON().planQty)
        return route.fulfill({json:{status:'已完成',completed:2,total:2,results:[]}})
      }
      return route.fulfill({status:404,body:''})
    })
    await p.goto('http://workbench.test/upgrade/')
    await p.click('#preview')
    await p.waitForSelector('.plan-qty')
    assert(await p.isHidden('#qtyTools'))
    assert(await p.isDisabled('#apply'))
    pendingSelections=0
    await p.click('#preview')
    await p.waitForSelector('#batchQty')
    assert.equal(await p.textContent('#qtyTotal'),'5')
    for(const n of ['0','1.5','1000001']){
      await p.fill('#batchQty',n)
      await p.click('#setQty')
      assert(await p.isDisabled('#apply'))
      assert.equal(await p.textContent('#qtyTotal'),'5')
    }
    await p.fill('#batchQty','1000000')
    await p.press('#batchQty','Enter')
    assert.equal(await p.textContent('#qtyTotal'),'2000000')
    await p.click('#resetQty')
    assert.deepEqual(await p.locator('.plan-qty').evaluateAll(xs=>xs.map(x=>x.value)),['2','3'])
    await p.fill('#batchQty','25')
    await p.click('#setQty')
    await p.locator('.plan-qty').last().fill('17')
    assert.equal(await p.textContent('#qtyTotal'),'42')
    assert.equal(submitted.length,0)
    await p.click('#apply')
    await p.waitForSelector('#job')
    assert.deepEqual(submitted,[{'20':25,'30':17}])
    assert(await p.isDisabled('#apply'))
    await p.evaluate(()=>localStorage.setItem('smom-helper-language','vi'))
    await p.reload()
    await p.click('#preview')
    await p.waitForSelector('#setQty')
    await p.waitForFunction(()=>document.querySelector('#setQty').textContent.includes('Áp dụng'))
    assert.deepEqual(errors,[])
    console.log('Batch quantities and submission verified')
  }finally{await browser.close()}
})().catch(err=>{console.error(err);process.exitCode=1})
