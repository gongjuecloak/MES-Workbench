const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const vm=require('node:vm');
const read=f=>fs.readFileSync(__dirname+'/../internal/ncr/web/'+f,'utf8');
const src=read('i18n.js')+'\n'+read('status.html').match(/<script>([\s\S]*?)<\/script>/)[1];
function setup(language,scan=false) {
  function element(){return {dataset:{},children:[],append(x){this.children.push(x)},replaceChildren(){this.children=[]},
    setAttribute(){},addEventListener(key,fn){this[key]=fn},querySelector(){return element()}}}
  const els={},requests=[],window={addEventListener(){}};
  const document={documentElement:{},getElementById:id=>els[id]??=element(),createElement:element,querySelectorAll:()=>[]};
  const fetch=async (url,options)=>{
    requests.push(url);
    assert.equal(url,'api/query/fast25');
    const req=JSON.parse(options.body);
    assert.equal(req.probe,scan);
    assert.equal(req.barcodes,'DEMO01\nDEMO02');
    assert.deepEqual(Object.keys(req).sort(),['barcodes','probe']);
    return new Response([{total:2},{barcode:'DEMO01',completed:true,status:scan?'ScanAccepted':'readOnly',evidence:'PROC-227'},
      {barcode:'DEMO02',completed:true,status:scan?'Rejected':'readOnly',message:'SN已满【82361】'},{done:true}].map(x=>JSON.stringify(x)+'\n').join(''));
  };
  const ctx={window,document,fetch,AbortController,TextDecoderStream,localStorage:{getItem:()=>language},ResizeObserver:class{observe(){}},confirm:()=>true};
  vm.runInNewContext(src,ctx);
  els.barcodes.value='demo01，DEMO01; demo02';
  els.probe.checked=scan;
  return {els,requests,ctx,run:()=>els.query.submit({preventDefault(){}})};
}
for(const lang of ['zh-CN','zh-TW','vi'])test('Fast19 default and probe '+lang,async()=>{
  for(const probe of [false,true]){
    const {els,ctx,run}=setup(lang,probe);
    await run();
    assert.equal(els.rows.children.length,2,els.notice.textContent);
    assert.equal(els.rows.children[1].children[5].textContent,'SN已满【82361】');
    assert.equal(els.rows.children[0].children[6].textContent,'PROC-227');
    assert.equal(els.probe.checked,false);
    assert.deepEqual(Array.from(ctx.window.workbenchSuccessCodes()),probe?['DEMO01']:['DEMO01','DEMO02']);
    if(lang==='vi') assert.equal(els.rows.children[0].children[2].textContent,'Đã hoàn thành');
  }
});
test('query uses only the existing session and no popup',async()=>{
 const {ctx,requests,run}=setup('zh-CN',true);
 ctx.confirm=()=>{throw Error('unexpected popup')};
 await run();
 assert.deepEqual(requests,['api/query/fast25']);
});
test('Fast19 preserves received rows on stop',async()=>{
 const {ctx,els,run}=setup('zh-CN');
 ctx.fetch=async(_,opts)=>new Response(new ReadableStream({start(s){
   s.enqueue(new TextEncoder().encode('{"barcode":"DEMO01","status":"readOnly"}\n'));
   opts.signal.addEventListener('abort',()=>s.error(opts.signal.reason));
 }}));
 const pending=run();
 await new Promise(resolve=>setImmediate(resolve));
 els.stop.onclick();
 await pending;
 assert.equal(els.rows.children.length,1);
 assert.equal(els.submit.disabled,false);
 assert.equal(els.notice.textContent,'已停止');
});
