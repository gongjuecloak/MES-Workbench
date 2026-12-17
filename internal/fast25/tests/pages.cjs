const assert = require('node:assert/strict')
const script = require('../tools/bundle.cjs')
const bind = new Function('employee',script + '\nreturn {request, transferIssue, transferFits, verdict, staffOk, cardSummary, pickNext, candidates, emptyDispatch, reportDenied, scanResult}')
const page = bind({id:'EMP0000',name:'测试员工'})
const station = 'PROC-284 - 胶合-接收(Dán keo - Tiếp nhận)'
const sn = 'DEMO0001'
async function main() {
    assert.equal(page.staffOk('记录 测试员工 0'), true)
    assert.equal(page.staffOk('记录 EMP0000 0'), true)
    assert.equal(page.staffOk('记录 EMP00001 0'), false)
    assert.equal(page.staffOk('其他测试员工'), false)
    assert.ok(page.transferFits(station,'胶合接收'))
    assert.ok(!page.transferFits(station.replace('284','999'),'胶合接收'))
    const ready = {disabled:false,readOnly:false,getAttribute:()=>null}
    const issue = (count, field=ready) => page.transferIssue('接收',station,'接收','胶合接收',field,count)
    assert.match(issue(1),/存在待提交明细/)
    assert.match(issue(null),/未读到/)
    assert.match(issue(0,null),/扫码框/)
    assert.match(issue(0,{disabled:true}),/禁用/)
    assert.equal(issue(0),'')
    for (const id of ['82361','85087']) {
        const detail = '重载【F8】 失败 10:11:12 测试【'+id+'】：'+sn+' 详情 / 最近'
        assert.equal(page.verdict(detail,sn)[1],'测试【'+id+'】：'+sn)
        assert.equal(page.verdict(detail,sn.slice(0,-1)),undefined)
    }
    assert.equal(page.verdict('重载【F8】 成功 详情 / 最近 清空明细 '+sn+' 已扫 1 件',sn)[0],'是')
    assert.equal(page.pickNext('成型移转','PROC-227','未确认','—'),'跨段路线待核实')
    assert.equal(page.pickNext('成型移转','OTHER','未确认','—'),'跨段路线待核实')
    assert.deepEqual(page.cardSummary('成型水检','—',['1\n成型水检\n已完成','2\n可选\n成型整理\n待执行']).slice(0,3),
        ['成型水检','是','成型整理（可选）'])
    assert.equal(page.cardSummary('成型水检','—',['1\n成型水检\n已完成','2\n成型水检\n待执行'])[1],'未确认')
    assert.throws(()=>page.candidates('PART01','MISSING',[['A','MOLD01']]))
    assert.deepEqual(JSON.parse(page.candidates('PART01','A',[['A','MOLD01'],['B','MOLD02']])[0]),['MOLD01'])
    assert.throws(()=>page.emptyDispatch('demo','加载中'))
    assert.equal(page.emptyDispatch('demo','共 0 条记录')[0],'无需实测')
    assert.equal(page.reportDenied('失败 '+sn,sn),true)
    assert.equal(page.reportDenied('失败 '+sn+'A',sn),false)
    await assert.rejects(page.request('typo',sn,''),/不支持/)
    await assert.rejects(bind({id:'',name:''}).request('recv',sn,'胶合接收'),/责任人/)
    assert.doesNotMatch(script, /\/admin-api|XMLHttpRequest|\bfetch\s*\(/)
    console.log('PASS: offline page rules, safety checks and routing')
}
main().catch(e=>{console.error(e);process.exitCode=1})
