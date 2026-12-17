const check=require('node:assert/strict')
const js=require('../tools/bundle.cjs')
const {nextEvidence,firstRouteNodes,released,pickNext}=new Function(js+'\nreturn {nextEvidence,firstRouteNodes,released,pickNext}')()
function run(p={},done='是',nodes=['1\n裁切報工\n已完成']){
 const r=['裁切报工',done,'后续工序待确认','记录']
 const m=nextEvidence(r,nodes,{route:'PROC-X',status:'完工',next:'后续工序待确认',...p})
 return {r,m}
}
check.equal(run().m.action,'ascend')
check(!run({},'否').m.action)
check(!run({},'是',['1\n裁切報工\n已完成','2\n其他\n待执行']).m.action)
check.equal(pickNext('A','X','B','后续工序待确认'),'B')
check.equal(run({transfer:'膠合接收 / 胶合区'}).r[2],'胶合接收')
check.equal(run({transfer:'膠合接收 / 胶合区'}).m.station,'胶合区')
check.equal(run({repairNext:'返修打磨',transfer:'胶合接收'}).r[2],'返修打磨')
check.equal(run({repair:'PROC-R'}).m.action,'repair')
check(!run({route:'PROC-R / 返工路线'}).m.action)
check(released('待生产','已下达',''))
check(!released('待生产','未下达',''))
check(!released('已完工','已下达',''))
check(!released('已完成','已下达',''))
check(!released('生产中','已下达','已结案'))
check.deepEqual(firstRouteNodes({x:1,y:1,r:5},[[16,1,60,0],[6,1,15,1]],
 [{x:60,y:0,w:2,h:2,label:'第二'},{x:15,y:0,w:2,h:2,label:'首道'}]),['首道'])
check.throws(()=>firstRouteNodes({x:1,y:1,r:5},[],[]))
console.log('PASS: receipt, repair, end of route, release state and first-edge matching')
