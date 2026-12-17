function uncertain(n){return !n||/^(?:无后续工序|待确认|未确认|后续工序待确认|跨段路线待核实|路线节点待核实|—|--|无$)/.test(n)}
function pickNext(current,route,after,cardNext){
    if(!uncertain(after))return after;
    if(uncertain(cardNext))return '跨段路线待核实';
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
    if(status==='完工'&&parsed.length&&parsed.at(-1).at(-1)==='已完成'&&parsed.every((a,i)=>Number(a[0])===i+1)){
        const end=parsed.at(-1);
        const name=norm(end.slice(end[1]==='可选'?2:1,-1).join(''));
        if(name)return [name,'是',uncertain(next)?'后续工序待确认':norm(next.split(' / ')[0]),basis];
    }
    if(status==='已生成'&&parsed.length&&parsed.every(a=>a.at(-1)==='待执行')&&parsed[0][0]==='1'){
        return ['已生成（尚未开工）','否',norm(parsed[0].slice(parsed[0][1]==='可选'?2:1,-1).join(''))+'（首道待执行）',basis]
    }
    return [position||status||'位置待确认','未确认',next||'后续工序待确认',basis]
}
function cardSummary(cur,next,nodes,route=''){
    const current=norm(cur.split(' / ')[0]);
    assert(current&&current!=='—','流程卡当前工序为空');
    let [done,after,basis]=matchCard(current,nodes);
    after=pickNext(current,route,after,next);return [current,done,after,basis+' · '+route+' · 路线匹配 '+after]}
