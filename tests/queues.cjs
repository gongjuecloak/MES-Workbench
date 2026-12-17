const assert=require("node:assert/strict")
global.window={addEventListener(){}}
require("../web/queues.js")
const {split,add,match,stats}=window.workQueues
const q={name:"ipqc",state:{jobs:[],size:200}}
const list=Array.from({length:3580},(_,i)=>'P'+i)
add(q,split('ipqc',[...list,'P55'].join('，')))
assert.equal(q.state.jobs.length,18)
assert.equal(q.state.jobs.at(-1).items.length,180)
assert.equal(stats(q.state).total,3580)
const c={name:'customerLabel',state:{jobs:[],size:1}}
add(c,split(c.name,'厂内码\t客户码\nA,B\nC\tD'))
assert.deepEqual(c.state.jobs.map(b=>b.items),[['A\tB'],['C\tD']])
assert.throws(()=>add(c,split(c.name,'A,E')))
assert.throws(()=>add(c,split(c.name,'X,D')))
assert.equal(match(['A','B'],[{code:'B',status:'success'}])[0].status,'unknown')
assert.equal(match(['A','B'],[{code:'B',status:'success'}])[1].status,'success')
