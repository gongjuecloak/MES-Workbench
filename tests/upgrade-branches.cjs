const {chromium}=require('playwright'),assert=require('node:assert/strict')
;(async()=>{
 const b=await chromium.launch({channel:'msedge'})
 try{
 const p=await b.newPage()
 p.setDefaultTimeout(2500)
 await p.route('**/*',r=>r.request().url().endsWith('/upgrade/')?r.fulfill({path:'internal/upgrade/web/index.html'}):r.fulfill({json:[]}))
 await p.goto('http://127.0.0.1:8901/upgrade/')
 const actual=await p.evaluate(async()=>{
 const calls=[]
 post=async(path,cfg)=>{
 const sel=cfg.parentBomSelections||{}
 calls.push(sel)
 const rows=['A','A','B','A'].map((materialCode,i)=>({barcode:'P'+i,materialCode,parentOptions:(i===3?[2,3]:[1,2]).map(bomId=>({bomId})),parentBomId:sel['P'+i]}))
 return {rows,groups:[],total:4,pendingSelections:rows.filter(x=>!x.parentBomId).length,id:'test'}
 }
 await loadPreview({})
 const inputs=()=>[...document.querySelectorAll('.branch-select')]
 async function choose(i,value){const target=inputs()[i];target.value=value;await $('rows').onchange({target})}
 await choose(0,1)
 const filled=inputs().map(x=>x.value)
 await choose(1,2);await choose(2,1);await choose(3,3)
 await choose(0,2)
 $('fillPeers').checked=false
 await loadPreview({})
 await choose(0,1)
 return {filled,calls,individual:inputs().map(x=>x.value)}
 })
 assert.deepEqual(actual.filled,['1','1','',''])
 assert.deepEqual(actual.calls[1],{P0:1,P1:2,P2:1,P3:3})
 assert.deepEqual(actual.calls[2],{P0:2,P1:2,P2:1,P3:3})
 assert.deepEqual(actual.individual,['1','','',''])
 console.log('branch selection passed')
 }finally{await b.close()}
})()
