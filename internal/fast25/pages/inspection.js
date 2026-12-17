function station(){
    if(location.pathname===ip){
        const s=one('.el-select.template-select');
        assert(s&&/（[^）]+）$/.test(textOf(s)),'请先选定 IPQC 工序站点');return textOf(s)
    }
    if(location.pathname===molding){
        const d=one('[role=dialog]');assert(d&&textOf(d).includes('扫描成型台')&&textOf(d).includes('入模成型'),'请选择成型台关联 → 入模成型');return '入模成型'
    }
    throw Error('请先收起窗口并在同一页切换到工序检验IPQC或成型台关联')
}
function scanResult(text,sn,mold){
    const detail=text.split(mold?'确认扫码 【F9 / +】':'缺陷选择').at(-1).split('详情 / 最近')[0].trim();
    if(/失败|NG【|扫描失败/.test(detail))return {ok:false,detail};
    if(mold&&detail.includes('扫码成功：'+sn+'；')&&text.includes('待扫成型台')&&text.includes('待提交'))return {ok:true,detail};
    if(!mold&&detail.includes('扫描成功')&&text.includes('当前条码 '+sn+' 任务编号 ')&&/任务编号 \S+ 当前工序/.test(text))return {ok:true,detail};
}
function writeProof(r,which,target,res){
    const current=norm(r[1]),tested=norm(target);
    const line=stamp()+' '+target+' '+res.detail;
    r[10]=[r[10],line].filter(Boolean).join('\n');r[13]=stamp();r[14]=target;
    if(!res.ok)r[6]=[r[6],line].filter(Boolean).join('\n');
    let msg=res.ok?'扫码通过（未提交）':'扫码失败';
    if(which==='current'&&current===tested)r[3]=msg;
    if(which==='next'){
        if(r[4]==='未确认'||norm(r[4])===tested)r[5]=tested+' · '+msg
    }
    let need=res.detail.match(/现在应在【([^】]+)】进行【([^】]+)】/);
    if(need&&norm(need[1])===current&&need[2]==='开工并报工'&&r[2]!=='是'){r[2]='否';r[8]+=' · MES 要求当前站开工并报工'}
}
async function probe(row,which,site,emp,moldCode,stop){
    const mold=location.pathname===molding,sn=row[0];
    const guard=()=>{
        assert(!stop(),'实测已停止');
        assert(station()===site,'站点发生变化，已停止');
        assert(!document.hidden||typeof workbenchActive==='function'&&workbenchActive(),'页面不可见或本批已停止，已拦截扫码')
    };
    const area=()=>mold?assert(one('[role=dialog]'),'未找到成型台对话框'):document.body;
    const read=()=>textOf(area());
    const find=ph=>one('input[placeholder="'+ph+'"]',area());
    const reset=async()=>{
        guard();const b=[...area().querySelectorAll('button')].filter(e=>visible(e)&&/^重置\s*【F8】$/.test(textOf(e)));
        assert(b.length===1,'请在 MES 页面手动清空本条');b[0].click();
        await waitFor(()=>read().includes(mold?'已清空未提交扫码内容':'当前产品与检验数据已清空')&&empty())
    };
    const empty=()=>mold?read().includes('已扫描 0 / 0')&&read().includes('扫描模具 待扫码'):read().includes('当前条码 任务编号 当前工序')&&read().includes('方案编码 方案名称');
    const hand=async()=>{
        if(mold)return;
        guard();let g=assert(one('i.scan-settings-trigger'),'找不到提交设置');
        await settings('i.scan-settings-trigger','回滚：后续扫码使用原流程');if(!manual()){g.click();await waitFor(()=>manual()||[...document.querySelectorAll('label.el-radio')].some(e=>visible(e)&&/自动提交/.test(textOf(e))),2200)}
        assert(manual()&&labelFor('回滚：后续扫码使用原流程')?.querySelector('input')?.checked,'请在右侧齿轮选择手动提交。未发送条码');
    };
    const scan=async(ph,val)=>{
        await hand();guard();
        const f=assert(find(ph),'扫码框不匹配');assert(!f.disabled&&!f.value,'扫码框不可用或非空');
        const before=read().split(mold?'确认扫码 【F9 / +】':'缺陷选择').at(-1).split('详情 / 最近')[0];
        f.focus();f.value=val;f.dispatchEvent(new Event('input',{bubbles:true}));await delay(20);guard();
        assert(f===find(ph)&&f.value===val&&(mold||document.querySelector('input[type=radio][value=manual]:checked')),'输入或手动模式已改变');
        for(const k of ['keydown','keyup'])f.dispatchEvent(new KeyboardEvent(k,{key:'Enter',code:'Enter',keyCode:13,which:13,bubbles:true}));
        return waitFor(()=>{
            guard();let v=read();
            if(!mold&&v.includes('取消自动提交')){let cancel=[...document.querySelectorAll('button')].find(e=>visible(e)&&textOf(e)==='取消自动提交');cancel?.click();throw Error('出现自动提交倒计时，已中止，请核对记录')}
            if(v.includes('检验数据已提交'))throw Error('页面提示已提交，请立刻核对');
            let d=v.split(mold?'确认扫码 【F9 / +】':'缺陷选择').at(-1).split('详情 / 最近')[0];
            if(!v.includes('扫描中')&&d!==before&&/成功|失败|已识别|NG【/.test(d))return v
        },20000).catch(e=>{
            const step=!mold?'检验扫码':val===emp?'责任人扫码':val===moldCode?'模具扫码':'产品扫码';
            throw Error(step+' · '+e.message)
        })
    };
    guard();assert(empty(),'检测到未清空的任务，未操作');
    assert(/^[A-Z0-9][A-Z0-9._-]{5,60}$/.test(sn)&&/\d/.test(sn)&&!/^EMP/i.test(sn),'产品条码格式待核对');
    const ph='请输入或扫描条码/工种/员工/团队/缺陷编码',staff='扫描员工/团队及工种，扫码成功后自动切换到“关联扫码”。';
    if(mold)assert(/^[A-Z0-9][A-Z0-9._-]+$/i.test(moldCode),'请输入实际专用模具编码');
    let staffText=read().split('责任人员 今日数量 本月数量').at(-1).split('关联进度')[0];
    if(mold?staffText.includes('暂无数据'):read().includes('员工姓名/团队名称 今日数量 本月数量 - -')){
        assert(/^EMP\d+$/.test(emp),'请填写责任工号，格式为 EMP 加数字');
        let v=await scan(mold?staff:ph,emp);assert(v.includes('责任记录已识别')&&v.includes(emp),'责任人员未识别：'+v.split('详情 / 最近')[0].slice(-150))
    }
    if(mold){
        let v=await scan('扫描模具条码，读取模穴数。',moldCode);row[11]=moldCode;
        const reply=v.split('确认扫码 【F9 / +】').at(-1).split('详情 / 最近')[0];
        if(/失败|NG【/.test(reply)&&reply.includes(moldCode))throw Error('[模具拒绝] '+reply);
        assert(v.includes(moldCode+'（1 穴）')&&v.includes('当前操作：待扫产品'),'模具校验未通过或非单穴：'+reply)
    }
    let v=await scan(mold?'请扫描第 1 穴的产品序列号。':ph,sn);
    let res=assert(scanResult(v,sn,mold),'返回信息与产品不匹配，未判定');
    if(!res.ok&&!exactSN(res.detail,sn))throw Error(res.detail);
    writeProof(row,which,site,res);
    row[12]=v.match(/任务(?:单号|编号) (TSK\w+)/)?.[1]||'';
    try{await reset()}catch(e){row[10]+=' [需刷新] '+e.message}
}


