async function readOld(input, progress=()=>{}){
 const {day,codes=[]}=input
 const sleep=ms=>new Promise(done=>setTimeout(done,ms))
 const text=e=>(e?.textContent||'').trim()
 const get=(s,r=document)=>r.querySelector(s), many=(s,r=document)=>Array.from(r.querySelectorAll(s))
 const visible=e=>e&&e.getClientRects().length&&getComputedStyle(e).visibility!=='hidden'
 const wait=async (check,why,ms=12500)=>{
   const t=Date.now()
   do{const result=check();if(result)return result;await sleep(55)}while(Date.now()-t<ms)
   throw Error(why)
 }
 const cells=r=>Array.from(r.cells,text)
 const hist=async sn=>{
  const link=await wait(()=>many('a').find(e=>/^流水號查詢/.test(text(e))),'旧 MES 未找到流水号查询')
  if(!visible(get('#inpSncode')))link.click()
  const field=await wait(()=>visible(get('#inpSncode'))&&get('#inpSncode'),'未打开流水查询')
  const root=get('#TableModal1')
  const previous=new Set(many('table tr',root))
  field.value=sn;field.dispatchEvent(new Event('input',{bubbles:true}))
  get('#insertBtn',root).click()
  const rows=await wait(()=>{
   const r=many('table tr',root)
   return r.some(t=>!previous.has(t)&&get('td',t))&&r.some(t=>/轉出工段/.test(text(t)))&&r
  },'未收到此条码的旧 MES 流水',7000)
  if(field.value!==sn&&field.value!=='')throw Error('流水条码发生变化')
  const parts=rows.filter(t=>get('td',t)&&!previous.has(t)).map(cells)
  return {sn,current:parts.find(a=>a.length===3)?.[0]||'',moves:parts.filter(a=>a.length===5&&/^[YN]$/i.test(a[2])),checks:parts.filter(a=>a.length===4&&/返修|退回/.test(a.join(' ')))}
 }
 if(codes.length){
  const result=[]
  for(const sn of codes){
    try{const r=await hist(sn);result.push(r);progress({history:r})}
    catch(e){throw Error(sn+' · '+e.message)}
  }
  return {count:result.length}
 }
 const date=await wait(()=>get('input#date'),'旧 MES 日报没有日期控件')
 const refresh=await wait(()=>many('button').find(e=>text(e)==='刷新'),'找不到日报刷新按钮')
 const stage=input.stage||'胶合'
 const plain=s=>s.replaceAll('膠','胶').replaceAll('補','补').replaceAll('預','预').replaceAll('塗','涂').replaceAll('裝','装').replace(/\s/g,'')
 const code=({裁切:'F001',预型:'F002',成型:'F003',胶合:'F004',补磨:'F005',涂装:'F006'})[stage]
 if(!code)throw Error('未知工段')
 const findTab=()=>{
  const links=many('a[href="#tab_'+code+'"]').filter(a=>plain(text(a)).startsWith(stage)&&visible(a))
  if(links.length!==1)return null
  const link=links[0],id=link.getAttribute('href').slice(1)
  const el=document.getElementById(id)
  return el&&{link,el,id}
 }
 const prevTab=findTab()?.el
 date.value=day;date.dispatchEvent(new Event('input',{bubbles:true}))
 refresh.click()
 const header=day.replaceAll('-','/')+'移轉'
 let activated=null,lastClick=0
 const selectReport=async()=>wait(()=>{
   if(date.value!==day)throw Error('旧 MES 业务日发生变化，请重查')
   const target=findTab()
   if(!target||target.el===prevTab||!text(target.el).includes(header))return false
   if(!visible(target.el)){
    if(activated!==target.el||Date.now()-lastClick>1500){
     activated=target.el;lastClick=Date.now();target.link.click()
    }
    return false
   }
   const tables=many('table',target.el).filter(e=>text(e).includes(header)&&/接收/.test(text(e))&&/撥出|拨出/.test(text(e)))
   if(tables.length>1)throw Error('无法唯一定位'+stage+'移转日表')
   if(!tables.length)return false
   const list=[...new Set(many('td[onclick*="pcInSearch"],td[onclick*="pcOutSearch"]',tables[0]).map(el=>el.closest('tr')))]
   if(!list.length||!list.some(t=>/總計|总计|合計/.test(text(t.cells[0]))))return false
   return {tab:target.el,table:tables[0],list}
 },'旧 MES 未显示所选日期的'+stage+'移转日报 · '+code,18000)
 let {tab,table,list}=await selectReport()
 const signature=items=>JSON.stringify(items.map(cells))
 const original=signature(list)
 async function ensureReport(){
   if(date.value!==day)throw Error('业务日发生变化，请重查')
   if(!table.isConnected||!visible(tab)||!list.every(t=>t.isConnected)){
    progress({note:'正在重新核对'+stage+'日报'})
    const fresh=await selectReport()
    if(signature(fresh.list)!==original)throw Error(stage+'日报数量发生变化，请单独重查旧 MES')
    tab=fresh.tab;table=fresh.table;list=fresh.list
   }
 }
 const total=list.find(t=>/總計|总计|合計/.test(text(t.cells[0])))
 if(!total)throw Error('旧 MES 缺少合计')
 const value=e=>{const n=text(e).replaceAll(',','');if(!/^\d+$/.test(n))throw Error('旧 MES 数量无法识别');return Number(n)}
 const summary=[],rows=[],jobs=[]
 for(const t of list){
  if(t===total||/小計|小计/.test(text(t.cells[0])))continue
  const model=text(t.cells[0]),IN=value(t.cells[1]),OUT=value(t.cells[2])
  if(!model)throw Error('旧 MES 缺少型号')
  summary.push({model,IN,OUT})
  for(const [dir,n,cell] of [['IN',IN,t.cells[1]],['OUT',OUT,t.cells[2]]])if(n)jobs.push({model,dir,n,index:list.indexOf(t)})
 }
 for(const [i,{model,dir,n,index}] of jobs.entries()){
  const label=model+' '+(dir==='IN'?'接收':'拨出')
  progress({note:'旧 MES · '+label+'  '+(i+1)+' / '+jobs.length})
  await ensureReport()
  const tr=list[index],cell=tr.cells[dir==='IN'?1:2]
  if(text(tr.cells[0])!==model||value(cell)!==n)throw Error(label+'数量已变化，请重查')
  const start=rows.length
  const prev=new Set(many('#ListSncodeModal tr'))
  cell.click()
  const dialog=await wait(()=>{
   const e=get('#ListSncodeModal')
   return visible(e)&&many('tr',e).some(t=>!prev.has(t)&&get('td',t))&&e
  },label+' 明细加载超时')
  const header=text(dialog)
  if(!(dir==='IN'?/接收時間|撥交單位/:/撥交時間|轉出時間|接收單位|撥出時間/).test(header))throw Error(label+' 明细方向不符')
  const seen=new Set()
  for(;;){
   const items=many('table tr',dialog).filter(t=>get('td',t)&&visible(t)).map(cells)
   const sig=JSON.stringify(items)
   if(!items.length||seen.has(sig))throw Error(label+' 翻页重复或无明细')
   seen.add(sig)
   for(const a of items){
    if(!/^\d+$/.test(a[0])||!a[1]||a.length<4)throw Error(label+' 明细列不全')
    rows.push({model,dir,sn:a[1],time:a[3],stage,from:dir==='IN'?a[2]:stage,to:dir==='OUT'?a[2]:stage,qty:1,day})
   }
   const next=get('.pagination li.next:not(.disabled) a,button.btn-next:not([disabled])',dialog)
   if(!visible(next))break
   next.click()
   await wait(()=>JSON.stringify(many('table tr',dialog).filter(t=>get('td',t)&&visible(t)).map(cells))!==sig,label+' 翻页失败')
  }
  const actual=rows.length-start
  if(actual!==n)throw Error(label+' 汇总 '+n+' 件，明细 '+actual+' 件')
  const close=get('button.close,[data-dismiss="modal"]',dialog)
  if(!close)throw Error('明细无法关闭')
  close.click()
  await wait(()=>!visible(dialog),label+' 明细未关闭')
 }
 if(!tab.isConnected||!visible(tab)||date.value!==day||findTab()?.el!==tab)throw Error('旧 MES 日报已切换，请重查')
 return {day,stage,scope:code,summary,rows,total:{IN:value(total.cells[1]),OUT:value(total.cells[2])}}
}
