const assert = require('node:assert/strict')
const script = require('../tools/bundle.cjs')
const element = innerText => ({innerText, getClientRects:()=>[{}]})
const input = {...element(''),focus(){},dispatchEvent(){}}
let title = '', reads=0
const search = {...element('扫码查询/追溯'),click(){title=input.value}}
const fields = {'当前工序工位':'成型移转','当前工艺路线':'PROC-227','物料编码':'ITEM001','工单号码':'ORDER0001'}
const document = {
    body:element('当前状态：完工'),
    querySelector(){return null},
    querySelectorAll(selector){
        if (selector.startsWith('input[placeholder')) return [input]
        if (selector==='button') return [search]
        if (selector==='h2') return [element(title)]
        if (selector==='dt') {reads++;return Object.entries(fields).map(([k,v])=>({...element(k),nextElementSibling:element(v)}))}
        if (selector==='.route-canvas .route-node') return [element('1\n成型移转\n已完成')]
        throw Error(selector)
    }
}
const request = new Function('document','getComputedStyle',script+'\nreturn request')(document,()=>({visibility:'visible'}))
async function main(){
    const route = new Function(script+'\nreturn nextEvidence')()
    const evidence = route(['成型移转','是','跨段路线待核实',''],[],{route:'R1'})
    assert.equal(evidence.action,'ascend')
    for(const sn of ['DEMO0001','DEMO0002']){
        const result = await request('card',sn,'')
        assert.equal(result.length,9)
        assert.deepEqual(result.slice(0,2),['成型移转','是']);assert.equal(result[2],'上阶工序待确认')
        assert.deepEqual(result.slice(4),['ITEM001','','ORDER0001','',sn])
    }
    await assert.rejects(request('card',title,''),/已停留/)
    assert.ok(reads>=4&&reads<=12)
    console.log('Two cards dt reads:',reads)
    console.log('PASS: mock flow-card reads and duplicate guard')
}
main().catch(e=>{console.error(e);process.exitCode=1})
