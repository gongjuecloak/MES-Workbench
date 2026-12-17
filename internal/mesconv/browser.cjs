const {chromium}=require('playwright')
const assert=require('node:assert/strict')
;(async()=>{
 const b=await chromium.launch({channel:'msedge',headless:true})
 try{
 const p=await b.newPage({viewport:{width:1250,height:840}})
 const errors=[]
 p.setDefaultTimeout(4000)
 p.on('pageerror',err=>{errors.push(err.message);console.error(err.stack)})
 p.on('response',r=>{if(r.status()>=400)errors.push(r.status()+' '+r.url())})
 await p.addInitScript(()=>localStorage.setItem('smom-helper-language','vi'))
 await p.goto(process.argv[2]+'/mesconv/')
 await p.waitForSelector('#cfgNavBtn:enabled')
 assert.equal(await p.inputValue('#langSel'),'vi')
 for(const name of ['Materials','Orders','Bom']){
 await p.click('#mod'+name)
 await p.waitForSelector('#view'+name)
 await p.click('#backHomeBtn')
 }
 await p.click('#cfgNavBtn')
 for(const name of ['Mat','Ord','Bom','Sys']){
 await p.click('#cfgTab'+name)
 await p.waitForSelector('#cfgPane'+name)
 }
 for(const lang of ['en','zht','zh','vi'])await p.selectOption('#langSel',lang)
 await p.waitForLoadState('networkidle')
 assert.deepEqual(errors,[])
 }finally{await b.close()}
})().catch(err=>{console.error(err);process.exitCode=1})
