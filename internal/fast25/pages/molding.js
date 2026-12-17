async function lookup(code,required){
    const wrap=await waitFor(()=>[...document.querySelectorAll('.vxe-table--main-wrapper')].find(e=>visible(e)&&textOf(e).includes('模具编码')&&textOf(e).includes('关系状态')),12000);
    const cols=[...wrap.querySelectorAll('th[colid]')],names=new Map(cols.map(c=>[c.getAttribute('colid'),textOf(c).split(/\s/)[0]]));
    const field=assert(cols.find(c=>textOf(c)==='物料编码')?.querySelector('input'),'缺少物料筛选');
    assert(/^[A-Z0-9._-]{5,60}$/.test(code),'流程卡物料编码缺失');
    const clean=s=>String(s||'').replace(/[\u200b-\u200d\ufeff]/g,'').trim();
    const rows=()=>{
        const table=[...document.querySelectorAll('.vxe-table--main-wrapper')].find(e=>visible(e)&&textOf(e).includes('模具编码')&&textOf(e).includes('关系状态'));
        if(!table)return [];
        const heads=[...table.querySelectorAll('th[colid]')];
        const keys=heads.map(h=>clean((h.querySelector('.vxe-table-header-filter__title')||h).textContent));
        const map=new Map(heads.map((h,i)=>[h.getAttribute('colid'),keys[i]]));
        return [...table.querySelectorAll('tbody tr')].filter(tr=>tr.cells.length>2&&visible(tr)).map(tr=>Object.fromEntries([...tr.cells].map((c,i)=>[map.get(c.getAttribute('colid'))||(keys.length===tr.cells.length?keys[i]:''),clean(c.textContent)])))
    };
    const busy=()=>[...document.querySelectorAll('.vxe-table.is--loading,.vxe-loading,.el-loading-mask')].some(visible);
    await waitFor(()=>!busy(),10000);
    field.focus();field.value=code;field.dispatchEvent(new Event('input',{bubbles:true}));await delay(120);
    for(let type of ['keydown','keyup'])field.dispatchEvent(new KeyboardEvent(type,{key:'Enter',code:'Enter',keyCode:13,which:13,bubbles:true}));
    field.dispatchEvent(new Event('change',{bubbles:true}));field.blur();
    let prev='',hits=[],loaded=false,since=performance.now(),start=since;
    const complete=await waitFor(()=>{
        const now=performance.now();
        if(busy()){loaded=true;prev='';return false}
        if(!field.isConnected||field.value.trim()!==code||now-start<300)return false;
        const data=rows();hits=data.filter(r=>r['物料编码']===code);
        const noRows=!data.length&&loaded&&zeroMatches(textOf(document.body));
        const sig=JSON.stringify([hits,noRows]);
        if(sig!==prev){prev=sig;since=now;return false}
        if(noRows&&now-since>=300)return 'empty';
        return now-since>=100&&hits.length&&hits.every(r=>r['关系状态']&&r['模具编码'])
    },13000).catch(()=>{
        const data=rows(),codes=[...new Set(data.map(r=>r['物料编码']).filter(Boolean))];
        throw Error(code+' · '+(!data.length?'未读到表格数据行':!codes.length?'物料编码列读取失败':hits.length?'命中 '+hits.length+' 行，模具编码、状态或加载进度未确认':'筛选后未匹配，页面料号 '+codes.slice(0,4).join('、'))+' · 页面共读到 '+data.length+' 行')
    });
    if(complete==='empty')throw Error('[无模具关系] 物料 '+code+' · MES 已刷新，共 0 条记录，未扫产品');
    let a=hits.filter(r=>r['关系状态']==='正常'&&r['模具编码']).map(r=>[r['模具名称'],r['模具编码']]);
    assert(a.length,'料号 '+code+' 的关系状态为 '+hits.map(r=>r['关系状态']).join('、'));
    return a
}
function zeroMatches(text){
    const totals=text.match(/共\s*[\d,]+\s*条记录/g)||[];
    return totals.length===1&&/^共\s*0\s*条记录$/.test(totals[0])&&text.includes('暂无数据')
}
function candidates(code,required,rows){
    const matching=rows.filter(([name,id])=>required===name||required===id);
    let ids=[...new Set((required&&required!=='—'?matching:rows).map(r=>r[1]))];
    assert(ids.length>0&&ids.every(id=>/^[A-Z0-9][A-Z0-9._-]+$/i.test(id)),'物料 '+code+' 未匹配指定模具 '+required+'。'+JSON.stringify(rows));
    return [JSON.stringify(ids),code+' · 流程卡要求 '+required+' · 正常关系 '+JSON.stringify(rows)]
}
async function relation(code,required){
    return candidates(code,required,await lookup(code,required))
}
async function moldCheck(sn,code){
    assert(location.pathname===molding,'成型报工页面不匹配');
    if(!one('[role=dialog]')){
        let b=await waitFor(()=>[...document.querySelectorAll('button,span,div')].reverse().find(e=>visible(e)&&textOf(e)==='成型台关联'),15000);
        b.click()
    }
    const d=await waitFor(()=>one('[role=dialog]'));
    const sel=await waitFor(()=>one('.el-select',d));
    await selectItem(sel,s=>norm(s)==='入模成型');
    await waitFor(()=>textOf(d).includes('扫描模具')&&textOf(d).includes('待扫码')&&!textOf(d).includes('当前操作：待选择工序'));
    await waitFor(()=>[...d.querySelectorAll("input")].some(e=>visible(e)&&!e.disabled&&/扫描模具|扫描员工/.test(e.placeholder)),10000);
    const staff=textOf(d).split('责任人员 今日数量 本月数量').at(-1).split('关联进度')[0];
    assert(staff.includes('暂无数据')||staffOk(staff),'责任人不匹配');
    const row=failed(sn,'');
    await probe(row,'current','入模成型',employee.id,code,()=>false);
    return [row[6]?'否':'是',row[6]||'模具 '+code+' 和产品扫码通过，未扫成型台',row[10]]
}
