import {reconcile} from './mes-reconcile.mjs'
export const dirs=['IN','OUT']
export const label=d=>d==='IN'?'接收':'拨交'
export const delta=v=>v>0?'+'+v:String(v)
export function localTime(t){
 if(!t)return ''
 if(typeof t==='number'||/^\d{13}$/.test(t)||/T.*(Z|[+-]\d\d:\d\d)$/.test(t)){
  const value=/^\d+$/.test(String(t))?Number(t):Date.parse(t)
  if(!Number.isFinite(value))throw Error('时间无法解析')
  return new Date(value+25200000).toISOString().slice(0,19).replace('T',' ')
 }
 const m=String(t).trim().match(/^(\d{1,4})[-/](\d{1,2})[-/](\d{1,4})[ T](\d{1,2}):(\d\d)(?::(\d\d))?(?:\.\d+)?\s*(AM|PM)?$/i)
 if(!m)throw Error('时间格式无法识别 '+t)
 let [,a,b,c,h,i,s='00',ap]=m
 if(a.length!==4)[a,b,c]=[c,a,b]
 if(ap){if(+h<1||+h>12)throw Error('小时无效');h=+h%12+(/pm/i.test(ap)?12:0)}
 const z=n=>String(n).padStart(2,'0')
 const out=a+'-'+z(b)+'-'+z(c)+' '+z(h)+':'+i+':'+s
 const stamp=Date.parse(out.replace(' ','T')+'Z')
 if(!Number.isFinite(stamp)||new Date(stamp).toISOString().slice(0,19)!==out.replace(' ','T'))throw Error('日期时间无效 '+t)
 return out
}
export const bizDay=ms=>new Date(ms-3600000).toISOString().slice(0,10)
function normalize(row,side,day,stage){
 const old=side==='old'
 if(!row||typeof row!=='object')throw Error('明细为空')
 const r=Array.isArray(row)&&old?{model:row[0],io:row[1],sn:row[2],time:row[3],from:row[1]==0?row[4]:stage,to:row[1]==1?row[4]:stage}:row
 if(r.day!=null&&r.day!==day||r.stage!=null&&r.stage!==stage)throw Error('混入其他业务日或工段')
 const dir=r.dir??({'0':'IN','1':'OUT'})[r.io]
 if(!dirs.includes(dir)||typeof r.sn!=='string'||!r.sn.trim())throw Error('缺少条码或收拨方向')
 if(!old&&(r.ok===false||r.rev===true||r.ex===true))throw Error('含看板未确认有效的记录 '+r.sn)
 const model=String(old?r.model??'':r.model??r.rc??r.m??'').trim()||(old?'旧 MES 型号为空':'编码规则未维护')
 const when=old?r.time:dir==='IN'?(r.r??r.time):(r.tr??r.time)
 const time=localTime(when)
 if(!old){
  if(!time)throw Error('缺少新 MES 实际'+label(dir)+'时间 '+r.sn)
  if(bizDay(Date.parse(time.replace(' ','T')+'+07:00'))!==day)throw Error('新 MES 明细超出业务日 '+r.sn+' '+time)
  if(r.io!=null&&r.qty==null)throw Error('看板明细缺少数量 '+r.sn)
 }
 return {day,stage,dir,sn:r.sn.trim(),model,ruleNote:String(r.rule_note||''),qty:r.qty??1,time,wo:String(r.wo??''),from:String(r.from??r.f??''),to:String(r.to??r.p??''),id:r.id,status:r.status??r.st??'',received:!old&&dir==='OUT'&&r.r?localTime(r.r):''}
}
export function verify(source,side,day,stage='胶合'){
 if(source?.stage!=null&&source.stage!==stage)throw Error('工段不符')
 const name=side==='old'?'旧 MES':'新 MES'
 if(source?.day!==day||!Array.isArray(source.rows)||source.complete===false)throw Error(name+' 业务日不符或取数不完整')
 const rows=source.rows.map(r=>normalize(r,side,day,stage))
 const sums=reconcile({day,stage,oldRows:side==='old'?rows:[],newRows:side==='new'?rows:[]})
 const q=x=>{if(!Number.isSafeInteger(x)||x<0)throw Error(name+' 缺少非负整数合计');return x}
 const total=source.total
 for(const d of dirs){
  const got=sums.totals[d][side],want=q(total?.[d])
  if(got!==want)throw Error(name+' '+label(d)+'合计 '+want+'，明细 '+got+'，相差 '+delta(got-want))
 }
 if(!Array.isArray(source.summary))throw Error(name+' 缺少按型号汇总')
 const map=new Map()
 for(const item of source.summary){
  const m=String(item.model??'').trim()||(side==='new'?'编码规则未维护':'旧 MES 型号为空')
  if(map.has(m))throw Error('汇总型号重复 '+m)
  map.set(m,{IN:q(item.IN),OUT:q(item.OUT)})
 }
 for(const m of sums.models){
  for(const d of dirs){
   const actual=m[d][side],expected=map.get(m.model)?.[d]
   if(actual!==expected)throw Error(name+' '+m.model+' '+label(d)+' 汇总 '+(expected??'缺失')+'，明细 '+actual)
  }
  map.delete(m.model)
 }
 for(const [m,v] of map)if(v.IN||v.OUT)throw Error(name+' '+m+' 缺少明细')
 return {day,stage,rows,total,summary:source.summary}
}
export function compare(day,old,modern,stage='胶合'){
 if([old,modern].some(x=>(x.stage!=null&&x.stage!==stage)||(x.day!=null&&x.day!==day)))throw Error('两套系统业务日或工段不符')
 return reconcile({day,stage,oldRows:old.rows,newRows:modern.rows})
}
const plain=s=>String(s||'').replaceAll('膠','胶').replaceAll('補','补').replaceAll('預','预').replaceAll('塗','涂').replaceAll('裝','装').replace(/[（(A-Za-z].*/,'').replace(/[-\s－]/g,'').replace(/(接收|移转|移轉|拨交|撥交)$/,'').trim()
export function reason(r,h){
 if(r.kind==='same')return r.repeated?'数量配平，需核对轮次':'两边一致'
 if(r.kind==='differentModel')return '同码异名，旧 '+r.old.model+' → 新 '+r.new.model
 if(r.repeated)return '多次收拨，待核实移转轮次'
 if(r.kind==='onlyOld')return '仅旧 MES 有记录，核对新 MES 相邻业务日、单据状态及工序'
 if(!h?.moves?.length)return h?.current?'旧 MES 当前在'+plain(h.current)+'，原因待核实':'仅新 MES 有记录，原因待核实'
 const stage=r.new.stage||'胶合'
 const moves=h.moves.filter(x=>x.length>=5).map(([from,to,state,out,into])=>({from:plain(from),to:plain(to),state,out:localTime(out),into:localTime(into)}))
 if(r.dir==='IN'){
  const inbound=moves.filter(t=>t.to===stage&&t.from&&t.from!==stage&&t.state==='Y'&&t.into?.startsWith(r.new.day)&&t.out&&t.out.slice(0,10)<r.new.day)
  if(inbound.length===1){
   const t=inbound[0],d=t.out.slice(0,10)
   return (h.verifiedDay===d?'已核对旧日报，跨日接收':'可能跨日，待核对旧日报')+' · '+t.from+'转出 '+t.out+'，'+stage+'接收 '+t.into
  }
 }else{
  const target=plain(r.new.to)
  const returns=moves.filter(t=>t.from===target&&t.to===stage&&t.state==='N'&&!t.into)
  const repair=h.checks?.some(a=>plain(a[0])===target&&a[1].includes('返修'))
  if(returns.length===1&&repair&&target&&target!==stage)return '旧 MES '+target+'返修退回待'+stage+'接收，新 MES 已拨交'+target+(r.new.received?'并接收':'')
  const other=moves.filter(t=>t.from===stage&&t.out.startsWith(r.new.day)&&t.to&&target&&target!==t.to&&!/^\d+$/.test(target))
  if(other.length===1)return '去向不同，旧 MES 至'+other[0].to+'，新 MES 至'+target
 }
 const prior=moves.filter(t=>(r.dir==='IN'?t.to:t.from)===stage&&t.out&&t.out.slice(0,10)<r.new.day)
 if(prior.length)return '旧 MES 历史有记录，待核实轮次 · '+[...new Set(prior.map(t=>t.out.slice(0,10)))].join('、')
 return '仅新 MES 当日有记录，原因待核实'
}
export function describe(r,hist){
 try{return reason(r,hist.get(r.sn))}catch{return '历史时间格式异常，请核对原始流水'}
}
export function sheets(result,hist){
 const row=r=>[r.sn,label(r.dir),r.qty,r.old?.model||'',r.new?.model||'',r.old?.wo||'',r.new?.wo||'',r.old?.time||'',r.new?.time||'',r.old?.from||'',r.old?.to||'',r.new?.from||'',r.new?.to||'',r.new?.received||'',[describe(r,hist),r.new?.ruleNote].filter(Boolean).join(' · '),r.repeated?'是':'否']
 const headers=['条码','方向','件数','旧型号','新型号','旧工单','新工单','旧时间','新时间','旧来源','旧去向','新来源','新去向','新下站接收时间','核对说明','多轮']
 return [
 {title:'收拨合计',rows:[['业务日','工段','方向','旧 MES','新 MES','差额','同码同型号','同码异名','仅新','仅旧'],...dirs.map(d=>{const a=result.totals[d];return [result.day,result.stage,label(d),a.old,a.new,a.delta,a.same,a.differentModel,a.onlyNew,a.onlyOld]})]},
 issueSheet(result,hist),
 {title:'型号汇总',rows:[['型号','旧接收','新接收','接收差额','旧拨出','新拨交','拨交差额','接收仅新','接收仅旧','拨交仅新','拨交仅旧','同码换入','同码换出'],...result.models.map(({model,IN:a,OUT:b})=>[model,a.old,a.new,a.delta,b.old,b.new,b.delta,a.onlyNew,a.onlyOld,b.onlyNew,b.onlyOld,a.movedIn+b.movedIn,a.movedOut+b.movedOut])]},
 ...[['单边明细',result.unmatched],['同码异名',result.differentModel],['全部配对',result.details]].map(([title,data])=>({title,rows:[headers,...data.map(row)]})),
 {title:'旧系统流水',rows:[['条码','当前工段','转出工段','接收工段','是否接收','转出时间','接收时间','返修证据'],...[...hist.values()].flatMap(x=>(x.moves.length?x.moves:[[]]).map(a=>[x.sn,x.current,...Array.from({length:5},(_,i)=>a[i]||''),x.checks?.map(c=>c.join(' ')).join(' / ')||'']))]}
 ]
}
// Aggregate the already reconciled quantities. A split pairing may reference
// the same source row multiple times, so sum the allocated quantity only.
export const issueTypes={onlyNew:'仅新 MES 有',onlyOld:'仅旧 MES 有',qty:'件数不同',model:'型号不同'}
export function byBarcode(report){
 const keys=new Map()
 for(const pair of report.details){
  const key=JSON.stringify([pair.sn,pair.dir])
  if(!keys.has(key))keys.set(key,{key,sn:pair.sn,dir:pair.dir,old:[],new:[],a:0,b:0,pairs:[],flags:[]})
  const group=keys.get(key)
  group.pairs.push(pair)
  if(pair.old){group.a+=pair.qty;if(!group.old.includes(pair.old))group.old.push(pair.old)}
  if(pair.new){group.b+=pair.qty;if(!group.new.includes(pair.new))group.new.push(pair.new)}
 }
 const list=[...keys.values()]
 for(const g of list){
  if(!g.a)g.flags.push('onlyNew')
  else if(!g.b)g.flags.push('onlyOld')
  else if(g.a!==g.b)g.flags.push('qty')
  if(g.pairs.some(p=>p.kind==='differentModel'))g.flags.push('model')
  g.issues=g.flags.map(k=>issueTypes[k]).join('、')||'一致'
  g.delta=g.b-g.a
  g.multi=g.old.length>1||g.new.length>1
  g.models=[...new Set([...g.old,...g.new].map(r=>r.model))]
  g.lookup=[g.sn,...g.models,...g.old.map(r=>r.wo),...g.new.map(r=>r.wo)].filter(Boolean).map(s=>s.toUpperCase())
 }
 return list.sort((a,b)=>Number(!!b.flags.length)-Number(!!a.flags.length)||a.dir.localeCompare(b.dir)||Math.abs(b.delta)-Math.abs(a.delta)||a.sn.localeCompare(b.sn))
}
export function filterGroups(list,dir='',kind='',search=''){
 const q=search.trim().toUpperCase()
 return list.filter(g=>(!dir||g.dir===dir)&&(!kind||g.flags.includes(kind))&&(!q||g.lookup.some(s=>s.includes(q))))
}
export function finding(g,hist){
 const diff=g.pairs.find(p=>p.kind!=='same')
 if(!diff)return g.multi?'件数和型号一致，多次收拨可查看各轮时间':'件数和型号一致'
 if(g.flags.includes('qty'))return (g.delta>0?'新':'旧')+' MES 多 '+Math.abs(g.delta)+' 件，请核对每次'+label(g.dir)+'的时间和数量'
 if(g.flags.includes('model'))return g.new.some(x=>x.model==='编码规则未维护')?'新 MES 未确认型号，请核对条码生成规则和物料等级':'同一条码在两边归入不同型号，请核对型号和物料'
 if(diff.kind==='onlyOld')return '新 MES 当日未匹配到'+label(g.dir)+'，请核对相邻业务日、工序和撤销记录'
 if(hist.has(g.sn))return describe(diff,hist)
 return '旧 MES 当日未匹配到'+label(g.dir)+'，可追溯旧系统流水核对跨日或返修'
}
export function issueSheet(report,hist){
 const join=(rs,k)=>[...new Set(rs.map(r=>r[k]).filter(Boolean))].join(' / ')
 return {title:'差异条码',rows:[['条码','方向','差异类型','旧件数','新件数','新减旧','旧型号','新型号','旧时间','新时间','旧工单','新工单','核对提示','业务日','工段'],
 ...byBarcode(report).filter(g=>g.flags.length).map(g=>[g.sn,label(g.dir),g.issues,g.a,g.b,g.delta,
 join(g.old,'model'),join(g.new,'model'),join(g.old,'time'),join(g.new,'time'),join(g.old,'wo'),join(g.new,'wo'),finding(g,hist),report.day,report.stage])]}
}
