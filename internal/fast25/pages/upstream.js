function nextEvidence(a,nodes,m){
    const useful=s=>s&&!uncertain(s)&&s!=='-';
    const parts=nodes.map(x=>x.split(/\n+/).map(s=>s.trim()).filter(Boolean));
    const end=parts.at(-1);
    const final=a[1]==='是'&&end?.at(-1)==='已完成'&&parts.every((p,i)=>Number(p[0])===i+1)
        &&norm(end.slice(end[1]==='可选'?2:1,-1).join(''))===a[0];
    m.source='当前路线';
    if(useful(m.repairNext)){
        a[2]=norm(m.repairNext.split(' / ')[0]);m.source='返修任务'
    }else if(useful(m.repair)&&!m.route.includes(m.repair.split(' / ')[0])){
        a[2]='返修路线待核实';m.source='返修路线';m.action='repair'
    }else if(/返修|返工/.test(m.route+' '+m.status)){
        m.source='返修路线';
        if(uncertain(a[2]))a[2]='返修后续待核实'
    }else if(useful(m.transfer)){
        a[2]=norm(m.transfer.split(' / ')[0]);m.source='实际移转'
    }else if(useful(m.next)&&/接收|接收站/.test(m.next)&&norm(m.next.split(' / ')[0])!==a[0]){
        a[2]=norm(m.next.split(' / ')[0]);m.source='流程卡接收'
    }else if((final||(a[1]==='是'&&a[2]==='跨段路线待核实'))&&uncertain(a[2])&&a[2]!=='路线节点待核实'){
        m.action='ascend';m.source='跨工段反查';if(a[2]==='跨段路线待核实')a[2]='上阶工序待确认'
    }
    if(!useful(m.station))m.station='';
    if(m.action==='ascend'&&m.status&&/报废|作废|取消|暂停|冻结/.test(m.status)){
        m.action='';m.source='异常状态';a[2]='异常状态待核实'
    }
    if(!m.station&&useful(m.next)&&norm(m.next.split(' / ')[0])===norm(a[2])&&!m.action)
        m.station=m.next.split(' / ')[1]||'';
    if(m.action||m.source==='返修任务'||m.source==='实际移转')m.station=(m.action?'':(m.source==='返修任务'?m.repairNext:m.transfer).split(' / ')[1])||'';
    if(m.source!=='当前路线')a[3]+=' · '+m.source+' · '+a[2];
    return m
}
function firstRouteNodes(start,edges,boxes){
    const out=edges.filter(([x,y])=>Math.abs(Math.hypot(x-start.x,y-start.y)-start.r)<=3);
    assert(out.length,'未识别从开始节点发出的连线');
    return out.map(([, ,x,y])=>{
        const targets=boxes.filter(b=>x>=b.x-3&&x<=b.x+b.w+3&&y>=b.y-3&&y<=b.y+b.h+3);
        assert(targets.length===1,'首道工序连线目标不唯一');
        return targets[0].label
    })
}
function routePreview(d){
    const list=[...d.querySelectorAll('.lf-node')].filter(visible);
    const start=assert(list.find(e=>e.querySelector('text')?.textContent.trim()==='开始')?.querySelector('circle'),'缺少路线开始节点');
    const num=(e,k)=>Number(e.getAttribute(k));
    const edges=[...d.querySelectorAll('.lf-edge polyline[marker-end]')].filter(visible).map(el=>{
        let xy=el.getAttribute('points').trim().split(/[\s,]+/).map(Number);
        return [xy[0],xy[1],...xy.slice(-2)]
    });
    const boxes=list.filter(n=>n.querySelector('foreignObject div[title]')&&n.querySelector('rect')).map(n=>{
        const r=n.querySelector('rect');
        return {x:num(r,'x'),y:num(r,'y'),w:num(r,'width'),h:num(r,'height'),label:n.querySelector('foreignObject div[title]').title}
    });
    const labels=firstRouteNodes({x:num(start,'cx'),y:num(start,'cy'),r:num(start,'r')},edges,boxes);
    const resolve=name=>{
        const options=[...d.querySelectorAll('.node-label')].filter(visible).map(e=>textOf(e)).filter(s=>s.replace(/[（(][^()（）]+[）)]$/,'').trim()===name);
        const codes=[...new Set(options.map(s=>s.match(/[（(]([^()（）]+)[）)]$/)?.[1]).filter(Boolean))];
        assert(codes.length===1,'预览路线中工序编码不唯一 '+name);
        return {name,code:codes[0]}
    };
    return {steps:labels.map(resolve),all:boxes.map(b=>resolve(b.label))}
}
const upAll=(s,r=document)=>[...r.querySelectorAll(s)].filter(visible);
const upDialog=()=>upAll('[role=dialog]').at(-1);
const upCells=r=>upAll('tbody tr',r).map(t=>upAll('td',t).map(textOf));
function upDescriptions(d){
    return Object.fromEntries(upAll('.el-descriptions__label',d).map(e=>[textOf(e),e.nextElementSibling?textOf(e.nextElementSibling):'']))
}
const pendingGrid=()=>upAll('.vxe-loading,.vxe-table.is--loading,.el-loading-mask').length>0;
function gridHeading(h){return textOf(h).replace(/\s+/g,'').replace(/^\*/,'').replace(/[：:]$/,'')}
function listRows(root,key){
    const table=upAll('.vxe-table--main-wrapper',root).find(e=>upAll('th',e).some(h=>textOf(h)===key));
    if(!table)return [];
    const map=new Map(upAll('th[colid]',table).map(e=>[e.getAttribute('colid'),gridHeading(e)]));
    return upAll('tbody tr',table).map(t=>Object.fromEntries(upAll('td[colid]',t).map(e=>[map.get(e.getAttribute('colid')),textOf(e)]))).filter(r=>r[key])
}
async function upGrid(root,key,value){
    const head=()=>{const a=upAll('th',root).filter(e=>gridHeading(e)===key);return value?a.map(x=>x.querySelector('input')).find(visible):a[0]};
    const loading=()=>upAll('.vxe-loading,.vxe-table.is--loading,.el-loading-mask',root).length>0;
    const describe=()=>[root===document?'主表':'选择框',head()?'表头就绪':'未找到筛选列',loading()?'加载中':'已停止加载',listRows(root,key).length+' 行'].join(' · ');
    await waitFor(()=>head()&&!loading()&&(value||upAll('.vxe-table--main-wrapper tbody tr',root).length||textOf(root.body||root).includes('暂无数据')),16000,key+' 列表未就绪').catch(err=>{throw Error(err.message+' · '+describe())});
    const f=head(),previous=listRows(root,key);
    const total=()=>{const m=[...textOf(root.body||root).matchAll(/共\s*([\d,]+)\s*条记录/g)];return m.length===1?Number(m[0][1].replace(/,/g,'')):-1};
    let busy=false;
    if(value){
        f.focus();f.value=value;f.dispatchEvent(new Event('input',{bubbles:true}));await delay(22);
        f.dispatchEvent(new Event('change',{bubbles:true}));
        for(const type of ['keydown','keyup'])f.dispatchEvent(new KeyboardEvent(type,{key:'Enter',code:'Enter',keyCode:13,which:13,bubbles:true}));
        f.blur()
    }
    let last='',since=0;
    await waitFor(()=>{
        if(loading()){busy=true;last='';return false}
        if(value&&head()?.value.trim()!==value)return false;
        const n=total(),data=listRows(root,key);
        if(n<0||n&&!data.length||!n&&data.length)return false;
        if(value&&!busy&&JSON.stringify(previous)===JSON.stringify(data))return false;
        if(value&&data.some(r=>!r[key].toUpperCase().includes(value.toUpperCase())))return false;
        const now=JSON.stringify([data,n]);if(last!==now){last=now;since=performance.now();return false}
        return performance.now()-since>=(n>0&&(busy||!value)?65:350)
    },15000).catch(()=>{throw Error('未确认列表刷新 · '+key+' '+(value||'')+' · '+total()+' 条 · '+describe())});
    const n=total(),data=listRows(root,key);
    assert(n===data.length,'列表含分页或尚未完整显示，不能判定唯一 · '+key+' '+(value||'')+' · 已读 '+data.length+'/'+n+' · '+data.slice(0,8).map(x=>x['工单号']||x[key]).join('、'));
    return data
}
async function closeRead(d){
    const b=upAll('button',d).find(x=>/^(关闭|取消|退出返回)$/.test(textOf(x).replace(/\s/g,'')))||
        upAll('header svg[data-icon="ep:close"]',d)[0]?.closest('i');
    assert(b,'未识别详情关闭按钮').click();
    await waitFor(()=>!visible(d)||!d.isConnected,6500,'上一条详情未关闭');
    await waitFor(()=>!upDialog(),4000,'上一条详情弹窗仍存在')
}
async function upView(key,id){
    const cells=upAll('td').filter(e=>textOf(e)===id&&e.closest('.vxe-table--main-wrapper'));
    assert(cells.length===1,'未找到唯一数据行 '+id);
    if(key==='工单号'){
        const checked=()=>upAll('.vxe-table--main-wrapper tbody tr.row--checked');
        const selected=()=>checked().length===1&&upAll('td',checked()[0]).some(c=>textOf(c)===id);
        if(!selected()){
            for(const old of checked()){
                const cell=upAll('td',old).find(c=>textOf(c));
                assert(cell,'未能定位上一工单的选择行').click();
            }
            await waitFor(()=>checked().length===0,1300);
            cells[0].click();
            await waitFor(selected,1800).catch(()=>{throw Error('未能唯一选择工单 '+id)})
        }
    }else cells[0].click();
    (await waitFor(()=>buttons('查看'),12000,key+' 查看按钮未就绪 '+id)).click();
    const d=await waitFor(()=>upDialog()&&upDescriptions(upDialog())[key]===id&&upDialog(),16000)
        .catch(()=>{throw Error('详情与查询条件未匹配 '+key+' '+id)});
    await waitFor(()=>!pendingGrid()&&visible(d)&&upDescriptions(d)[key]===id&&(key!=='工序编码'||upDescriptions(d)['工序状态']),14000,key+' 详情未加载完成 '+id);return d
}
async function readParents(child){
    const f=await waitFor(()=>one('input[placeholder="请选择BOM"]'),12000);
    f.click();
    const popup=await waitFor(()=>{
        for(const d of upAll('[role=dialog],.el-dialog')){
            const roots=[d,...upAll('iframe',d).map(e=>e.contentDocument).filter(Boolean)];
            for(const root of roots)if(upAll('th',root).some(h=>gridHeading(h)==='物料编码'&&h.querySelector('input')))return root;
        }
        return false
    },12000,'BOM 选择表未加载');
    const choices=(await upGrid(popup,'物料编码',child)).filter(x=>x['物料编码']===child);
    assert(choices.length===1,'子件的 BOM 记录为 '+choices.length+' 条，不能确定上级 · '+child+' '+choices.map(x=>x['bom编码']).join('、'));
    const code=choices[0]['bom编码']||choices[0]['BOM编码'];
    const index=listRows(popup,'物料编码').findIndex(x=>x['物料编码']===child);
    const picks=upAll('button',popup).filter(e=>textOf(e)==='选择');
    assert(code&&picks.length===listRows(popup,'物料编码').length&&picks[index],'无法匹配子件选择行');picks[index].click();
    const parents=await waitFor(()=>!upDialog()&&f.value.split(' - ')[0]===code&&upCells(document).some(a=>a.includes(child))&&buttons('查看上级'),9000);
    parents.click();
    const d=await waitFor(()=>upDialog()&&textOf(upDialog()).includes('上级BOM')&&upCells(upDialog()).some(a=>a.includes(child))&&upDialog(),8500);
    const data=await upGrid(d,'父件物料编码','');
    assert(upCells(d).some(r=>r.some((x,i)=>x==='物料编码'&&r[i+1]===child)),'上级弹窗的子件不匹配');
    return data.map(x=>({material:x['父件物料编码'],name:x['父件物料名称'],bom:x['BOM编码'],version:x['版本']}))
}
function released(status,issued,erp){
    return issued==='已下达'&&/^(待生产|生产中|已下达|进行中|已开工|部分完工|未开工|生产执行中)$/.test(status)&&!/^(?:已?(结案|关闭|完工)|是|Y)$/.test(erp)
}
async function readOrders(parent){
    const rows=(await upGrid(document,'物料编码',parent)).filter(x=>x['物料编码']===parent);
    const orders=[];
    for(const x of rows){
        const id=x['工单号'];
        assert(id&&x['工单状态']&&x['下达状态'],'工单状态列未加载完整');
        if(!released(x['工单状态'],x['下达状态'],x['ERP端结案状态'])){
            if(x['下达状态']==='已下达'&&x['工单状态']!=='已完成'&&!/完工|取消|关闭|结案|作废|终止/.test(x['工单状态']+x['ERP端结案状态']))throw Error('工单状态待确认 '+id+' '+x['工单状态']);
            continue
        }
        const d=await upView('工单号',id);
        await waitFor(()=>/bom明细/i.test(textOf(d))&&textOf(d).includes('工单变更记录')&&!pendingGrid(),8000);
        const v=upDescriptions(d);
        assert(v['物料编码']===parent&&released(v['工单状态'],v['下达状态'],v['ERP端结案状态'])&&/^(--?||—)$/.test(v['关闭时间']),'工单明细状态需复核 '+id);
        const inputs=await waitFor(()=>{
            const header=upAll('table',d).find(t=>/物料编码/.test(textOf(t))&&/基础用量/.test(textOf(t)));
            if(!header||pendingGrid())return;
            const detail=header.closest('.el-table,.vxe-table')||header;
            const cells=upCells(detail);
            const titles=cells.find(c=>c.includes('物料编码')&&c.includes('基础用量'));
            const code=titles?.findIndex(t=>/^(投料|接收|用料)?工序编码$/.test(t))??-1;
            const name=titles?.findIndex(t=>/^(投料|接收|用料)?工序名称$/.test(t))??-1;
            const rows=cells.filter(c=>/^\d+$/.test(c[0])&&c[1]).map(c=>({material:c[1],code:c[code],name:c[name]}));
            return rows.length&&rows;
        },5000).catch(()=>{throw Error('工单 BOM 未返回子件 '+id+' · '+upAll('table',d).filter(t=>textOf(t).includes('基础用量')).map(t=>t.parentNode.className))});
        orders.push({id,material:parent,name:v['物料名称'],route:x['工艺路线编码']||v['工艺路线'],routeName:v['工艺路线'],sale:v['销售订单'],origin:v['来源单号'],spec:v['物料规格'],inputs,parts:inputs.map(i=>i.material)});
        await closeRead(d)
    }
    return {orders,count:rows.length}
}
async function readRoute(key){
    const field=/^[A-Za-z0-9_.-]+$/.test(key)?'路线编码':'路线名称';
    const matches=(await upGrid(document,field,key)).filter(x=>x[field]===key);
    assert(matches.length===1,'路线未唯一匹配 '+key+' · '+matches.map(x=>x['路线编码']).join('、'));
    const code=matches[0]['路线编码'];
    const d=await upView('路线编码',code),v=upDescriptions(d);
    const now=new Date(),today=[now.getFullYear(),String(now.getMonth()+1).padStart(2,'0'),String(now.getDate()).padStart(2,'0')].join('-');
    assert(v['发布状态']==='已发布'&&v['路线状态']==='正常'&&(!/^\d{4}-/.test(v['生效日期'])||v['生效日期']<=today)&&(!/^\d{4}-/.test(v['失效日期'])||v['失效日期']>=today),'非有效发布路线 '+code);
    await closeRead(d);
    (await waitFor(()=>buttons('预览路线'))).click();
    const preview=await waitFor(()=>upDialog()&&upAll('.lf-node foreignObject div[title]',upDialog()).length&&upAll('.node-label',upDialog()).length&&upAll('.lf-edge',upDialog()).length&&upDialog(),10000);
    await waitFor(()=>upAll('.lf-node',preview).some(x=>x.querySelector('text')?.textContent.trim()==='开始')&&!pendingGrid(),4000);
    await delay(65);
    return {code,name:v['路线名称'],...routePreview(preview)}
}
async function readUpstream(mode,p){
    const id=p.key;
    assert(typeof id==='string'&&id.trim()&&id.length<=200&&!/[\r\n]/.test(id),'缺少反查条件');
    if(upDialog()){
        assert(/^(上级BOM|工艺路线定义-预览路线|查看)/.test(textOf(upDialog())),'反查页面仍有未识别弹窗');
        await closeRead(upDialog())
    }
    if(mode==='parents'&&one('input[placeholder="请选择BOM"]')?.value){
        assert(buttons('重置'),'无法重置 BOM 查询').click();
        await waitFor(()=>one('input[placeholder="请选择BOM"]')?.value===''&&!pendingGrid(),4000)
    }
    if(mode==='parents')return readParents(id);
    if(mode==='orders')return readOrders(id);
    if(mode==='route')return readRoute(id);
    const station=mode==='workplace',field=station?(p.byName?'工序名称':'工序编码'):'物料编码';
    const rows=(await upGrid(document,field,id)).filter(x=>p.byName?norm(x[field])===norm(id):x[field]===id);
    assert(rows.length===1,'未唯一匹配 '+field+' '+id);
    const key=station?'工序编码':'物料编码',code=rows[0][key];
    const d=await upView(key,code),v=upDescriptions(d);
    if(station){
        assert(v['工序状态']==='正常','工序非正常状态 '+id);
        return {code,name:v['工序名称'],station:v['默认工位名称'],center:v['默认工作中心']}
    }
    assert(v['物料状态']==='正常','上阶物料未启用 '+id);
    return {spec:v['物料规格'],route:v['工艺路线'],name:v['物料名称']}
}
