// Explicit cross-route mappings, used only when there is no next route node.
const bridges={
    'PROC-227|成型移转':'胶合接收','PROC-228|补磨接收':'品检接收'
};
function pickNext(current,route,after,cardNext){
    const bridge=bridges[route+'|'+current];
    if(/^无后续工序/.test(cardNext)||!cardNext||cardNext==='—'){
        if(after!=='未确认')return after;
        return bridge||'跨段路线待核实'
    }
    const n=norm(cardNext.split(' / ')[0]);
    if(n===current)return '路线节点待核实';
    return n===norm(after)?after:n
}

function matchCard(cur,nodes){
    const parsed=nodes.map(t=>t.split(/\n+/).map(s=>s.trim()).filter(Boolean)).map(a=>({index:Number(a[0]),name:norm(a.slice(a[1]==='可选'?2:1,-1).join('')),opt:a[1]==='可选',state:a.at(-1)}));
    const here=parsed.filter(x=>x.name===cur);
    if(here.length!==1)return ['未确认','未确认','流程卡当前节点缺失或重复'];
    let n=here[0],next=parsed.filter(x=>x.index===n.index+1);
    const after=next.length===1&&next[0].name?next[0].name+(next[0].opt?'（可选）':''):'未确认';
    return [n.state==='已完成'?'是':['待执行','当前执行','执行中','未完成'].includes(n.state)?'否':'未确认',after,'流程卡 #'+n.index+' '+n.name+' '+n.state+' → '+after]
}
function locationCard(status,position,nodes,next){
    const parsed=nodes.map(t=>t.split(/\n+/).map(s=>s.trim()).filter(Boolean));
    const basis=status+' · '+position+' · '+nodes.join(' / ').replace(/\n/g,' ');
    if(status==='完工'&&parsed.length===1&&parsed[0].at(-1)==='已完成'){
        const name=norm(parsed[0].slice(parsed[0][1]==='可选'?2:1,-1).join(''));
        if(name)return [name,'是',next||'后续工序待确认',basis];
    }
    if(status==='已生成'&&parsed.length&&parsed.every(a=>a.at(-1)==='待执行')&&parsed[0][0]==='1'){
        return ['已生成（尚未开工）','否',norm(parsed[0].slice(1,-1).join(''))+'（首道待执行）',basis]
    }
    return [position||status||'位置待确认','未确认',next||'后续工序待确认',basis]
}
function cardSummary(cur,next,nodes,route=''){
    const current=norm(cur.split(' / ')[0]);
    assert(current&&current!=='—','流程卡当前工序为空');
    let [done,after,basis]=matchCard(current,nodes);
    after=pickNext(current,route,after,next);return [current,done,after,basis+' · '+route+' · 路线匹配 '+after]}
