async function routeCard(sn,cur,full=false){
    const f=await waitFor(()=>one('input[placeholder="请输入产品S/N、B/N批次号码查询"]'),18000,'流程卡查询框未就绪');
    const title=()=>[...document.querySelectorAll('h2')].find(e=>visible(e)&&textOf(e)===sn);
    assert(!title(),'流程卡已停留在该条码，请重新查询');
    f.focus();f.value=sn;f.dispatchEvent(new Event('input',{bubbles:true}));await delay(10);
    assert(f.value===sn,'流程卡输入不匹配');
    let btn=assert([...document.querySelectorAll('button')].find(e=>visible(e)&&textOf(e)==='扫码查询/追溯'),'未找到流程卡查询');
    await waitFor(()=>btn.isConnected!==false&&!btn.disabled&&f.value===sn,8000,'流程卡查询按钮未就绪');
    btn.click();
    try{await waitFor(title,20000,'流程卡未显示目标条码 '+sn)}
    catch(err){
        const hint=/VIK/.test(sn)?' · 输入含字母 I，请核对是否为数字 1':'';
        const msg=[...document.querySelectorAll('.el-message,.el-notification')].filter(visible).map(textOf).join(' ').slice(0,100);
        throw Error(err.message+hint+(msg?' · '+msg:''))
    }
    const read=()=>[...document.querySelectorAll('.route-canvas .route-node')].filter(visible).map(e=>e.innerText);
    let fields=[],nodes=[];
    const value=re=>fields.find(([k])=>re.test(k))?.[1]||'';
    const state=()=>document.body.innerText.match(/当前状态：([^\n\t]+)/)?.[1]?.trim()||'';
    const snapshot=()=>JSON.stringify([nodes,value(/^当前工序工位$/),value(/^当前工艺路线$/),value(/^物料编码$/),value(/^(后续工序|下道工序工位)$/),value(/^工单号码$/),value(/^要求模具$/),value(/^计划开始时间$/),value(/^当前位置$/)]);
    let last='',since=0;
    await waitFor(()=>{
        if(!title()||document.querySelector('.el-loading-mask:not([style*="display: none"])')?.getClientRects().length){last='';return false}
        nodes=read();
        fields=[...document.querySelectorAll('dt')].filter(visible).map(el=>[textOf(el),el.nextElementSibling?.innerText.trim()||'']);
        const basic=!cur&&value(/^当前工序工位$/).trim()&&!/^[—-]$/.test(value(/^当前工序工位$/))&&value(/^当前工艺路线$/)&&value(/^工单号码$/);
        if((!nodes.length&&!basic)||!(value(/^当前工序工位$/)||value(/^当前位置$/))){last='';return false}
        const current=snapshot();if(current!==last){last=current;since=performance.now();return false}
        return performance.now()-since>=(nodes.length?32:3500)
    },20000,'流程卡工序或路线未加载完成 '+sn);
    assert(title()&&JSON.stringify(nodes)===JSON.stringify(read()),'流程卡加载未稳定');
    const current=value(/^当前工序工位$/),next=value(/^(后续工序|下道工序工位)$/);
    if(!cur){
        const route=value(/^当前工艺路线$/),status=state();
        if(!nodes.length){
            const process=norm(current.split(' / ')[0]);
            assert(process&&process!=='—','未确认流程卡工序');
            const partial=[process,'待核实','未确认','路线图未读取，完成状态待核实 · '+status+' · '+route+' · 原页后续工序 '+(next||'未显示'),value(/^物料编码$/),value(/^要求模具$/),value(/^工单号码$/),value(/^计划开始时间$/),sn];
            if(full)partial.push(JSON.stringify({route,status,partial:true}));
            return partial;
        }
        const result=[...(current&&current!=='—'?cardSummary(current,next,nodes,route.match(/PROC-\d+/)?.[0]):locationCard(status,value(/^当前位置$/),nodes,next)),value(/^物料编码$/),value(/^要求模具$/),value(/^工单号码$/),value(/^计划开始时间$/),textOf(assert(title(),"流程卡条码改变"))];
        const meta=nextEvidence(result,nodes,{route,status,next,kind:value(/^物料类别$/),spec:value(/^物料规格$/),sale:value(/^销售订单$/),
            transfer:value(/^(实际移转接收工序|移转接收工序|移转目标工序|移转接收站点|目标接收工序)$/),
            repair:value(/^(当前返修工艺路线|当前返工工艺路线|返修任务路线|返修路线编码|返工路线编码)$/),
            repairNext:value(/^(返修下道工序|返工下道工序|返修待执行工序)$/),
            station:value(/^(下道工位|后续工位|下一工位|下道工位名称)$/)});
        if(full)result.push(JSON.stringify(meta));
        return result;
    }
    return matchCard(cur,nodes)
}
