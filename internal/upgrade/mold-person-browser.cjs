const {chromium}=require('playwright')
const assert=require('node:assert/strict')
const path=require('node:path')
;(async()=>{
 const b=await chromium.launch({channel:'msedge',headless:true})
 try{
 const p=await b.newPage();p.setDefaultTimeout(4500)
 const errors=[],calls=[]
 p.on('pageerror',err=>errors.push(err.message))
 const people=[1,2].map(n=>({empId:n,empCode:'E'+n,empName:'Emp'+n,pieceCode:'QC',pieceId:9,pieceName:'Quality'}))
 await p.route('**/*',async route=>{
 const req=route.request(),url=new URL(req.url()).pathname
 const page={'/mold-link/':'upgrade/web/mold.html','/report/':'reporting/web/index.html','/ipqc/':'ipqc/web/index.html'}[url]
 if(page)return route.fulfill({path:path.join(__dirname,'..',page)})
 if(/^\/assets\/(theme.css|tokens.css|localization.js|loading.js|translations.json)$/.test(url))return route.fulfill({path:path.join(__dirname,'../../web',path.basename(url))})
 const send=json=>route.fulfill({json})
 if(url.endsWith('/molds'))return send({items:[{ID:1,Code:'F1',Name:'Tool'},{ID:2,Code:'F2',Name:'Tool2'}]})
 if(url.endsWith('/bindings')){
 if(new URL(req.url()).searchParams.get('id')==='2'){await new Promise(r=>setTimeout(r,700));return send([])}
 return send([{Code:calls.length?'AFTER':'BEFORE',Status:'1',Cavity:'1'}])
 }
 if(url.endsWith('/link')){calls.push(req.postDataJSON());return send({Status:calls.length===1?'success':'exists'})}
 if(url.endsWith('/processes'))return send([{id:1,processName:'station',workstationCode:'W01'}])
 if(url.endsWith('/operator'))return send({employeeId:2,employeeCode:'E2'})
 if(url.endsWith('/responsibilities'))return send(people)
 if(url.endsWith('/responsibility'))return send([...people,{empCode:'E3',empId:3}])
 if(url.endsWith('/remove-person'))return send(people.slice(1))
 return route.fulfill({status:404,body:''})
 })
 const base='http://127.0.0.1:12345/'
 await p.goto(base+'mold-link/')
 await p.fill('#mold','Tool')
 await p.locator('#options [role=option]').last().click()
 await p.fill('#mold','F1')
 assert(await p.isHidden('#bound'))
 await p.waitForSelector('#moldOption0')
 assert.equal(await p.locator('#options [role=option]').count(),2)
 await p.press('#mold','ArrowDown');await p.press('#mold','Enter')
 await p.waitForSelector('#boundRows tr')
 await p.waitForTimeout(750)
 assert.match(await p.innerText('#boundRows'),/BEFORE/)
 await p.fill('#codes','A A，B');await p.click('#link')
 await p.waitForFunction(()=>document.querySelector('#done').textContent==='2 / 2')
 await p.waitForFunction(()=>document.querySelector('#boundRows').innerText.includes('AFTER'))
 assert.deepEqual(calls.map(x=>x.Code),['A','B'])
 assert.deepEqual(await p.evaluate(()=>window.workbenchSuccessCodes()),['A'])
 await p.goto(base+'ipqc/');await p.selectOption('#process','1')
 await p.waitForFunction(()=>document.querySelector('#personCode').value==='E2')
 await p.fill('#personCode','E1');await p.click('#setPerson')
 assert.equal(await p.evaluate(()=>preflightBody({barcode:'TEST'}).empId),1)
 await p.goto(base+'report/');await p.selectOption('#process','1')
 await p.waitForFunction(()=>document.querySelector('#responsibilityCode').value==='E2')
 await p.fill('#responsibilityCode','E3')
 assert(await p.isDisabled('#enqueue'))
 await p.click('#registerResponsibility');await p.waitForSelector('#responsibilityList span:nth-child(3)')
 p.on('dialog',d=>d.accept());await p.locator('#responsibilityList button').first().click()
 await p.waitForFunction(()=>document.querySelectorAll('#responsibilityList button').length===1)
 await p.evaluate(()=>{busy=true;updateReady()})
 assert(await p.isDisabled('#registerResponsibility'))
 assert.deepEqual(errors,[])
 console.log('Mold and personnel UI passed')
 }finally{await b.close()}
})().catch(err=>{console.error(err);process.exitCode=1})