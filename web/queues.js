// Workbench queues own scheduling. Each assistant owns validation and the final business result.
window.workQueues=(()=>{
const specs={
 report:['barcodes','one'],transfer:['scanCode','one'],legacyTransfer:['barcodes','direct',5000],
 barcodeStatus:['barcodes','direct'],flowCompare:['code','one'],materialTrace:['barcode','one'],
 ipqc:['barcodes','loadBatch'],customerLabel:['pairs','preview'],ncr:['batchBarcodes','loadBatch'],
 molding:['moldingSerials','btnMoldingPreview',5000],cleaner:['woNo','manual',1],
 prefixSeq:['prefixSeqInput','prefixSeqQuery',1],upgrade:['barcodes','preview'],
 route:['material','preview',1],routeChange:['order','preview',1],wipImport:['barcodes','manual',5000],
 mesconv:['updNote','files',1]
}
const tasks=new Map(), mounts=new Map(),files=new Map()
let moldBusy=false,account='',generation=0,view,identity='',mold=null,active=null
const wait=ms=>new Promise(resolve=>setTimeout(resolve,ms))
const url=name=>'/api/task-queue'+(name==='moldLink'?'':'?module='+name)
const clock=()=>new Date().toISOString()
const element=(tag,text='')=>{const el=document.createElement(tag);el.textContent=text;return el}
const styles=`
:host{display:block;width:100%;max-width:100%;grid-column:1/-1;min-width:0;margin:10px 0;font:var(--wb-fs-base,14px)/1.5 var(--wb-sans,"Microsoft YaHei",sans-serif);text-align:left;overflow-wrap:anywhere;color:var(--wb-ink,#193e42)}
*{box-sizing:border-box}section{border:1px solid var(--wb-line,#cddfdf);border-radius:10px;padding:12px;background:var(--wb-surface,#fff)}
div{display:flex;align-items:center;gap:7px;flex-wrap:wrap;margin:5px 0}
b{margin-right:auto}button,summary{cursor:pointer}button,input,textarea{font:inherit;color:inherit;background:white;border:1px solid var(--wb-line,#b5cecd);border-radius:6px;padding:5px 9px}
button:hover{background:var(--wb-brand-soft,#e8f5f2)}button:disabled{opacity:.5;cursor:default}button.primary{background:var(--wb-brand-dark,#076c64);color:white}
textarea,progress{width:100%;accent-color:var(--wb-brand,#087568)}input[type=number]{width:90px}summary{font-weight:600;line-height:24px;color:var(--wb-brand-dark,#0b5f59)}details[open]>summary{margin-bottom:8px}progress{height:8px;display:block;margin:8px 0 12px}textarea{resize:vertical;min-height:72px;margin-top:8px}button{min-height:32px}button:focus-visible,summary:focus-visible{outline:2px solid var(--wb-brand,#0f766e);outline-offset:2px}small{color:var(--wb-muted,#536a73)}
pre{white-space:pre-wrap;overflow-wrap:anywhere;max-height:45vh;overflow:auto}dialog{border:1px solid var(--wb-line,#bdd2d2);border-radius:10px;max-width:min(750px,95vw);color:inherit}dialog::backdrop{background:#122c3866}
`
function root(anchor){
 const host=element('div');anchor.after(host)
 const shadow=host.attachShadow({mode:'open'});shadow.append(element('style',styles))
 const section=element('section');shadow.append(section);return section
}
function button(parent,text,fn,primary=false){
 const el=element('button',text);el.type='button';el.onclick=async()=>{try{await fn()}catch(e){alert(e.message)}}
 if(primary)el.className='primary';parent.append(el);return el
}
function download(name,data){
 const a=element('a');a.download=name+'.json'
 a.href=URL.createObjectURL(new Blob([JSON.stringify(data,null,2)],{type:'application/json'}));a.click()
 setTimeout(()=>URL.revokeObjectURL(a.href),2000)
}
function split(name,text){
 if(name==='customerLabel'){
 const pairs=text.trim().split(/\r?\n/).filter(x=>x.trim()).map(x=>{
 const p=x.split(x.includes('\t')?'\t':/[,，]/).map(y=>y.trim())
 if(p.length!==2||!p.every(Boolean))throw Error('每行需要完整的厂内码与客户码')
 return p.join('\t')
 })
 if(pairs[0]==='厂内码\t客户码')pairs.shift()
 return pairs
 }
 if(['upgrade','prefixSeq','cleaner','routeChange','route'].includes(name))return text.split(/\r?\n/).map(x=>x.trim()).filter(Boolean)
 if(name==='barcodeStatus')return text.toUpperCase().split(/[\s,;，；、|\\]+/).filter(x=>x&&x!=='条码'&&x!=='产品序列号')
 return text.split(/[\s,;，；]+/).filter(Boolean)
}
function add(t,items,retry=false){
 const {name,state:s}=t,seen=new Set(),left=new Set(),right=new Set()
 const fresh=[]
 if(name==='route'&&items.some(x=>!/^\d+$/.test(x)||!Number.isSafeInteger(+x)||+x<=0))throw Error('请输入有效物料 ID')
 if(name==='routeChange'&&items.some(x=>x.length>80))throw Error('工单号过长')
 if(name==='prefixSeq'&&items.some(x=>x.length>120))throw Error('前缀过长')
 for(const item of [...(retry?[]:s.jobs.flatMap(b=>b.items)),...items]){
 const key=name==='wipImport'?item.toUpperCase():item
 if(seen.has(key))continue
 if(name==='customerLabel'){
 const [a,b]=item.toUpperCase().split('\t')
 if(left.has(a)||right.has(b))throw Error('同一厂内码或客户码存在不同配对，请核对后重试')
 left.add(a);right.add(b)
 }
 seen.add(key);fresh.push(item)
 }
 const prev=retry?0:new Set(s.jobs.flatMap(b=>b.items).map(x=>name==='wipImport'?x.toUpperCase():x)).size
 if(prev===fresh.length)throw Error('没有新的有效任务')
 for(let i=prev;i<fresh.length;i+=s.size)s.jobs.push({items:fresh.slice(i,i+s.size),created:clock(),creator:account,results:[]})
}
function stats(s){
 const totals={total:0,done:0,success:0,failed:0,unknown:0,skipped:0}
 for(const b of s?.jobs||[]){
 totals.total+=b.items.length;totals.done+=b.results.length
 for(const x of b.results){
 const status=x.status||x.Status
 totals[['exists','inactive','linked'].includes(status)?'skipped':status]++
 }
 }
 return totals
}
function summary(s){
 const v=stats(s)
 return '总计 '+v.total+' · 成功 '+v.success+' · 失败 '+v.failed+' · 跳过 '+v.skipped+' · 待核对 '+v.unknown+' · 待处理 '+(v.total-v.done)
}
function paint(){
 let pending=0
 if(view&&!view.hidden)view.replaceChildren()
 for(const name of [...Object.keys(specs),'moldLink']){
 const t=tasks.get(name),s=name==='moldLink'?mold:t?.state
 if(!s?.jobs?.length)continue
 pending+=s.jobs.filter(b=>b.results.length<b.items.length).length
 if(!view||view.hidden)continue
 const n=stats(s)
 const row=element('section');row.className='task-summary'
 row.append(element('h3',modules[name].title+' · '+(t?.message||(n.total===n.done?'处理结束':'等待继续'))),element('p',summary(s)))
 const progress=element('progress');progress.max=n.total||1;progress.value=n.done;progress.style.width='100%';row.append(progress)
 button(row,'打开助手',()=>{selectModule(name);if(name==='cleaner')navigateCleaner('repair');setTimeout(()=>{const panel=t?.ui?.panel;if(panel){panel.open=true;panel.scrollIntoView({block:'center'})}},200)})
 if(name==='moldLink'&&moldBusy)button(row,'暂停队列',()=>{const btn=frames.get(name)?.contentDocument?.getElementById('pause');if(btn?.textContent==='暂停队列')btn.click()})
 if(t?.running)button(row,'暂停队列',()=>{t.stop=true;render(t)})
 button(row,'导出全部',()=>download(name,s))
 view.append(row)
 }
 document.getElementById('taskCount').textContent=pending?String(pending):''
 if(view&&!view.hidden&&restore){
  const left=restore.waiting.size+restore.running
  if(left)view.append(element('p','正在恢复队列，剩余 '+left+' 项'))
  if(restore.errors.size)button(view,'重试读取失败的 '+restore.errors.size+' 项',()=>{
   for(const key of restore.errors)restore.waiting.add(key)
   restore.errors.clear();pump();paint()
  })
 }
 if(view&&!view.hidden&&!view.childNodes.length)view.append(element('p','暂无队列，请在助手输入区下方展开「批量执行队列」。'))
}
async function save(t){
 if(t.generation!==generation||t.broken)throw Error('会话已切换或队列保存失败，请刷新')
 const body=JSON.stringify(t.state),owner=t.owner
 t.chain=t.chain.then(async()=>{
 const r=await fetch(url(t.name),{method:'POST',headers:{'If-Match':t.tag,'X-Queue-Owner':owner,'Content-Type':'application/json'},body})
 if(r.status!==204){t.broken=true;throw Error('队列已变更或保存失败，请核对后刷新')}
 t.tag=r.headers.get('ETag')
 })
 return t.chain
}
function currentBatch(t){return t.state.jobs.find(b=>b.results.length<b.items.length)}
function finish(name,rows,halt=false){
 const t=tasks.get(name)
 if(!t?.resolve)return
 const batch=currentBatch(t)
 if(rows.length&&!rows.some(x=>batch.items.includes(x.code))&&!['upgrade','route'].includes(name))return
 t.resolve({rows,terminal:halt?'stopped':'done'})
}
function match(items,rows){
 const map=new Map(rows.map(x=>[x.code,x]))
 return items.map(code=>map.get(code)||{code,status:'unknown',message:'未收到对应的最终结果'})
}
function fill(t,items){
 const el=t.ui.input
 el.value=items.join('\n')
 el.dispatchEvent(new Event('input',{bubbles:true}))
}
async function execute(t,b,items){
 const [,mode]=specs[t.name],w=t.ui.win
 if(mode==='files'){
 const task=files.get(items[0])
 if(!task)throw Error('请重新选择原始文件组')
 return [await task.run()]
 }
 fill(t,items)
 if(mode==='one')return [await w.queueRun(items[0],t.state.material)]
 if(mode==='direct'){
 const d=await w.queueRun()
 if(d.terminal!=='done')t.stop=true
 return match(items,d.rows)
 }
 t.message='等待原助手核对、确认并执行本批';render(t)
 const result=await new Promise(resolve=>{
 t.resolve=resolve;render(t)
 if(mode!=='manual')w.document.getElementById(mode).click()
 })
 t.resolve=null
 if(result.terminal!=='done')t.stop=true
 return match(items,result.rows)
}
window.fleetTask=()=>active?.running?active.name+' · '+(active.state.jobs||[]).reduce((n,b)=>n+b.results.length,0)+'/'+(active.state.jobs||[]).reduce((n,b)=>n+b.items.length,0):''
async function run(t){
 if(window.maintenanceActive?.()){alert('维护期间暂停启动新队列');return}
 if(t.running||!currentBatch(t)||t.broken)return
 if(active||moldBusy){alert('请先暂停正在执行的队列');return}
 if(!t.ui)return
 const {win:w}=t.ui,s=t.state,[,mode]=specs[t.name]
 if(w.queueReady&&!w.queueReady()){alert('请先核对工序、人员或执行模式，并完成原任务');return}
 const context=w.queueContext?.()
 if(s.context&&s.context!==context)throw Error('工序、人员或流程设置已变化，请恢复原设置')
 if(['report','transfer','legacyTransfer'].includes(t.name)&&!confirm('按当前工序和人员顺序提交队列中所有等待项，确认执行？'))return
 s.context=context
 active=t;t.running=true;t.stop=false
 try{
 while(!t.stop&&t.generation===generation){
 const b=currentBatch(t);if(!b)break
 const items=b.items.slice(b.results.length,mode==='one'?b.results.length+1:undefined)
 if(w.queueContext?.()!==context||w.queueReady&&!w.queueReady())throw Error('执行条件已变化，已暂停')
 if(mode==='files'&&!files.has(items[0]))throw Error('请重新选择文件并核对完整单据')
 b.started??=clock();b.executor=account
 b.inFlight=items.length;t.message='执行第 '+(s.jobs.indexOf(b)+1)+' / '+s.jobs.length+' 批 · '+b.results.length+'/'+b.items.length
 render(t);await save(t)
 if(t.stop||t.generation!==generation){delete b.inFlight;break}
 if(!t.ui.input.isConnected||w.queueContext?.()!==context||w.queueReady&&!w.queueReady()){
 delete b.inFlight;await save(t);throw Error('助手或执行条件已变化，请重新核对')
 }
 let results
 try{results=await execute(t,b,items)}
 catch(e){results=items.map(code=>({code,status:'unknown',message:e.message}))}
 if(t.generation!==generation)return
 for(let i=0;i<items.length;i++){
 const x=results[i]||{status:'unknown'}
 if(!['success','failed','skipped'].includes(x.status)||/网络|超时|未登录|登录失效|token|timeout|failed to fetch/i.test(x.message||'')){
 x.status='unknown';t.stop=true
 }
 if(x.status==='failed'&&!s.keepGoing)t.stop=true
 b.results.push({...x,code:items[i]})
 }
 delete b.inFlight
 if(b.items.length===b.results.length)b.end=clock()
 await save(t);render(t)
 if(b.end&&currentBatch(t)){
 if(!s.auto)t.stop=true
 const until=Date.now()+s.delay
 while(!t.stop&&Date.now()<until)await wait(Math.min(100,until-Date.now()))
 }
 }
 t.message=currentBatch(t)?'已暂停':'处理结束，请核对结果'
 if(t.generation===generation)setTask({module:t.name,state:'done',text:modules[t.name].title+' · '+t.message})
 await save(t)
 }catch(e){t.message=e.message}
 finally{if(active===t)active=null;t.running=false;render(t)}
}
function details(t,b){
 const dialog=element('dialog')
 t.ui.box.append(dialog)
 button(dialog,'关闭',()=>dialog.close())
 button(dialog,'导出本批',()=>download(t.name,b))
 dialog.append(element('pre',JSON.stringify(b,null,2)))
 dialog.onclose=()=>dialog.remove()
 dialog.showModal()
}
const original=new WeakMap()
function localize(box){
 const tr=window.workbenchLocalization?.translate
 if(!tr)return
 const nodes=document.createTreeWalker(box,NodeFilter.SHOW_TEXT)
 while(nodes.nextNode()){
 const n=nodes.currentNode
 if(n.parentElement.closest('pre,dialog'))continue
 const text=original.get(n)||n.data
 original.set(n,text)
 const translated=tr(text)
 if(n.data!==translated)n.data=translated
 }
}
window.addEventListener('workbench-localization-updated',()=>{
 for(const t of tasks.values())if(t.ui)render(t)
})
function render(t){
 if(t.generation!==generation)return
 paint()
 if(!t.ui)return
 const u=t.ui,s=t.state,n=stats(s)
 u.head.textContent='批量执行队列 · '+s.jobs.length+' 批 · '+n.done+'/'+n.total+' '+(t.message||'')
 u.stat.textContent=summary(s)
 u.progress.max=n.total||1;u.progress.value=n.done
 u.add.disabled=t.broken;u.start.disabled=t.running||!currentBatch(t)||t.broken
 u.release.hidden=!t.resolve;u.pause.disabled=!t.running;u.clear.disabled=t.running
 u.retry.disabled=t.running||!!currentBatch(t)||!n.failed||t.name==='mesconv'
 u.size.disabled=u.delay.disabled=u.auto.disabled=u.keep.disabled=!!t.running
 if(u.material)u.material.disabled=!!s.jobs.length
 u.text.placeholder=window.workbenchLocalization?.translate('粘贴后加入队列，也可使用上方输入区')||u.text.placeholder
 if(!u.jobs.open){localize(u.box);return}
 u.list.replaceChildren()
 const first=s.jobs.findIndex(b=>!b.started)
 function move(i,j){
 if(!s.jobs[i]||!s.jobs[j]||s.jobs[i].started||s.jobs[j].started)return
 s.jobs.splice(j,0,s.jobs.splice(i,1)[0]);render(t);return save(t)
 }
 s.jobs.forEach((b,i)=>{
 const row=element('div')
 row.append(element('span','第 '+(i+1)+' 批 · '+b.results.length+'/'+b.items.length+' '+(b.end?'已结束':b.started?(t.running?'执行中':'暂停'):'等待中')))
 button(row,'明细',()=>details(t,b))
 if(!b.started){
 row.draggable=true;row.ondragstart=()=>u.drag=i;row.ondragover=e=>e.preventDefault()
 row.ondrop=e=>{e.preventDefault();move(u.drag,i)}
 if(i>first){button(row,'置顶',()=>move(i,first));button(row,'↑',()=>move(i,i-1))}
 if(i<s.jobs.length-1)button(row,'↓',()=>move(i,i+1))
 button(row,'删除',()=>{s.jobs.splice(i,1);render(t);return save(t)})
 }
 u.list.append(row)
 })
 localize(u.box)
}
function mount(name,w){
 const t=tasks.get(name)
 if(!t||t.ui?.win===w&&t.ui.box.isConnected)return
 const [id,mode,limit=200]=specs[name],doc=w.document,input=doc.getElementById(id)
 if(!input)return
 if(name==='report'||name==='transfer'){
 const immediate=doc.getElementById('enqueue')
 if(immediate)immediate.textContent='立即执行'
 }
 // Mount after a complete control group, never between an input and its action.
 const group={
  ipqc:'.batch',report:'.scan-card',transfer:'.scan-card',wipImport:'.scan-card',
  flowCompare:'#searchForm',materialTrace:'#scan',routeChange:'#selection',
  molding:'.grid',route:'.grid',upgrade:'.wide'
 }[name]
 const anchor=(group&&input.closest(group))||
  (name==='prefixSeq'&&doc.getElementById('prefixSeqQuery'))||
  input.closest('label')||input
 const box=root(anchor)
 if(w!==window)w.queueFinish=(rows,halt)=>finish(name,rows,halt)
 const u=t.ui={box,input,win:w},s=t.state
 box.innerHTML=`<details><summary>批量执行队列</summary><div></div><progress></progress>
 <div>每批 <input type="number" min="1" max="${limit}" required> 间隔 ms <input type="number" min="0" max="600000" required>
 <label><input type="checkbox">自动下一批</label><label><input type="checkbox">失败继续</label></div>
 <small></small><textarea rows="3" placeholder="粘贴后加入队列，也可使用上方输入区"></textarea>
 <div></div><div></div><details><summary>批次明细</summary><article></article></details></details>`
 u.panel=box.querySelector('details');u.head=box.querySelector('summary');u.stat=box.querySelector('div')
 u.progress=box.querySelector('progress');u.text=box.querySelector('textarea')
 ;[u.size,u.delay,u.auto,u.keep]=box.querySelectorAll('input')
 u.size.value=s.size;u.delay.value=s.delay;u.auto.checked=s.auto;u.keep.checked=s.keepGoing
 const [,,controls,actions]=box.querySelectorAll('div')
 u.jobs=box.querySelectorAll('details')[1];u.list=box.querySelector('article')
 u.jobs.ontoggle=()=>render(t)
 box.querySelector('small').textContent=({
 customerLabel:'每行一对，保留两列对应关系。每批需确认关联。',
 cleaner:'每行一张工单。逐单核对号段、预检并确认修复。',prefixSeq:'每行一个前缀。逐项选择号段并确认调整。',
 route:'每行一个物料 ID，按当前路线逐项预览后确认。',routeChange:'每行一个工单号，逐单确认目标路线。',
 mesconv:'在转换页选择完整的一组文件后加入。BOM、模板及单位映射整体保留。重启后需重新选择文件。',
 wipImport:'每批可生成独立工单，请核对数量后在原页面执行。',legacyTransfer:'按当前统一制程执行完整拨交链。逐条自定义请使用原入口。',
 barcodeStatus:'仅查询模式，试扫请使用原入口。',ncr:'请关闭自动模式，每批选择缺陷、路线后提交。'
 })[name]||(['one','direct'].includes(mode)?'按顺序处理，暂停在当前请求完成后生效。':'每批在原助手核对并提交，完成后再装入下一批。')
 if(name==='materialTrace'){
 const label=element('label','按物料编码查询');u.material=element('input');u.material.type='checkbox';u.material.checked=!!s.material;label.prepend(u.material);u.text.before(label)
 }
 if(mode==='files')u.text.hidden=true
 function settings(){
 if(!u.size.reportValidity()||!u.delay.reportValidity())throw Error('请核对批次设置')
 Object.assign(s,{size:+u.size.value,delay:+u.delay.value,auto:u.auto.checked,keepGoing:u.keep.checked,material:!!u.material?.checked})
 }
 u.add=button(controls,'加入队列',async()=>{
 settings()
 if(mode==='files'){
 const group=w.captureConversion()
 const old=s.jobs.find(b=>b.items[0]===group.label&&!b.end)
 if(!old)add(t,[group.label])
 else if(files.has(group.label))throw Error('本组文件已入队')
 files.set(group.label,group)
 }else{
 const own=u.text.value.trim()
 add(t,split(name,own||input.value))
 u.text.value=''
 if(!own&&!t.running){input.value='';input.dispatchEvent(new Event('input',{bubbles:true}))}
 }
 render(t);await save(t)
 })
 if(mode!=='files')input.addEventListener('paste',event=>{
 const pasted=event.clipboardData?.getData('text')
 if(!pasted||input.disabled||u.text.value||input.value&&input.selectionStart!==0)return
 if(input.value&&input.selectionEnd!==input.value.length)return
 try{
 if(split(name,pasted).length<=Number(u.size.value))return
 event.preventDefault()
 u.panel.open=true
 u.text.value=pasted
 u.add.click()
 }catch(e){event.preventDefault();u.panel.open=true;u.text.value=pasted;alert(e.message)}
 })
 u.start=button(controls,'开始 / 继续',async()=>{settings();await run(t)},true)
 u.pause=button(controls,'暂停',()=>{t.stop=true;t.message='等待当前操作完成后暂停';render(t)})
 u.release=button(controls,'标记本批待核对',()=>{
 if(t.resolve&&confirm('仅在已确认原助手停止后使用。本批将标记待核对，且不会自动重发。'))finish(name,[],true)
 })
 button(controls,'停止后续批次',async()=>{
 if(!confirm('停止后续执行并移除未开始的批次？当前批次已提交的操作不会撤销。'))return
 t.stop=true;s.jobs=s.jobs.filter(b=>b.started);render(t);await save(t)
 })
 const codes=status=>{
 const latest=new Map()
 for(const b of s.jobs)for(const x of b.results)latest.set(x.code,x.status)
 return [...latest].filter(([,v])=>v===status).map(([k])=>k)
 }
 for(const [text,status] of [['复制成功','success'],['复制失败','failed']])button(actions,text,()=>navigator.clipboard.writeText(codes(status).join('\n')))
 u.retry=button(actions,'失败重新排队',async()=>{add(t,codes('failed'),true);render(t);await save(t)})
 button(actions,'导出全部',()=>download(t.name,s))
 u.clear=button(actions,'清空已结束',async()=>{
 if(!confirm('将已结束批次归档到本地历史目录并清空？'))return
 const archived=await fetch(url(name)+'&archive=1',{method:'POST',headers:{'X-Queue-Owner':t.owner,'Content-Type':'application/json'},body:JSON.stringify({...s,jobs:s.jobs.filter(b=>b.end)})})
 if(archived.status!==204)throw Error('历史归档失败，保留原队列')
 s.jobs=s.jobs.filter(b=>!b.end)
 if(!s.jobs.length){delete s.context;t.message='';if(name==='mesconv')files.clear()}
 render(t);await save(t)
 })
 render(t)
}
function attach(name,frame){
 if(!specs[name])return
 mounts.set(name,frame.contentWindow);mount(name,frame.contentWindow)
}
async function load(name,gen,signal){
 const response=await fetch(url(name),{signal,priority:restore?.current===name?'auto':'low'})
 if(!response.ok)throw Error('读取队列失败 '+name)
 const {owner,state,account:user}=await response.json()
 if(gen!==generation)return
 account=user
 if(name==='moldLink'){mold??=state;paint();return}
 const s=state||{size:Math.min(200,specs[name][2]||200),delay:1000,auto:true,keepGoing:true,jobs:[]}
 const t={tag:response.headers.get("ETag"),generation:gen,name,owner,state:s,chain:Promise.resolve()}
 tasks.set(name,t)
 for(const b of s.jobs)if(b.inFlight){
 for(const code of b.items.slice(b.results.length,b.results.length+b.inFlight))b.results.push({code,status:'unknown',message:'上次操作中断，请先核对业务结果'})
 delete b.inFlight
 if(b.items.length===b.results.length)b.end=clock()
 }
 if(mounts.has(name))mount(name,mounts.get(name))
 paint()
}
// Restore one queue in the background. Reserve a second slot for the visible assistant.
let restore=null
function pump(){
 const job=restore
 if(!job)return
 const priority=job.waiting.has(job.current)
 const limit=view&&!view.hidden?2:priority?2:job.background?1:0
 if(job.running>=limit||!job.waiting.size)return
 const name=priority?job.current:job.waiting.values().next().value
 job.waiting.delete(name)
 job.running++
 load(name,job.gen,job.controller.signal).catch(e=>{
  if(job===restore){job.errors.add(name);console.error(e)}
 }).finally(()=>{
  if(job!==restore)return
  job.running--
  pump()
  if(view&&!view.hidden||!job.running&&!job.waiting.size)paint()
 })
 if(!priority||job.background)pump()
}
function sessionChanged(session){
 const key=session.authenticated?JSON.stringify([session.baseUrl,session.tenantId,session.account]):''
 if(key===identity)return
 restore?.controller.abort()
 restore=null
 identity=key;generation++
 for(const t of tasks.values()){
 t.stop=true;t.ui?.box.getRootNode().host?.remove()
 }
 tasks.clear();mounts.clear();files.clear();mold=null;moldBusy=false;active=null
 for(const name of ['cleaner','molding','prefixSeq'])mounts.set(name,window)
 paint()
 if(key){
  const job=restore={gen:generation,controller:new AbortController(),waiting:new Set([...Object.keys(specs),'moldLink']),running:0,errors:new Set()}
  setTimeout(()=>{if(job===restore){job.background=true;pump()}},1500)
 }
}
function page(name){
 if(!view){
 view=element('main');view.className='dashboard';view.id='queueView'
 document.getElementById('dashboard').after(view)
 }
 view.hidden=name!=='tasks'
 if(restore){restore.current=name;pump()}
 if(!view.hidden)paint()
}
return {sessionChanged,page,attach,finish,canStart:()=>!active,moldChanged:(s,busy)=>{mold=s;moldBusy=busy;paint()},split,add,match,stats}
})()
