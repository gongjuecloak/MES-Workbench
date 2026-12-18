import test from 'node:test'
import assert from 'node:assert/strict'
import {verify,compare,localTime,reason,sheets,byBarcode,filterGroups,issueSheet,finding} from '../internal/gluecompare/web/audit.mjs'
const day='2026-12-17'
const row={sn:'0001',dir:'OUT',qty:1,model:'A',time:'2026-12-17 08:00:00',status:0}
const pack=(rows,model='A',qty=1)=>({day,summary:[{model,IN:0,OUT:qty}],rows,total:{IN:0,OUT:qty}})
const check=(rows,qty=1)=>verify(pack(rows,'A',qty),'new',day)
test('business day, legacy timestamps, explicit vs missing totals',()=>{
 assert.equal(localTime('12/17/2026 12:04:22 AM'),'2026-12-17 00:04:22')
 assert.equal(localTime('12/17/2026 12:04:22 PM'),'2026-12-17 12:04:22')
 assert.equal(check([row]).rows[0].sn,'0001')
 assert.equal(check([{...row,time:'2026-12-18 07:59:59'}]).total.OUT,1)
 for(const time of ['2026-12-18 08:00:00','2026-12-17 07:59:59'])assert.throws(()=>check([{...row,time}]))
 assert.equal(verify(pack([{...row,time:'12/14/2026 4:05:06 PM'}]),'old',day).total.OUT,1)
 assert.throws(()=>check([]))
 assert.throws(()=>verify({...pack([row]),summary:[]},'old',day))
 assert.throws(()=>verify({...pack([row]),complete:false},'new',day))
 assert.equal(check([],0).total.OUT,0)
})
test('no silent cancellation and no double counting from pagination',()=>{
 const old=verify(pack([row]),'old',day)
 const alias=verify(pack([{...row,model:'B'}],'B'),'new',day)
 const match=compare(day,old,alias)
 assert.equal(match.differentModel.length,1)
 assert.equal(match.rawDiff.length,2)
 assert.equal(match.barcodeDiff.length,0)
 const diff=compare(day,old,check([{...row,sn:'0002'}]))
 assert.equal(diff.rawDiff.length,0)
 assert.equal(diff.unmatched.length,2)
 assert.equal(diff.barcodeDiff.length,1)
 const actual=compare(day,old,check([{...row,id:1},{...row,id:1},{...row,id:2}],2))
 assert.equal(actual.totals.OUT.onlyNew,1)
 assert.equal(actual.unmatched[0].repeated,true)
 assert.deepEqual(sheets(actual,new Map()).map(s=>s.title),['收拨合计','差异条码','型号汇总','单边明细','同码异名','全部配对','旧系统流水'])
 assert.throws(()=>check([{...row,id:1},{...row,id:1,sn:'0002'}]))
})
test('repair and date evidence must support conclusions',()=>{
 const item={kind:'onlyNew',dir:'OUT',new:{day,to:'补磨'}}
 const h={moves:[['補磨','膠合','N','12/17/2026 1:10:00 PM','']],checks:[]}
 assert.doesNotMatch(reason(item,h),/返修退回/)
 h.checks.push(['補磨','返修'])
 assert.match(reason(item,h),/返修退回/)
 assert.match(reason({...item,repeated:true},h),/轮次/)
})

test('缺失规则时保留系统匹配依据和冲突说明，数量仅计一次',()=>{
 const day='2026-12-17'
 const rows=[
  {sn:'0000123',io:0,id:'1',r:'2026-12-17 08:00:00',qty:1,model:'FK-A',rule_note:'按系统流水号段匹配，已核对物料'},
  {sn:'0000124',io:1,id:'2',tr:'2026-12-18 07:59:59',qty:1,model:null,rule_note:'条码号段与物料等级或型号不一致，待核实'}
 ]
 const source={day,rows,total:{IN:1,OUT:1},summary:[{model:'FK-A',IN:1,OUT:0},{model:'编码规则未维护',IN:0,OUT:1}]}
 const data=verify(source,'new',day)
 const result=compare(day,{rows:[]},data)
 const items=sheets(result,new Map()).find(s=>s.title==='单边明细').rows.slice(1)
 assert.equal(items.length,2)
 for(const r of rows)assert.ok(items.find(x=>x[0]===r.sn)[14].includes(r.rule_note))
 assert.equal(result.totals.OUT.onlyNew,1)
 assert.equal(result.totals.IN.onlyNew,1)
})
test('不同工段即使日期和条码相同也不能配对，空日报同样校验工段',()=>{
 const data={day,rows:[],summary:[],total:{IN:0,OUT:0}}
 const a=verify({...data,stage:'裁切'},'old',day,'裁切')
 const b=verify({...data,stage:'成型'},'new',day,'成型')
 assert.throws(()=>compare(day,a,b,'裁切'),/工段/)
 assert.throws(()=>verify({...data,rows:[{...row,stage:'胶合'}]},'old',day,'预型'),/工段/)
 for(const stage of ['裁切','预型','成型','胶合','补磨','涂装']){
   const item={...row,dir:'IN',stage,day,time:'2026-12-17 10:00:00',qty:1,model:'A'}
   const x={...data,stage,rows:[item],summary:[{model:'A',IN:1,OUT:0}],total:{IN:1,OUT:0}}
   const result=compare(day,verify(x,'old',day,stage),verify(x,'new',day,stage),stage)
   assert.equal(result.totals.IN.same,1)
   assert.equal(sheets(result,new Map())[0].rows[1][1],stage)
 }
})
test('预型跨日说明使用旧流水实际来源，不串用胶合路线',()=>{
 const r={kind:'onlyNew',dir:'IN',new:{day,stage:'预型'}}
 const h={moves:[['裁切','預型','Y','2026-12-16 14:00:00','2026-12-17 09:00:00']]}
 assert.match(reason(r,h),/裁切转出.*预型接收/)
 assert.doesNotMatch(reason({...r,new:{day,stage:'涂装'}},h),/跨日/)
})
test('净差为零仍定位两条不同条码，保留前导零和收拨方向',()=>{
 const report=compare(day,{rows:[row,{...row,sn:'0015',dir:'IN'}]},{rows:[{...row,sn:'0015'},{...row,sn:'0015',dir:'IN'}]})
 assert.equal(report.totals.OUT.delta,0)
 const groups=byBarcode(report)
 assert.equal(groups.length,3)
 assert.deepEqual(filterGroups(groups,'OUT','onlyNew').map(g=>g.sn),['0015'])
 assert.deepEqual(filterGroups(groups,'OUT','onlyOld').map(g=>g.sn),['0001'])
 const sheet=issueSheet(report,new Map())
 assert.equal(sheet.rows.length,3)
 assert.equal(sheet.rows[1].length,sheet.rows[0].length)
})
test('拆分配对只累计分配件数，同时保留数量与型号差异',()=>{
 const report=compare(day,{rows:[{...row,qty:4,wo:'PO_88'}]},{rows:[row,{...row,model:'B'}]})
 const g=byBarcode(report)[0]
 assert.deepEqual([g.a,g.b,g.delta,g.old.length,g.new.length],[4,2,-2,1,2])
 assert.deepEqual(g.flags,['qty','model'])
 assert.equal(filterGroups([g],'OUT','model','po_88').length,1)
 assert.match(finding(g,new Map()),/旧 MES 多 2/)
 assert.equal(issueSheet(report,new Map()).rows.length,2)
})
