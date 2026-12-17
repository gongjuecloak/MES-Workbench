async function routeCard(sn,cur,full=false){
    const f=await waitFor(()=>one('input[placeholder="请输入产品S/N、B/N批次号码查询"]'),13000);
    const title=()=>[...document.querySelectorAll('h2')].find(e=>visible(e)&&textOf(e)===sn);
    assert(!title(),'流程卡已停留在该条码，请重新查询');
    f.focus();f.value=sn;f.dispatchEvent(new Event('input',{bubbles:true}));await delay(10);
    assert(f.value===sn,'流程卡输入不匹配');
    let btn=assert([...document.querySelectorAll('button')].find(e=>visible(e)&&textOf(e)==='扫码查询/追溯'),'未找到流程卡查询');
    btn.click();await waitFor(title,12000);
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
        if(!nodes.length||!(value(/^当前工序工位$/)||value(/^当前位置$/))){last='';return false}
        const current=snapshot();if(current!==last){last=current;since=performance.now();return false}
        return performance.now()-since>=32
    },12000);
    assert(title()&&JSON.stringify(nodes)===JSON.stringify(read()),'流程卡加载未稳定');
    const current=value(/^当前工序工位$/),next=value(/^(后续工序|下道工序工位)$/);
    if(!cur){
        const route=value(/^当前工艺路线$/),status=state();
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
