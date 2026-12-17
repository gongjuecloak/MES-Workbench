const transferPath='/mes/stationPassingManagement/process-transfer';

const feedback=s=>s.split(/详情\s*\/\s*最近|移转明细/)[0].split(/重载\s*【\s*F8\s*】/).at(-1).trim();
const exactSN=(s,sn)=>s.split(/[^A-Z0-9._-]+/).includes(sn);
function verdict(s,sn){
    const detail=feedback(s);
    if(exactSN(detail,sn)&&(/失败|工序任务SN已满|【85087】|NG【/.test(detail)||reportDenied(detail,sn)))return ['否',detail.replace(/^失败\s*\d\d:\d\d:\d\d\s*/,''),detail];
    const rows=s.split('清空明细');
    if(detail.includes('成功')&&/已扫\s*1\s*件/.test(s)&&rows.length>1&&exactSN(rows.at(-1).split('已扫')[0],sn))return ['是','无（已进入待提交明细）',detail]
}
function staffArea(s){
    return (s.split(/(?:^|\s)责任记录(?=\s|[（(]|$)/)[1]||'').split(/产品序列号[（(]|移转明细|确认提交移转|提交后清空责任记录/)[0].trim()
}

function transferFits(s,name,expectedCode=''){
    const parsed=s.match(/^\s*(PROC-\d+)\s*[-–－]\s*(.+)$/);
    return !!parsed&&norm(parsed[2])===name&&(!expectedCode||parsed[1]===expectedCode)&&(name!=='胶合接收'||parsed[1]==='PROC-284')
}
function transferLabel(el){
    if(!el)return '';
    const label=one('.el-select__placeholder',el);
    return textOf(label||el)
}
function transferIssue(type,station,kind,name,field,count){
    if(count>0)return '存在待提交明细 '+count+' 件';
    if(type!==kind)return '移转类型未选定（当前 '+(type||'空')+'）';
    if(!transferFits(station,name))return '站点未选定（当前 '+(station||'空')+'）';
    if(count!==0)return '未读到已扫件数';
    if(!field)return '未定位唯一扫码框';
    if(field.disabled||field.readOnly||field.getAttribute('aria-disabled')==='true')return '扫码框仍禁用';
    return ''
}
async function chooseTransfer(getSelect,fits,label){
    const selected=()=>fits(transferLabel(getSelect()));
    if(selected())return;
    const input=()=>getSelect()?.querySelector('input[aria-controls]');
    const options=()=>{
        const id=input()?.getAttribute('aria-controls');
        const list=id&&document.getElementById(id);
        if(!list||!visible(list))return [];
        return [...list.querySelectorAll('[role=option],.el-select-dropdown__item')].filter(e=>visible(e)&&e.getAttribute('aria-disabled')!=='true'&&!e.classList.contains('is-disabled')&&fits(textOf(e)))
    };
    for(let attempt=0;attempt<2;attempt++){
        const enabled=await waitFor(()=>selected()||(input()&&!input().disabled),1400).catch(()=>false);
        if(selected())return;
        if(!enabled)continue;
        const f=input();if(!f)continue;f.focus();
        if(f.getAttribute('aria-expanded')!=='true'){
            if(attempt===0)for(const type of ['keydown','keyup'])f.dispatchEvent(new KeyboardEvent(type,{key:'ArrowDown',code:'ArrowDown',keyCode:40,which:40,bubbles:true}));
            else (getSelect()?.querySelector('.el-select__wrapper')||getSelect())?.click()
        }
        const hit=await waitFor(()=>{if(selected())return true;const a=options();return a.length===1&&a[0]},attempt?1600:650).catch(()=>null);
        if(hit===true)return;
        if(!hit)continue;
        hit.click();
        if(await waitFor(selected,800).catch(()=>false))return
    }
    throw Error('站点列表无精确匹配，未扫码 · 目标 '+label+' · 当前显示 '+(getSelect()?textOf(getSelect()):'控件未加载')+' · 匹配项 '+options().length)
}
async function transfer(sn,name,kind,expectedCode=''){
    let stage='打开快速扫码';
    let productStarted=false;
    try{
        assert(location.pathname===transferPath,'接收转出页面未就绪');
        const scanField=(root=document)=>one('input[placeholder*="产品序列号"][placeholder*="载具"]',root);
        const dialog=()=>{
            let el=scanField();
            while(el&&el!==document.body){
                if(el.querySelectorAll('.el-select').length>=2&&/确认提交移[转轉]/.test(textOf(el))&&textOf(el).includes('责任记录'))return el;
                el=el.parentElement
            }
        };
        if(!dialog())(await waitFor(()=>buttons('快速扫码')||[...document.querySelectorAll('button')].find(e=>visible(e)&&!e.disabled&&/^快速扫码\s*[【(]/.test(textOf(e))),10000)).click();
        stage='识别快速扫码窗口及扫码框';
        let d=await waitFor(dialog);
        const live=()=>{
            if(!d?.isConnected||!visible(d)||!scanField(d))d=dialog();
            return d
        };
        const read=()=>live()?textOf(d):'';
        const sels=()=>[...(live()?.querySelectorAll('.el-select')||[])].filter(el=>visible(el)&&!el.closest('table,.vxe-table,.el-table')&&el.querySelector('input[aria-controls]'));
        const count=()=>{
            const hits=[...read().matchAll(/已扫(?:描)?\s*([\d,]+)\s*件/g)];
            return hits.length===1?Number(hits[0][1].replace(/,/g,'')):null
        };
        const empty=()=>count()===0;
        const pending=()=>{
            const detail=read().split('移转明细').at(-1);
            const id=detail.match(/移转设备\s+([A-Z0-9._-]{6,60})\s/);
            return '[待提交明细] 已扫 '+count()+' 件'+(id?' · '+id[1]:'')+'，请核对原页，未扫本条'
        };
        const field=()=>live()?scanField(d):null;
        const fits=s=>transferFits(s,name,expectedCode);
        const target=name==='胶合接收'?'PROC-284 - 胶合-接收(Dán keo - Tiếp nhận)':name;
        const issue=()=>{
            const [type,station]=sels();
            return transferIssue(transferLabel(type),transferLabel(station),kind,name,field(),count())
        };
        const ready=()=>!issue();
        const choose=async()=>{
            stage='确认待提交清单';
            await waitFor(()=>count()!==null,1400).catch(()=>{throw Error('未读到已扫件数')});
            if(count()>0)throw Error(pending());
            stage='选择'+kind;
            await chooseTransfer(()=>sels()[0],s=>s===kind,kind);
            stage='选择站点 '+target;
            await chooseTransfer(()=>sels()[1],fits,target);
        };
        const warm=ready()&&d.__verifiedManual;
        if(!warm){
            await choose();
            await delay(65);
            if(!ready()&&!(await waitFor(ready,450).catch(()=>false))){
                if(!live()||transferLabel(sels()[0])!==kind||!fits(transferLabel(sels()[1])))await choose()
            }
        }
        stage='复核站点';if(count()>0)throw Error(pending());
        assert(live()&&empty()&&transferLabel(sels()[0])===kind&&fits(transferLabel(sels()[1])),issue()||'站点或清单已改变');
        const responsibility=()=>{
            if(!live())return '';
            const title=[...d.querySelectorAll('span,div,h3,h4,strong')].reverse().find(e=>visible(e)&&/^责任记录(?:\s*[（(]\d+[）)])?$/.test(textOf(e)));
            for(let e=title?.parentElement;e&&e!==d;e=e.parentElement){
                const t=textOf(e);
                if(/移转明细|确认提交移转/.test(t))break;
                if(staffOk(t)||/暂无数据|暂无责任记录/.test(t))return t
            }
            return staffArea(read())
        };
        async function enter(val,staff){
            stage='核对手动提交及原流程';
            const trigger='button[aria-label="操作设置"]',originalLabel='回退：后续扫码使用原流程';
            const old=live()?.__verifiedManual;
            if(!old?.hand?.isConnected||!old.hand.checked||!old.original?.isConnected||!old.original.checked||labelFor('手动提交')){
                await settings(trigger,originalLabel);
                assert(live(),'扫码窗口已刷新');
                d.__verifiedManual={hand:labelFor('手动提交')?.querySelector('input'),original:labelFor(originalLabel)?.querySelector('input')};
            }
            const verified=d;
            const {hand,original}=d.__verifiedManual;
            const safe=()=>hand?.isConnected&&hand.checked&&original?.isConnected&&original.checked&&live()===verified&&ready()&&fits(transferLabel(sels()[1]));
            stage='关闭设置，等待扫码框就绪';
            if(labelFor('手动提交'))one(trigger).click();
            await waitFor(()=>!labelFor('手动提交')&&ready(),2100).catch(()=>{throw Error(issue()||'操作设置未关闭')});
            const f=assert(field(),'缺少扫码框');assert(!f.value&&safe(),'扫码框非空或手动原流程设置失效');
            const before=feedback(read());
            if(!staff){assert(staffOk(responsibility()),'责任人发生变化，未扫码');productStarted=true}
            f.focus();f.select();
            if(!document.execCommand('insertText',false,val)&&!f.value){f.value=val;f.dispatchEvent(new InputEvent('input',{bubbles:true,data:val,inputType:'insertText'}))}
            await delay(30);
            assert(f.value===val&&safe(),'未确认原流程或手动模式，未扫码');
            const button=assert([...d.querySelectorAll('button')].find(b=>visible(b)&&!b.disabled&&/^读取\s*\(Enter\)$/.test(textOf(b))),'找不到读取按钮');

            button.focus();await delay(16);
            assert(f===field()&&f.value===val&&button.isConnected&&!button.disabled&&safe()&&feedback(read())===before&&(staff||staffOk(responsibility())),'读取前状态改变，未点击读取');
            button.click();
            stage=staff?'等待工号识别':'等待条码反馈';
            return waitFor(()=>{
                const s=read(),part=feedback(s);
                if(staff&&staffOk(responsibility())&&!field()?.disabled&&!part.includes('失败'))return true;
                if(part===before)return;
                if(staff&&part.includes('失败'))throw Error(part);
                if(staff&&exactSN(part,val)&&/已识别|成功/.test(part))return true;
                if(staff)return;
                if(part.includes('失败')&&!part.includes(val))throw Error(part);
                return verdict(s,val)
            },staff?6500:14000).catch(e=>{throw Error(e.message+' · 页面反馈 '+feedback(read())+(staff?' · 责任区 '+(responsibility().slice(0,160)||'未定位')+' · 输入框'+(field()?.value?'仍有内容':'已清空'):''))})
        }
        stage='确认责任记录';
        const staff=responsibility();
        if(!staffOk(staff)){
            assert(/暂无数据|暂无责任记录/.test(staff),'无法确认空责任区或已存在其他责任人，未扫码 '+staff.slice(0,150));
            await enter(employee.id,true);
            await waitFor(()=>field()&&!field().disabled&&!field().value,2000)
        }
        const result=await enter(sn,false);
        result[2]=target+' · '+result[2];
        if(result[0]==='是'){
            stage='清空本条待提交明细';
            assert(verdict(read(),sn)?.[0]==='是','清单不一致');
            const clear=buttons('清空明细',d);
            if(clear)clear.click();
            const cleared=await waitFor(empty,900).catch(()=>false);
            if(!cleared)return ['是','扫码通过，待提交明细未确认清空，未提交',result[2]+' [需刷新]'];
        }
        return result
    }catch(e){
        const transient=!productStarted&&!/【\d+】|存在待提交明细|已提交|倒计时/.test(e.message)&&/未取得新的页面回应|站点或清单已改变|读取前状态改变|站点列表无精确匹配|未读到已扫件数|扫码框仍禁用|未定位唯一扫码框|扫码窗口已刷新|站点未选定|移转类型未选定/.test(e.message);
        if(!productStarted&&typeof e.message==='string'&&e.message.startsWith('[待提交明细]'))throw e;throw Error((transient?'[扫码前可重试] ':'')+e.message+' · '+stage)
    }
}
