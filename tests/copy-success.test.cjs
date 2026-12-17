// node --test tests/copy-success.test.cjs
const {test}=require('node:test');
const assert=require('node:assert/strict');
const vm=require('node:vm');
const fs=require('node:fs');
const read=file=>fs.readFileSync(file,'utf8');
const html=name=>read('internal/'+(name==='status'?'ncr/web/status':name+'/web/index')+'.html');
function provider(name,scope){
  const src=name==='cleaner'?read('internal/cleaner/httpapi/static/app.js'):html(name);
  const text=src.match(/window\.workbenchSuccessCodes=(?:[^\n]*\{\r?\n[\s\S]*?\n\};|[^\n]+)/)[0];
  const window={};
  vm.runInNewContext(text,{window,...scope});
  return module=>Array.from(window.workbenchSuccessCodes(module));
}
test('all pages parse and expose success results',()=>{
  for(const name of ['reporting','transfer','ipqc','legacytransfer','status','customerlabel','ncr','flowcompare','route','upgrade','wipentry']){
    const page=html(name);
    for(const [,script] of page.matchAll(/<script>([\s\S]*?)<\/script>/g))new vm.Script(script,{filename:name});
    assert.match(page,/window\.workbenchSuccessCodes=/);
  }
  new vm.Script(read('internal/cleaner/httpapi/static/app.js'));
});
test('copy plain unique codes and leave clipboard unchanged on empty result',async()=>{
  let value='before';
  const api=vm.runInNewContext(read('web/result-export.js')+';workbenchResultExport',
    {navigator:{clipboard:{writeText:s=>{value=s}}}});
  assert.equal(await api.copySuccess({workbenchSuccessCodes:()=>[]}),0);
  assert.equal(value,'before');
  assert.equal(await api.copySuccess({workbenchSuccessCodes:()=>[' A ','A','',null,'002']}),2);
  assert.equal(value,'A\n002');
});
test('exclude pending, partial, simulated and failed rows',()=>{
  const rows=['success','partial','unknown','failed','waiting','ready','failed_submit'].map(status=>({status,barcode:status,serialNo:status,bucket:'ok'}));
  assert.deepEqual(provider('ipqc',{jobs:rows})(),['success']);
  assert.deepEqual(provider('legacytransfer',{resultState:new Map(rows.map(x=>[x.barcode,x]))})(),['success']);
  assert.deepEqual(provider('customerlabel',{rows})(),['success']);
  assert.deepEqual(provider('cleaner',{filteredMoldingBatchItems:()=>rows})('molding'),['success']);
  assert.deepEqual(provider('status',{lastData:[{barcode:'A',status:'readOnly'},{barcode:'B',error:'failed'},{barcode:'C',probed:true,status:'Rejected'},{barcode:'D',probed:true,status:'ScanAccepted'}]})(),['A','D']);
  assert.deepEqual(provider('ncr',{lastResult:{items:[{barcode:'A'}]}})(),['A']);
});
test('batch selection includes successes beyond displayed rows',()=>{
  for(const name of ['reporting','transfer']){
    const batchMeta={1:{},2:{}},picker={value:'last'};
    const finish=html(name).split('function finish(job,data){')[1].split('rows.unshift')[0];
    const record=vm.runInNewContext('(job,data)=>{'+finish+'}',{batchMeta});
    for(let i=0;i<701;i++)record({batch:1,barcode:String(i)},{status:'success'});
    record({batch:2,barcode:'bad'},{status:'partial'});
    record({batch:2,barcode:'good'},{status:'success'});
    const codes=provider(name,{batchMeta,curBatch:2,$:()=>picker});
    assert.deepEqual(codes(),['good']);
    picker.value='1';
    assert.equal(codes().length,701);
    picker.value='all';
    assert.equal(codes().length,702);
  }
});
test('incomplete import failure details cannot identify successes',()=>{
  const fn=vm.runInNewContext('('+html('wipentry').match(/function confirmedImports[\s\S]+?\n\}/)[0]+')');
  assert.deepEqual(fn(['A','B'],{success:1,failed:1,failures:[{barcode:'B'}]}),['A']);
  assert.equal(fn(['A','B'],{success:1,failed:1,failures:[{}]}).length,0);
});
