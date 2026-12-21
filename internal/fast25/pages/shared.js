const norm=s=>s.split(/[（(]/)[0].trim().replace(/[-\s]/g,'').replace(/[預檢轉膠補磨報]/g,c=>({'預':'预','檢':'检','轉':'转','膠':'胶','補':'补','磨':'磨','報':'报'})[c]).replace('粗坯','粗胚').replace(/驗/g,'验');
const key=s=>String(s??'').trim().toUpperCase();
const delay=n=>new Promise(r=>setTimeout(r,n));
const stamp=()=>new Date().toLocaleString('zh-CN');
function failed(s,e){return [s,'未查到','未确认','未验证','未确认','未验证',e,'','','','','','','','']}

const ip='/qms/inProcessQualityControl/process-inspection-task',molding='/mes/productionReporting/molding-bind-order';
const visible=e=>e&&e.getClientRects().length&&getComputedStyle(e).visibility!=='hidden';
const one=(sel,root=document)=>{let a=[...root.querySelectorAll(sel)].filter(visible);return a.length===1?a[0]:null};
const textOf=e=>(e||document.body).innerText.replace(/\s+/g,' ').trim();
const assert=(x,s)=>{if(!x)throw Error(s);return x};
const manual=()=>[...document.querySelectorAll('input[type=radio][value=manual]')].some(e=>e.checked&&visible(e.closest('label'))&&textOf(e.closest('label'))==='手动提交');
async function waitFor(fn,timeout=5500,stage=""){
    let t=Date.now();do{let result=fn();if(result)return result;await delay(17)}while(Date.now()-t<timeout);
    if(stage)throw Error(stage+' · 等待 '+timeout/1000+' 秒超时，请检查 MES 原页');
    throw Error('未取得新的页面回应，已停止。请检查 MES 原页')
}

const buttons=(name,area=document)=>[...area.querySelectorAll('button')].find(e=>visible(e)&&textOf(e)===name&&!e.disabled);
const labels=()=>[...document.querySelectorAll('label')].filter(visible);
const labelFor=name=>labels().find(e=>textOf(e)===name);
async function settings(trigger,original){
    const gear=assert(one(trigger),'未找到操作设置');
    if(!labelFor('手动提交'))gear.click();
    await waitFor(()=>labelFor('手动提交'));
    for(const name of ['手动提交',original]){
        const label=assert(labelFor(name),'缺少设置 '+name);
        if(!label.querySelector('input')?.checked)label.click();
        await waitFor(()=>labelFor(name)?.querySelector('input')?.checked)
    }
    assert(manual()&&labelFor(original)?.querySelector('input')?.checked,'必须手动提交并启用原流程')
}
const optList=()=>[...document.querySelectorAll('[role=option],.el-select-dropdown__item')].filter(visible);
async function selectItem(sel,fn){
    if(fn(textOf(sel)))return;await delay(55);
    (sel.querySelector('.el-select__wrapper')||sel).click();
    const option=await waitFor(()=>optList().find(e=>fn(textOf(e))),12000).catch(()=>null);
    assert(option,'站点列表无精确匹配，未扫码');option.click();
    await waitFor(()=>fn(textOf(sel)));await delay(75)
}

const staffOk=s=>!!employee.id && !!employee.name && (s.split(/\s+/).includes(employee.name) || exactSN(s,employee.id));
