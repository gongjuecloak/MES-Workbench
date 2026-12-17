async function routeCard(sn,cur){
    const f=await waitFor(()=>one('input[placeholder="请输入产品S/N、B/N批次号码查询"]'),13000);
    const title=()=>[...document.querySelectorAll('h2')].find(e=>visible(e)&&textOf(e)===sn);
    assert(!title(),'流程卡已停留在该条码，请重新查询');
    f.focus();f.value=sn;f.dispatchEvent(new Event('input',{bubbles:true}));await delay(10);
    assert(f.value===sn,'流程卡输入不匹配');
    let btn=assert([...document.querySelectorAll('button')].find(e=>visible(e)&&textOf(e)==='扫码查询/追溯'),'未找到流程卡查询');
    btn.click();await waitFor(title,12000);
    const read=()=>[...document.querySelectorAll('.route-canvas .route-node')].filter(visible).map(e=>e.innerText);
    const value=re=>[...document.querySelectorAll('dt')].find(e=>visible(e)&&re.test(textOf(e)))?.nextElementSibling?.innerText.trim()||'';
    const state=()=>document.body.innerText.match(/当前状态：([^\n\t]+)/)?.[1]?.trim()||'';
    const snapshot=()=>JSON.stringify([read(),value(/^当前工序工位$/),value(/^当前工艺路线$/),value(/^物料编码$/),value(/^(后续工序|下道工序工位)$/),value(/^工单号码$/),value(/^要求模具$/),value(/^计划开始时间$/),value(/^当前位置$/)]);
    let last='',since=0;
    await waitFor(()=>{
        if(!title()||!read().length||!(value(/^当前工序工位$/)||value(/^当前位置$/))||document.querySelector('.el-loading-mask:not([style*="display: none"])')?.getClientRects().length){last='';return false}
        const current=snapshot();if(current!==last){last=current;since=performance.now();return false}
        return performance.now()-since>=32
    },12000);
    const nodes=read();
    assert(title()&&JSON.stringify(nodes)===JSON.stringify(read()),'流程卡加载未稳定');
    const current=value(/^当前工序工位$/),next=value(/^(后续工序|下道工序工位)$/);
    if(!cur)return [...(current&&current!=='—'?cardSummary(current,next,nodes,value(/^当前工艺路线$/).match(/PROC-\d+/)?.[0]):locationCard(state(),value(/^当前位置$/),nodes,next)),value(/^物料编码$/),value(/^要求模具$/),value(/^工单号码$/),value(/^计划开始时间$/),textOf(assert(title(),"流程卡条码改变"))];
    return matchCard(cur,nodes)
}
