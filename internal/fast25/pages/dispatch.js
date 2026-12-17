async function dispatchStatus(payload){
    const [wo,date]=JSON.parse(payload);
    assert(/^[A-Z0-9][A-Z0-9._-]{4,59}$/i.test(wo)&&/\d/.test(wo),'流程卡未提供可用工单');
    const process=await waitFor(()=>one('input[placeholder="请输入工序名称"]'),15000);
    const set=async(el,v)=>{
        el.focus();el.value=v;el.dispatchEvent(new Event('input',{bubbles:true}));await delay(80);
        el.dispatchEvent(new Event('change',{bubbles:true}));
        for(const k of ['keydown','keyup'])el.dispatchEvent(new KeyboardEvent(k,{key:'Enter',code:'Enter',which:13,keyCode:13,bubbles:true}));
        el.blur();await delay(250)
    };
    const dates=()=>[...document.querySelectorAll('input.el-range-input')].filter(visible);
    const start=date.slice(0,10);
    if(dates().length>=2&&/^\d{4}-\d{2}-\d{2}$/.test(start)&&dates()[0].value>start)await set(dates()[0],start);
    if(process.value!=='品检接收')await set(process,'品检接收');
    const order=()=>[...document.querySelectorAll('th')].find(e=>visible(e)&&textOf(e)==='工单号码')?.querySelector('input');
    const field=await waitFor(order,10000);
    await set(field,wo);
    assert(process.value==='品检接收'&&order()?.value===wo,'派工筛选未生效');
    const search=assert(buttons('搜索'),'未找到派工搜索');
    const busy=()=>[...document.querySelectorAll('.vxe-loading,.vxe-table.is--loading')].some(visible)||textOf(document.body).includes('加载中...');
    await waitFor(()=>!busy(),12000);
    search.click();
    await waitFor(busy,2500).catch(()=>{throw Error('工单 '+wo+' 未确认派工列表刷新')});
    await waitFor(()=>!busy(),15000);await delay(120);
    assert(order()?.value===wo&&process.value==='品检接收','派工查询条件已改变');
    const scope='品检接收 · 工单 '+wo+' · '+dates().slice(0,2).map(e=>e.value).join(' 至 ');
    const values=[...document.querySelectorAll('tbody tr')].filter(visible).map(r=>[...r.cells].map(c=>c.textContent.trim())).filter(row=>row.includes(wo));
    if(!values.length)return emptyDispatch(scope,textOf(document.body));
    const lines=values.map(row=>row.filter(Boolean).join(' · ')).join('\n');
    return ['已查派工任务',scope+' · '+lines+'（未提交派工，条码资格待确认）',lines]
}
function emptyDispatch(scope,page){
    const totals=page.match(/共\s*[\d,]+\s*条记录/g)||[];
    if(totals.length!==1||!/^共\s*0\s*条记录$/.test(totals[0]))throw Error(scope+' · 未确认任务数为零，请核对派工列表');
    return ['无需实测','未匹配到同工单任务，已跳过',scope+' · 共 0 条记录'];
}
