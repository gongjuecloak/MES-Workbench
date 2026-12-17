const test=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const vm=require('node:vm');
const page=fs.readFileSync('internal/transfer/web/index.html','utf8');

test('reuse a confirmed direction only for matching source, station and operator',async()=>{
  const job={barcode:'A1',type:'TRANSFER_IN',subject:{kind:'EMPLOYEE',id:1},process:{id:269},created:new Date()};
  const options=[{taskId:10,materialCode:'X',materialName:'Frame'},{taskId:20,materialCode:'Y'}];
  const data={status:'needs_selection',sourceMaterialCode:'A',options};
  const elements={},calls=[],done=[];
  const $=id=>elements[id]??={addEventListener(){},classList:{add(){},remove(){},toggle(){}}};
  const ctx=vm.createContext({$,document:{querySelectorAll:()=>[]},setNotice(){},updateCounters(){},updateReady(){},esc:String,
    post:async(_,body)=>{calls.push(body);return body.selectedTaskId?{status:'success'}:data},
    busy:false,pending:null,queue:[job],finish:j=>done.push(j.barcode)});
  vm.runInContext(page.slice(page.indexOf('function payload('),page.indexOf('window.workbenchSuccessCodes')),ctx);
  await ctx.processQueue();
  assert.match(elements.choiceList.innerHTML,/Frame/);
  assert.match(elements.choiceList.innerHTML,/X/);
  assert.equal(calls.length,1);
  await ctx.resolveChoice(0);
  data.options=[options[1],{taskId:11,materialCode:'X'}];
  ctx.queue.push({...job,barcode:'A2'});
  await ctx.processQueue();
  assert.deepEqual(done,['A1','A2']);
  assert.equal(calls[3].selectedTaskId,11);
  const key=ctx.choiceKey(job,data);
  assert.notEqual(ctx.choiceKey(job,{sourceMaterialCode:'B'}),key);
  assert.notEqual(ctx.choiceKey({...job,process:{id:270}},data),key);
  assert.notEqual(ctx.choiceKey({...job,subject:{id:2}},data),key);
  assert.equal(ctx.choiceKey(job,{}),'');
  assert.equal(ctx.matchChoice(options[0],[options[1]]),null);
  assert.equal(ctx.matchChoice(options[0],[{taskId:12,materialCode:'X'},{taskId:13,materialCode:'X'}]),null);
  ctx.rememberChoice(key,options[0],'partial');
  assert.equal(vm.runInContext('upgradeChoices.size',ctx),0);
  ctx.rememberChoice(key,options[0],'success');
  ctx.resetChoices();
  assert.equal(vm.runInContext('upgradeChoices.size',ctx),0);
});