function inspectionFits(label,name,expectedCode=''){
    const code={'预型自检':'196','成型水检':'202','粗胚检验':'262','XRAY检验':'266','胶合配重':'282'}[name];
    const match=label.match(/[（(]PROC-(\d+)[）)]\s*$/);
    return !!match&&norm(label)===name&&(!code||match[1]===code)&&(!expectedCode||'PROC-'+match[1]===expectedCode)
}
async function inspectNext(sn,name,expectedCode=''){
    const select=await waitFor(()=>{const x=one('.el-select.template-select');return x&&textOf(x)&&!x.querySelector('input:disabled')&&x},12000);
    const fits=s=>inspectionFits(s,name,expectedCode);
    assert(textOf(select)==='请选择工序站点'||fits(textOf(select)),'当前站点不匹配');
    await chooseTransfer(()=>one(".el-select.template-select"),fits,name);
    await waitFor(()=>fits(textOf(one(".el-select.template-select"))));
    let site=station();
    assert(fits(site),'页面站点与目标工序不一致，未扫码');
    await waitFor(()=>one('input[placeholder*="扫描条码/工种"]')?.disabled===false);
    await delay(35);
    await settings('i.scan-settings-trigger','回滚：后续扫码使用原流程');
    const staff=()=>textOf(document.body).split('员工姓名/团队名称 今日数量 本月数量')[1]?.split('缺陷记录')[0]?.trim()||'';
    assert(staff().startsWith('- - - -')||staffOk(staff()),'责任记录待核对 '+staff());
    const row=failed(sn,'');
    await probe(row,'current',site,employee.id,'',()=>false);
    return [row[6]?'否':'是',row[6]||'无（只通过扫码，未提交）',row[10]]
}
