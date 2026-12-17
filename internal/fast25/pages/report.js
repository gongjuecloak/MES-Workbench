async function reportCheck(sn,name){
    if(!one('[role=dialog]')){
        const b=await waitFor(()=>[...document.querySelectorAll('button,span,div')].reverse().find(e=>visible(e)&&textOf(e)==='序列号（S/N）报工'),15000);
        b.click()
    }
    const d=await waitFor(()=>one('[role=dialog]')),read=()=>textOf(d);
    assert(read().includes('提交报工'),'未进入序列号报工');
    const sel=await waitFor(()=>[...d.querySelectorAll('.el-select')].find(e=>visible(e)&&(textOf(e)==='请选择工序'||norm(textOf(e))===name)));
    await selectItem(sel,s=>norm(s)===name);
    const assigned = () => staffOk(read().split('责任记录').at(-1).split('序列号信息')[0]);
    await waitFor(()=>assigned()&&read().includes("提交报工"),3500)
        .catch(()=>{throw Error('未识别报工责任人，未扫码')});
    const f=await waitFor(()=>one('input[placeholder="请扫描员工/团队、工种或产品序列号"]',d));
    assert(assigned()&&read().includes('产品序列号 --')&&read().split('采集记录').at(-1).includes('暂无数据'),'责任人或待提交清单需核对');
    const gear=assert(one('button.scan-settings-trigger',d),'找不到报工设置');
    if(!labelFor('手动报工'))gear.click();
    const hand=await waitFor(()=>labelFor('手动报工'));
    const auto=await waitFor(()=>labelFor('自动报工'));
    const radio=l=>l.querySelector('input[type=radio]');
    assert(radio(hand)&&radio(auto)&&!radio(hand).disabled,'报工模式不可选择，未扫码');
    const safe=()=>hand.isConnected&&auto.isConnected&&radio(hand)?.checked===true&&radio(auto)?.checked===false;
    if(!safe())hand.click();
    await waitFor(safe);
    const orig=labels().find(e=>/原流程/.test(textOf(e)));
    const modeOk=()=>orig?orig.isConnected&&orig.querySelector('input')?.checked:
        ['成型整理','裁切报工'].includes(name)&&location.pathname==='/mes/productionReporting/production-report'&&!labels().some(e=>/回滚|回退|原流程/.test(textOf(e)));
    if(orig&&!orig.querySelector('input')?.checked)orig.click();
    const ready=()=>safe()&&modeOk()&&assigned()&&f.isConnected&&!f.disabled&&norm(textOf(sel))===name&&read().includes('产品序列号 --')&&read().split('采集记录').at(-1).includes('暂无数据');
    await waitFor(ready,3000);
    assert(ready()&&!f.value,'无法确认手动报工和站点');
    const msg=()=>read().split('报工记录').at(-1).split('详情 / 最近')[0],before=msg();
    f.focus();f.value=sn;f.dispatchEvent(new Event('input',{bubbles:true}));await delay(22);
    assert(f.value===sn&&ready(),'手动报工或工序发生变化，未发送条码');
    for(const k of ['keydown','keyup'])f.dispatchEvent(new KeyboardEvent(k,{key:'Enter',code:'Enter',keyCode:13,which:13,bubbles:true}));
    const result=await waitFor(()=>{
        let t=msg();
        if(t===before)return;
        if(reportDenied(t,sn))return ['否',t,t];
        if(!/警告|待处理|失败|NG【/.test(t)&&/成功/.test(t)&&read().split('采集记录').at(-1).split(/[^A-Z0-9._-]+/).includes(sn))return ['是','无（已进入报工明细，未提交）',t]
    },18000).catch(()=>{throw Error('扫码反馈 '+msg())});
    return result
}
function reportDenied(t,sn){
    if(!t.split(/[^A-Z0-9._-]+/).includes(sn))return false;
    if(/失败|NG【/.test(t))return true;
    const s=t.replace(/\s/g,'');
    return s.includes('条码【'+sn+'】现在应在【')&&s.includes('你选的是【')&&s.includes('请切换到对应工序和操作后重新扫码')
}
