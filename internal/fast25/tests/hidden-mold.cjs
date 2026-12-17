const assert=require('node:assert/strict')
const {chromium}=require('playwright')
const bundle=require('../tools/bundle.cjs')
;(async()=>{
 const browser=await chromium.launch({channel:'msedge'})
 try{
 const page=await browser.newPage()
 const url="http://127.0.0.1:8777/mes/productionReporting/molding-bind-order"
 await page.route('**/*',r=>r.fulfill({contentType:'text/html; charset=utf-8',body:"<!doctype html><meta charset=\"utf-8\"><button>成型台关联</button>\n<div role=\"dialog\">\n<div class=\"el-select\">入模成型</div>\n<div>扫描成型台</div>\n<div>责任人员 今日数量 本月数量</div>\n<div>EMP0000 0 0</div><div>关联进度</div>\n<div id=\"status\">已扫描 0 / 0 扫描模具 待扫码</div>\n<input placeholder=\"扫描模具条码，读取模穴数。\">\n<button id=\"reset\">重置【F8】</button>\n<div>确认扫码 【F9 / +】</div><div id=\"reply\"></div>\n</div>\n<script>\nconst field=document.querySelector(\"input\"),result=document.getElementById(\"reply\"),state=document.getElementById(\"status\")\nconst events=[]\nfield.onkeydown=e=>{\n if(e.key!==\"Enter\")return\n const value=field.value;events.push(value);field.value=''\n if(value===\"MOLD-1\"){\n    state.textContent=\"MOLD-1（1 穴） 当前操作：待扫产品\"\n    field.placeholder=\"请扫描第 1 穴的产品序列号。\"\n    result.textContent=\"扫码成功：MOLD-1；\"\n }else{\n    state.textContent=\"待扫成型台 待提交\"\n    result.textContent=\"扫码成功：\"+value+\"；\"\n }\n}\ndocument.getElementById(\"reset\").onclick=()=>{\n events.push(\"reset\")\n state.textContent=\"已扫描 0 / 0 扫描模具 待扫码\"\n result.textContent=\"已清空未提交扫码内容\"\n field.placeholder=\"扫描模具条码，读取模穴数。\"\n}\n</script>"}))
 await page.goto(url)
 await page.evaluate(()=>{Object.defineProperty(document,'hidden',{value:true})})
 const probe=mode=>page.evaluate('(()=>{const employee={id:"EMP0000",name:"demo"};'+mode+';'+bundle+'\nreturn request("mold","DEMO003","MOLD-1")})()')
 await assert.rejects(probe(''),/页面不可见/)
 await assert.rejects(probe('const workbenchActive=()=>false'),/页面不可见/)
 assert.deepEqual(await page.evaluate(()=>events),[])
 const value=await probe('const workbenchActive=()=>true')
 assert.equal(value[0],'是')
 assert.deepEqual(await page.evaluate(()=>events),["MOLD-1","DEMO003","reset"])
 console.log("PASS hidden mold, cancellation, one mold, one product, reset only")
 }finally{await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1})
