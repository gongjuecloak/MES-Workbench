import {dirs,label,delta,bizDay,verify,compare,describe,sheets,byBarcode,issueTypes,filterGroups,finding} from './audit.mjs'
const $=id=>document.getElementById(id)
const state={old:null,new:null}
const stages=[...document.querySelectorAll('#stages button')]
let stage='胶合'
let result=null,busy=null,tab='issues',page=0,search=''
const step=80,historyMap=new Map()
const tabs=[...document.querySelectorAll('#tabs button')]
const titles=tabs.map(b=>b.textContent)
const node=(tag,value,cls='')=>{const e=document.createElement(tag);e.textContent=value??'';if(cls)e.className=cls;return e}
let groups=[],shown=[],selected=null,modelFocus='',returnTo=null
const viewByModel=()=>!['issues','all'].includes(tab)
const unique=items=>[...new Set(items.map(g=>g.sn))]
const qty=n=>n.toLocaleString('zh-CN')
function resetFilters(){
 search=$('search').value=$('dir').value=$('kind').value=modelFocus=''
 page=0
}
function note(s,bad=false){$('notice').textContent=s;$('notice').className=bad?'bad':''}
function reset(){
 result=null;page=0;historyMap.clear();$('progress').textContent='';$('detail').hidden=true
 groups=[];shown=[];selected=null;resetFilters();tab='issues';$('sourceBox').open=true
}
function source(side,msg,bad=false){$(side).textContent=msg;$(side).className=bad?'bad':''}
function invalidate(side){
 state[side]=null
 source(side,'等待查询')
}
$('day').value=bizDay(Date.now())
function changeScope(){
 reset();invalidate('old');invalidate('new')
 $('oldTitle').textContent=stage+'移转日报'
 $('newTitle').textContent=stage+'收拨直查 · 越南时间 08:00 至次日 08:00'
 note('已选择'+stage+'，请查询所选业务日。')
 draw()
}
$('day').onchange=changeScope
for(const b of stages)b.onclick=()=>{
 if(busy||stage===b.dataset.stage)return
 stage=b.dataset.stage
 changeScope()
}
function use(side,data){
 if(data?.stage!==stage)throw Error('返回工段不符，请重查')
 const checked=verify(data,side,$('day').value,stage)
 $(side+'Title').textContent=side==='old'?stage+'移转日报 · '+data.scope:data.scope+' · 08:00 至次日 08:00'
 state[side]=checked
 const {IN,OUT}=checked.total
 source(side,(side==='new'?'报表直查':'页面查询')+' · 接收 '+IN+' 件，'+(side==='old'?'拨出 ':'拨交 ')+OUT+' 件 · 合计已核对'+(side==='new'&&data.raw_count===0?' · 当日无有效收拨流水':''))
}
function combine(){
 if(!state.old||!state.new){
  const missing=!state.old&&!state.new?'两套系统':!state.old?'旧 MES':'新 MES'
  note(missing+' 暂未完成取数，待两边合计校验通过后显示差异。',true)
  return
 }
 result=compare($('day').value,state.old,state.new,stage)
 groups=byBarcode(result)
 $('sourceBox').open=false
 note(stage+' · '+result.day+'　两边合计已核对。差额按新 MES 减旧 MES 计算。')
}
function badge(txt,cls){return node('span',txt,'tag '+cls)}
function box(title,value,cls=''){
 const item=node('div','','stat '+cls)
 item.append(node('small',title),node('strong',value))
 return item
}
function renderSummary(){
 const host=$('summary')
 host.replaceChildren();host.hidden=!result
 if(!result)return
 const problems=groups.filter(g=>g.flags.length)
 const first=box('有差异的条码',qty(unique(problems).length),'lead')
 first.append(node('small',problems.length+' 条收拨差异 · 按条码去重'))
 host.append(first)
 for(const d of dirs){
  const t=result.totals[d],part=problems.filter(g=>g.dir===d)
  const card=node('button','','metric')
  const head=node('span',label(d)+'差额','metricLabel')
  head.append(node('b',delta(t.delta),t.delta===0?'':t.delta>0?'plus':'minus'))
  card.append(head,node('span','旧 '+qty(t.old)+'　新 '+qty(t.new)),node('em',part.length+' 条差异 ›'))
  card.onclick=()=>{switchTab('issues',false);$('dir').value=d;draw()}
  card.disabled=!!busy;host.append(card)
 }
}
function cell(line,value,cls=''){
 const e=node('td','',cls)
 if(value instanceof Node)e.append(value);else e.textContent=value==null||value===''?'—':value
 line.append(e);return e
}
function deltaCell(r,n){cell(r,delta(n),'num '+(n>0?'plus':n<0?'minus':''))}
function rowFor(g){
 const row=node('tr')
 row.tabIndex=0;row.dataset.key=g.key
 if(selected===g)row.classList.add('selected')
 cell(row,g.sn,'sn')
 cell(row,badge(label(g.dir),g.dir))
 const flags=cell(row,'','flags');flags.replaceChildren()
 for(const key of g.flags)flags.append(badge(issueTypes[key],key))
 if(!g.flags.length)flags.append(badge('一致','same'))
 cell(row,g.a,'num'+(!g.a?' zero':''));cell(row,g.b,'num'+(!g.b?' zero':''));deltaCell(row,g.delta)
 const m=cell(row,'','model');m.replaceChildren()
 for(const k of ['old','new']){
  const values=[...new Set(g[k].map(x=>x.model))]
  if(!values.length)continue
  if(g.models.length===1&&m.childElementCount)break
  const item=node('div',(g.models.length>1?(k==='old'?'旧 ':'新 '):'')+values.join('、'))
  item.title=item.textContent;m.append(item)
 }
 const tip=finding(g,historyMap),hint=cell(row,tip,'reason')
 hint.title=tip
 cell(row,'›','more')
 row.onclick=()=>selectGroup(g,row)
 row.onkeydown=e=>{if(e.key==='Enter'||e.key===' '){e.preventDefault();row.click()}}
 return row
}
function modelRow(m){
 const row=node('tr');row.tabIndex=0
 cell(row,m.model,'sn')
 for(const d of dirs){
  const t=m[d]
  cell(row,t.old,'num');cell(row,t.new,'num');deltaCell(row,t.delta)
 }
 const related=shown.filter(g=>g.models.includes(m.model)&&g.flags.length)
 cell(row,unique(related).length+' 个差异条码 ›','more')
 row.onclick=e=>{
  const i=e.target.cellIndex
  const d=i>=1&&i<=3?'IN':i>=4&&i<=6?'OUT':''
  const has=related.some(g=>!d||g.dir===d)
  switchTab(has?'issues':'all',false)
  $('dir').value=d;modelFocus=m.model
  draw()
 }
 row.onkeydown=e=>{if(e.key==='Enter')row.click()}
 return row
}
function pendingCodes(){
 return unique(shown.filter(g=>g.delta&&!historyMap.has(g.sn)))
}
function draw(){
 for(const b of stages){b.disabled=!!busy;b.setAttribute('aria-pressed',String(b.dataset.stage===stage))}
 renderSummary()
 const model=viewByModel(),problems=groups.filter(g=>g.flags.length)
 const lists={issues:problems,all:groups}
 tabs.forEach((b,i)=>{
  const key=b.dataset.key
  b.textContent=titles[i]+(result?'  '+(lists[key]||result[key]).length:'')
  b.classList.toggle('on',key===tab)
  b.setAttribute('aria-pressed',String(key===tab));b.disabled=!result
 })
 const base=lists[tab]||groups
 const currentKind=$('kind').value
 $('kind').replaceChildren(new Option('全部差异类型',''))
 for(const [k,text] of Object.entries(issueTypes)){
  const n=filterGroups(base,$('dir').value,k,search).filter(g=>!modelFocus||g.models.includes(modelFocus)).length
  $('kind').add(new Option(text+' · '+n,k))
 }
 $('kind').value=currentKind
 $('kind').hidden=$('dir').hidden=model
 shown=filterGroups(base,$('dir').value,currentKind,search).filter(g=>!modelFocus||g.models.includes(modelFocus))
 const keep=new Set(shown.flatMap(g=>g.models))
 const rows=model?(result?.[tab]||[]).filter(m=>!search||keep.has(m.model)):shown
 const max=Math.max(1,Math.ceil(rows.length/step))
 page=Math.min(Math.max(page,0),max-1)
 const header=node('tr')
 const labels=model?['型号','旧接收','新接收','差额','旧拨交','新拨交','差额','查看条码']:['产品条码','方向','差异类型','旧件数','新件数','差额','型号','核对提示','']
 labels.forEach((x,i)=>header.append(node('th',x,(model?i>=1&&i<=6:i>=3&&i<=5)?'num':'')))
 $('head').replaceChildren(header)
 $('grid').classList.toggle('models',model)
 $('grid').classList.toggle('filtered',!!modelFocus)
 $('body').replaceChildren(...rows.slice(page*step,(page+1)*step).map(model?modelRow:rowFor))
 $('empty').hidden=!!rows.length
 $('empty').textContent=!result?(busy?'正在读取两套系统的日报…':'完成两边查询后显示核对结果'):tab==='issues'&&!problems.length?'该业务日的收拨件数和型号全部一致':'没有符合筛选条件的记录'
 $('tip').textContent=model?'点型号查看相关条码':modelFocus?'限定型号 · '+modelFocus:'点击一行对照两套系统的记录'
 $('counter').textContent=model?rows.length+' 个型号':unique(rows).length+' 个条码 · '+rows.length+' 条记录'
 $('page').textContent=(page+1)+' / '+max
 $('pageinfo').textContent=rows.length?'第 '+(page*step+1)+'–'+Math.min((page+1)*step,rows.length)+' 条，共 '+rows.length+' 条':''
 $('prev').disabled=page===0;$('next').disabled=page+1>=max
 for(const id of ['day','run','readOld','readNew'])$(id).disabled=!!busy
 $('export').disabled=!!busy||!result
 $('copy').hidden=$('trace').hidden=model
 $('copy').disabled=!shown.length
 const pending=pendingCodes()
 $('trace').textContent='追溯单边条码'+(pending.length?' '+pending.length:'')
 $('trace').disabled=!!busy||!pending.length
 $('stop').hidden=!busy
 for(const id of ['search','dir','kind','clear'])$(id).disabled=!result
 if(selected)renderDetail()
}
function hideDetail(restore=false){
 $('detail').hidden=true;selected=null
 $('body').querySelector('.selected')?.classList.remove('selected')
 if(restore&&returnTo?.isConnected)returnTo.focus({preventScroll:true})
}
function refresh(){hideDetail();page=0;$('grid').scrollTop=0;draw()}
function switchTab(key,render=true){
 resetFilters();hideDetail();tab=key;$('grid').scrollTop=0
 if(render)draw()
}
function selectGroup(g,row){
 if(!g)return
 selected=g;returnTo=row
 $('body').querySelector('.selected')?.classList.remove('selected')
 row?.classList.add('selected')
 $('detail').hidden=false;renderDetail();$('detail').scrollTop=0
 $('back').focus({preventScroll:true})
}
function compareLine(host,key,a,b,changed=false){
 const line=node('div','','pair'+(changed?' changed':''))
 line.append(node('span',key),node('div',a||'—'),node('div',b||'—'))
 host.append(line)
}
function renderDetail(){
 const g=selected,i=shown.indexOf(g)
 if(!g||i<0)return hideDetail()
 $('name').textContent=g.sn
 $('which').textContent=stage+' · '+result.day+' · '+(i+1)+' / '+shown.length
 const header=node('div','','tools')
 header.append(badge(label(g.dir),g.dir),...g.flags.map(k=>badge(issueTypes[k],k)))
 if(g.multi)header.append(badge('多次收拨','qty'))
 $('focus').replaceChildren(header,node('p',finding(g,historyMap)))
 $('before').disabled=i===0;$('after').disabled=i===shown.length-1
 $('oneTrace').disabled=!!busy||historyMap.has(g.sn)
 $('oneTrace').textContent=historyMap.has(g.sn)?'已追溯':'追溯此条码'
 const proof=$('proof')
 proof.replaceChildren()
 for(const item of [g,...groups.filter(x=>x.sn===g.sn&&x!==g)]){
  const block=node('section','','evidence')
  block.append(node('h3',label(item.dir)+' · '+item.issues))
  compareLine(block,'记录','旧 MES','新 MES')
  compareLine(block,'件数',item.a?item.a+' 件':'当日无记录',item.b?item.b+' 件':'当日无记录',item.a!==item.b)
  const join=(rs,key)=>rs.map(x=>x[key]||'—').join('\n')
  for(const [field,key] of [['型号','model'],['时间','time'],['工单','wo'],['来源','from'],['去向','to'],['下站接收','received']]){
   const a=join(item.old,key),b=join(item.new,key)
   if(![...item.old,...item.new].some(x=>x[key]))continue
   compareLine(block,field,a,b,field==='型号'&&item.flags.includes('model'))
  }
  for(const rule of new Set(item.new.map(x=>x.ruleNote).filter(Boolean)))block.append(node('p',rule,'hint'))
  if(item.multi){
   block.append(node('h4','逐笔收拨 · 请按时间核实轮次'))
   for(const [side,arr] of [['旧',item.old],['新',item.new]])for(const r of arr)block.append(node('p',side+'　'+r.time+'　'+r.qty+' 件　'+r.model+'　'+r.wo,'movement'))
  }
  proof.append(block)
 }
 const h=historyMap.get(g.sn)
 if(h){
  proof.append(node('h3','旧 MES 流水 · 当前工段 '+(h.current||'未返回')))
  for(const [from,to,state,out,into] of h.moves)proof.append(node('p',from+' → '+to+'　'+(state==='Y'?'已接收':'待接收')+'\n转出 '+(out||'—')+'　接收 '+(into||'—'),'movement'))
  for(const x of h.checks)proof.append(node('p',x.join(' · '),'hint'))
  if(!h.moves.length)proof.append(node('p','未返回历史移转记录'))
 }
}
function move(offset){
 const index=shown.indexOf(selected)+offset
 if(!shown[index])return
 const next=Math.floor(index/step)
 if(next!==page){page=next;draw()}
 const row=$('body').children[index%step]
 row.scrollIntoView({block:'nearest'})
 selectGroup(shown[index],row)
}
$('back').onclick=()=>hideDetail(true)
$('before').onclick=()=>move(-1);$('after').onclick=()=>move(1)
document.addEventListener('keydown',e=>{
 if(!selected||/INPUT|SELECT/.test(e.target.tagName))return
 if(e.key==='Escape')hideDetail(true)
 if(e.key==='ArrowDown'||e.key==='ArrowUp'){e.preventDefault();move(e.key==='ArrowDown'?1:-1)}
})
async function copyCodes(items){
 if(!items.length)return
 const codes=unique(items),content=codes.join('\n')
 try{
  await navigator.clipboard.writeText(content)
 }catch{
  const field=node('textarea',content)
  document.body.append(field);field.select()
  const ok=document.execCommand('copy');field.remove()
  if(!ok){note('无法复制，请检查剪贴板权限',true);return}
 }
 note('已复制 '+codes.length+' 个不重复条码')
}
$('copy').onclick=()=>copyCodes(shown)
$('oneCopy').onclick=()=>copyCodes([selected])
$('oneTrace').onclick=()=>load('history',[selected.sn])
for(const b of tabs)b.onclick=()=>switchTab(b.dataset.key)
$('prev').onclick=()=>{hideDetail();page--;$('grid').scrollTop=0;draw()}
$('next').onclick=()=>{hideDetail();page++;$('grid').scrollTop=0;draw()}
$('search').oninput=()=>{search=$('search').value;refresh()}
$('dir').onchange=$('kind').onchange=refresh
$('clear').onclick=()=>{resetFilters();refresh()}
async function load(mode,requested=[]){
 if(busy||!$('day').reportValidity())return
 const trace=mode==='history'
 const sides=trace?[]:mode==='reports'?['old','new']:[mode]
 const codes=trace?[...new Set(requested)].filter(sn=>!historyMap.has(sn)):[]
 if(trace&&!codes.length)return
 if(trace)$('progress').textContent='正在追溯 '+codes.length+' 个条码'
 if(!trace){reset();for(const k of sides){invalidate(k);source(k,'读取中…')}}
 busy=new AbortController()
 draw()
 note(trace?'正在查询旧 MES 历史流水，日报数量保持不变。':'正在读取报表并核对合计…')
 try {
  await Promise.all((trace?['history']:sides).map(async side=>{
   try{
    await querySide(side,trace,codes,busy.signal)
   }catch(e){
    if(trace)throw e
    state[side]=null
    source(side,e.name==='AbortError'?'已停止':'取数不完整 · '+e.message,true)
   }
  }))
  if(busy.signal.aborted)note('已停止，保留已核对的数据',true)
  else if(!trace)combine()
 }catch(e){
  note(e.name==='AbortError'?'已停止，保留已核对的数据':e.message,true)
 }finally{
  busy=null;draw()
  $('progress').textContent=''
 }
}
async function querySide(mode,trace,codes,signal){
 let received=false,end=false,why=''
 function receive(line){
  if(!line.trim())return
  const {side,payload:p,fatal,done}=JSON.parse(line)
  if(fatal)throw Error(fatal)
  if(done){if(end||!received)throw Error('报表结束标记有误');end=true;return}
  if(!p||side!==mode||end||received)throw Error('报表返回的来源不符')
  if(p.note&&side!=='history')source(side,p.note)
  if(p.history&&trace){
   const h=p.history
   if(!codes.includes(h.sn)||!Array.isArray(h.moves)||!Array.isArray(h.checks))throw Error('历史条码不符')
   historyMap.set(h.sn,h)
   $('progress').textContent='已追溯 '+historyMap.size+' 个条码'
  }
  if(!p.end)return
  received=true
  if(trace){if(p.error)why=p.error;return}
  if(p.error)throw Error(p.error)
  use(side,p.data)
 }
 const res=await fetch('read',{method:'POST',signal,headers:{'Content-Type':'application/json'},body:JSON.stringify({stage,mode,day:$('day').value,codes})})
 if(!res.ok)throw Error(res.status===401?'工作台登录已失效':(await res.text()).slice(0,180))
 const reader=res.body.pipeThrough(new TextDecoderStream()).getReader()
 let buf=''
 for(;;){
  const {value,done}=await reader.read()
  if(done)break
  const lines=(buf+value).split('\n');buf=lines.pop()
  lines.forEach(receive)
 }
 if(buf.trim())receive(buf)
 if(!end||!received)throw Error('未收到完整结果，请重试')
 if(trace){
  const missing=codes.filter(sn=>!historyMap.has(sn)).length
  note(why||('已追溯 '+historyMap.size+' 个条码'+(missing?'，仍有 '+missing+' 个待查询':'')+'。历史流水仅用于说明差异。'),!!why||!!missing)
  $('progress').textContent=''
 }
}
$('run').onclick=()=>load('reports')
$('readOld').onclick=()=>load('old')
$('readNew').onclick=()=>load('new')
$('trace').onclick=()=>load('history',pendingCodes())
$('stop').onclick=()=>busy?.abort()
function download(blob,name){
 const a=document.createElement('a')
 a.href=URL.createObjectURL(blob);a.download=name
 document.body.appendChild(a);a.click();a.remove()
 setTimeout(()=>URL.revokeObjectURL(a.href),30000)
}
window.exportGlue=async()=>{
 if(!result||busy){note('请先完成两边的收拨核对',true);return}
 const report=result
 $('export').disabled=true
 try{
  const res=await fetch('excel',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({stage:report.stage,day:report.day,sheets:sheets(report,historyMap)})})
  if(!res.ok)throw Error((await res.text()).slice(0,120))
  const blob=await res.blob()
  const sig=new Uint8Array(await blob.slice(0,4).arrayBuffer())
  if(sig.length!==4||sig[0]!==80||sig[1]!==75||sig[2]!==3||sig[3]!==4)throw Error('工作簿内容无效')
  download(blob,report.stage+'收拨核对_'+report.day+'.xlsx')
  if(result===report)note('已生成 Excel · '+report.stage+' · '+report.day+' · '+report.models.length+' 个型号 · '+unique(groups.filter(g=>g.flags.length)).length+' 个差异条码 · '+Math.ceil(blob.size/1024)+' KB')
 }catch(e){note('导出失败 · '+e.message,true)}
 finally{$('export').disabled=!!busy||!result}
}
$('export').onclick=window.exportGlue
draw()
