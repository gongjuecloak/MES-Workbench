// Account-scoped browser records. Never capture login fields or arbitrary request bodies.
const centers=(()=>{
 const pages=['diagnose','queries','downloads','auditCenter']
 const el=id=>document.getElementById(id)
 const scope=()=>session?.authenticated&&session.account?JSON.stringify([session.baseUrl,session.tenantId,session.account]):''
 let generation=0,records=[],columns=[],view='',shown=[],seq=0
 function add(p,t,v='',cls=''){
  const n=document.createElement(t);n.textContent=v;n.className=cls;p.append(n);return n
 }
 function action(p,label,fn){
  const b=add(p,'button',label,'head-login');b.type='button';b.onclick=fn;return b
 }
 function key(){return 'wb.queries.v1.'+scope()}
 function history(){
  if(!scope())return []
  try{return JSON.parse(localStorage.getItem(key())||'[]')}catch{return []}
 }
 function remember(name,value,kind=''){
  if(!scope()||!value||!modules[name])return
  try{
   const rows=history().filter(x=>x.name!==name||x.value!==value||x.kind!==kind)
   rows.unshift({name,value:String(value).slice(0,160),kind,at:Date.now()})
   localStorage.setItem(key(),JSON.stringify(rows.slice(0,200)))
  }catch{showCopyNotice('浏览器无法保存查询历史')}
 }
 function attach(name,frame){
  const doc=frame.contentDocument
  if(!doc)return
  const inputs={materialTrace:'#barcode,#keyword',flowCompare:'#code',routeChange:'#order',customerLabel:'#barcode'}
  if(inputs[name])doc.addEventListener('submit',e=>{
   const field=e.target.querySelector(inputs[name])
   if(field?.value.trim())remember(name,field.value.trim(),field.id)
  },true)
 }
 function db(){
  return new Promise((resolve,reject)=>{
   const req=indexedDB.open('smom-workbench-exports',1)
   req.onupgradeneeded=()=>req.result.createObjectStore('files',{keyPath:'id',autoIncrement:true}).createIndex('owner','owner')
   req.onsuccess=()=>resolve(req.result);req.onerror=()=>reject(req.error)
  })
 }
 async function files(mode,data){
  const owner=scope()
  if(!owner)throw Error('需要具名账号才能保存导出记录')
  const d=await db()
  try{return await new Promise((resolve,reject)=>{
   const tx=d.transaction('files',mode==='list'?'readonly':'readwrite'),store=tx.objectStore('files')
   let rows=[]
   if(mode==='save')store.add({...data,owner,at:Date.now()})
   const cursor=store.index('owner').openCursor(owner,'prev')
   cursor.onsuccess=()=>{
    const c=cursor.result
    if(!c)return
    if((mode==='delete'&&c.primaryKey===data)||(mode==='save'&&rows.length>=30))c.delete()
    else rows.push(c.value)
    c.continue()
   }
   tx.oncomplete=()=>resolve(rows)
   tx.onabort=()=>reject(tx.error)
  })}finally{d.close()}
 }
 function archive(name,blob){
  if(!scope()||(view==='auditCenter'&&!el('centerView').hidden))return
  files('save',{name,blob}).catch(()=>showCopyNotice('下载已发起，浏览器无法保存导出副本'))
 }
 function download(name,blob){
  const a=document.createElement('a');a.download=name;a.href=URL.createObjectURL(blob);a.click()
  setTimeout(()=>URL.revokeObjectURL(a.href),3000)
 }
 function exportRows(){
  if(!shown.length)return
  const csv=[columns,...shown.map(r=>r.cells)].map(row=>row.map(v=>{
   const s=String(v??'')
   return '"'+(/^\s*[=+@-]|^[\t\r\n]/.test(s)?"'":'')+s.replaceAll('"','""')+'"'
  }).join(',')).join('\r\n')
  const blob=new Blob(['\ufeff',csv],{type:'text/csv;charset=utf-8'})
  const name=modules[view].title+'-'+new Date().toISOString().slice(0,10)+'.csv'
  download(name,blob);archive(name,blob)
 }
 function render(){
  const term=el('centerFilter').value.trim().toLowerCase()
  shown=records.filter(r=>r.cells.join(' ').toLowerCase().includes(term)&&(!el('onlyProblems').checked||r.bad))
  const host=el('centerRows');host.replaceChildren()
  el('centerExport').disabled=!shown.length
  el('centerCount').textContent='显示 '+shown.length+' / '+records.length+' 条'
  if(!shown.length){add(host,'p','暂无匹配记录');return}
  const table=add(host,'table'),head=table.createTHead().insertRow(),body=table.createTBody()
  for(const col of columns)add(head,'th',col)
  if(shown[0].run)add(head,'th','操作')
  for(const row of shown){
   const tr=body.insertRow()
   if(row.bad)tr.className='issue'
   for(const value of row.cells)add(tr,'td',value||'—')
   if(row.run)row.run(tr.insertCell())
  }
 }
 function replay(x){
  if(x.name==='diagnose'){selectModule('diagnose');el('diagType').value=x.kind;el('diagCode').value=x.value;el('diagForm').requestSubmit();return}
  selectModule(x.name)
  const f=frames.get(x.name)
  if(!f)return
  function fill(){
   const d=f.contentDocument,input=d.getElementById(x.name==='bomTree'?'code':x.kind)
   if(!input)return
   input.value=x.value
   input.dispatchEvent(new Event('input',{bubbles:true}))
   if(x.name==='bomTree')input.form.requestSubmit()
  }
  if(f.dataset.loaded)fill();else f.addEventListener('load',fill,{once:true})
 }
 const stamp=t=>new Date(t).toLocaleString()
 async function open(name){
  const token=++generation
  view=name;records=[];shown=[]
  const visible=pages.includes(name)
  el('centerView').hidden=!visible
  el('centerRows').replaceChildren()
  if(!visible)return
  hideFrames();cleanerView.hidden=dashboard.hidden=true
  el('centerFilter').value='';el('onlyProblems').checked=false
  el('centerCount').textContent='正在读取…'
  el('centerExport').disabled=true
  el('diagForm').hidden=name!=='diagnose'
  el('clearHistory').hidden=name!=='queries'
  el('centerReload').hidden=name==='diagnose'
  el('centerExport').hidden=name==='downloads'
  el('problemLabel').hidden=!['diagnose','auditCenter'].includes(name)
  el('centerTitle').textContent=modules[name].title
  try{
   if(name==='diagnose'){
    el('centerCount').textContent='只读检查，不修改生产记录'
    el('diagCode').focus();return
   }
   if(name==='queries'){
    if(!scope())throw Error('请使用具名账号保存和查看查询历史')
    columns=['时间','助手','查询内容']
    records=history().filter(x=>modules[x.name]?.auth).map(x=>({cells:[stamp(x.at),modules[x.name].title,x.value],run:td=>action(td,['diagnose','bomTree'].includes(x.name)?'重新查询':'返回助手',()=>replay(x))}))
   }else if(name==='downloads'){
    columns=['导出时间','文件名','大小']
    const list=await files('list')
    if(token!==generation)return
    records=list.map(x=>({cells:[stamp(x.at),x.name,Math.ceil(x.blob.size/1024)+' KB'],run:td=>{
     action(td,'下载',()=>download(x.name,x.blob))
     action(td,'删除',async()=>{if(confirm('删除此浏览器保存的副本？')){await files('delete',x.id);if(token===generation)open(name)}})
    }}))
   }else{
    columns=['操作时间','操作人','操作','对象','结果','耗时','操作编号 / 备份']
    const list=await api('/api/center/audit')
    if(token!==generation)return
    records=list.map(x=>({bad:!x.ok,cells:[x.at,x.operator,x.op,[x.woNo,x.serialNo,x.materialCode,x.taskNo,x.moldCode].filter(Boolean).join(' · '),x.ok?'成功':x.error||'失败',x.durMs+' ms',[x.opId,x.backupDir].filter(Boolean).join(' · ')]}))
   }
   render()
  }catch(e){if(token===generation)el('centerCount').textContent=e.message}
 }
 function init(){
  el('diagForm').onsubmit=async e=>{
   e.preventDefault()
   const value=el('diagCode').value.trim(),kind=el('diagType').value
   if(!value)return
   const token=++generation
   el('centerRows').replaceChildren();shown=[];records=[];el('centerExport').disabled=true
   el('centerCount').textContent='正在诊断 '+value
   el('centerFilter').value='';el('onlyProblems').checked=false
   try{
    const data=await api('/api/diagnose',{kind,value})
    if(token!==generation)return
    remember('diagnose',value,kind)
    columns=['输入','检查项目','状态','结果与建议']
    records=data.map(x=>({cells:[value,x.Item,x.State,x.Detail],bad:!['正常','已查到'].includes(x.State)}))
    render()
   }catch(err){if(token===generation)el('centerCount').textContent=err.message}
  }
  el('centerReload').onclick=()=>open(view)
  el('clearHistory').onclick=()=>{if(confirm('清空当前账号在此浏览器的查询历史？')){localStorage.removeItem(key());open(view)}}
  el('centerFilter').oninput=el('onlyProblems').onchange=()=>{if(records.length)render()}
  el('centerExport').onclick=exportRows
  for(const kind of ['packages','issues']){
   const b=el(kind+'Check'),out=el(kind+'Rows')
   b.onclick=async()=>{
    const token=seq;b.disabled=true;out.textContent='正在读取…'
    try{
     const list=await api('/api/center/'+kind)
     if(token!==seq)return
     out.replaceChildren()
     if(!list.length)out.textContent=kind==='packages'?'未找到版本目录或安装包':'本次启动以来暂无异常'
     for(const x of list){
      const p=add(out,'div',kind==='issues'?stamp(x.At)+' · '+x.Message:'v'+x.Version+' · '+x.Result,'svc-row')
      if(x.Hash)add(p,'small','SHA-256  '+x.Hash)
      else p.style.color='#973d13'
     }
    }catch(e){if(token===seq)out.textContent=e.message}finally{b.disabled=false}
   }
  }
 }
 function reset(){
  seq++;generation++;records=[];shown=[]
  for(const id of ['centerRows','issuesRows','packagesRows','clientStats'])el(id).replaceChildren()
  el('diagCode').value=el('centerFilter').value=''
 }
 function fleet(rows,stale,pending){
  const online=rows.filter(x=>!stale(x))
  const failed=x=>['stageFailed','installFailed','conflict','offline'].includes(x.UpdateState)
  const counts=new Map()
  for(const r of online)counts.set(r.Version,(counts.get(r.Version)||0)+1)
  el('clientStats').textContent=['在线客户端 '+online.length,'已达目标版本 '+online.filter(x=>x.Version&&!pending(x)).length,'待更新 '+online.filter(pending).length,'更新异常 '+online.filter(failed).length,'未上报更新状态 '+online.filter(x=>!x.UpdateState).length,'运行任务 '+online.reduce((n,x)=>n+(x.Jobs||0),0),...[...counts].map(([v,n])=>'v'+v+' × '+n)].join('　·　')
 }
 function uptime(x){
  const m=Math.floor(((Date.parse(x.Seen)||Date.now())-Date.parse(x.Started))/60000)
  return Number.isFinite(m)&&m>=0?'运行 '+Math.floor(m/1440)+' 天 '+Math.floor(m%1440/60)+' 小时 '+m%60+' 分钟':''
 }
 return {init,open,attach,archive,remember,reset,fleet,uptime,has:n=>pages.includes(n)}
})()
centers.init()
