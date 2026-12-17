const assert=require('node:assert/strict')
const js=require('../tools/bundle.cjs')
const view=innerText=>({innerText,getClientRects(){return [{}]}})
let fired=false
const field={focus(){},blur(){},isConnected:true,dispatchEvent(e){if(e.type==='keydown')fired=true}}
const header={...view('物料编码'),getAttribute:()=>'',querySelector:()=>field,textContent:'物料编码'}
const table={...view('模具编码 物料编码 关系状态 暂无数据'),querySelectorAll:k=>k==='th[colid]'?[header]:[]}
let now=0
const mock={body:view('暂无数据 共 0 条记录'),querySelectorAll(k){
 if(k==='.vxe-table--main-wrapper')return [table]
 if(k.startsWith('.vxe-table.is--loading'))return fired&&now<300?[view('loading')]:[]
 throw Error(k)
}}
const lookup=new Function('document','getComputedStyle','KeyboardEvent','performance','setTimeout','Date',
 js+'\nreturn lookup')(mock,()=>({visibility:'visible'}),Event,{now:()=>now},(f,n)=>{now+=n;f()},{now:()=>now})
async function main(){
 await assert.rejects(lookup('PART001',''),/\[无模具关系\]/)
 assert(now<13000)
 await assert.rejects(lookup('PART002',''),/未读到表格数据行/)
 console.log('PASS: freshly loaded empty relations and stale zero rows')
}
main().catch(e=>{console.error(e);process.exitCode=1})
