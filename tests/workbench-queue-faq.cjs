const fs=require('fs'),assert=require('node:assert/strict'),{chromium}=require('playwright')
const read=p=>fs.readFileSync(p,'utf8')
;(async()=>{
 const b=await chromium.launch({channel:'msedge',headless:true})
 try{
 const p=await b.newPage({viewport:{width:1480,height:940}})
 p.setDefaultTimeout(4000)
 const errors=[];p.on('pageerror',e=>errors.push(e.message))
 const events=[],reports=[]
 p.on('dialog',dialog=>dialog.accept())
 await p.route('**/*',async r=>{
 const u=new URL(r.request().url()),path=u.pathname
 const json=data=>r.fulfill({json:data})
 if(u.port==='8902'){
 if(path.startsWith('/assets/'))return r.fulfill({path:'modules/momfaq/web/assets'+path})
 if(path==='/api/images')return json({url:'/images/shot.png',src:'/images/shot.png',alt:'shot'})
 if(path==='/api/me')return json({role:'admin',name:'test'})
 if(path==='/api/state')return json({state:{languages:[{code:'zh',name:'简中'}],masterLang:'zh',categories:[],items:[{id:'one',translations:{zh:{q:'题目',a:'![second](/images/2.png "wb-width=50%")',qImages:[{src:'/images/1.png',alt:'first'}]}}}]}})
 if(path==='/api/html/lib')return json({items:[{name:'a.html',version:1,title:'demo',size:15,mtime:1,refs:1}]})
 if(path.startsWith('/api/html/versions'))return json([{number:1,author:'test',time:1,size:15}])
 if(path.startsWith('/api/'))return json({})
 if(path.startsWith('/images/'))return r.fulfill({contentType:'image/svg+xml',body:'<svg xmlns="http://www.w3.org/2000/svg" width="100" height="80"><rect width="100" height="80" fill="green"/></svg>'})
 return r.fulfill({path:'modules/momfaq/web/assets/index.html'})
 }
 if(path==='/faq/')return r.fulfill({status:302,headers:{location:'http://127.0.0.1:8902/faq/one'}})
 if(path==='/'){
 const cleaner=read('internal/cleaner/httpapi/static/index.html').split('<script src="/cleaner/app.js"')[0]
 return r.fulfill({contentType:'text/html',body:read('web/index.html').replace('url:\'/faq/\'','url:\'http://127.0.0.1:8902/faq/one\'').replace('<!-- CLEANER_WORKSPACE -->','<section hidden id="cleanerWorkspace" class="cleaner-scope">'+cleaner.slice(cleaner.indexOf('<div class="app">'))+'</section>')})
 }
 if(path.startsWith('/assets/')&&fs.existsSync('web/'+path.slice(8)))return r.fulfill({path:'web/'+path.slice(8)})
 if(path.startsWith('/cleaner/app.'))return r.fulfill({path:'internal/cleaner/httpapi/static/'+path.slice(9)})
 if(path==='/report/api/processes')return json([{id:1,processCode:'A',processName:'demo'}])
 if(path==='/report/api/responsibilities')return json([{empId:1,empName:'tester'}])
 if(path==='/report/api/execute'){
 const code=r.request().postDataJSON().scanCode
 reports.push(code)
 if(code==='T2')return r.abort()
 return json({status:'success',reportId:1})
 }
 if(path==='/ncr/api/query/fast25'){
 const data=r.request().postDataJSON().barcodes.split('\n').map(barcode=>JSON.stringify({barcode,status:'ScanAccepted'}))
 return r.fulfill({body:[...data,JSON.stringify({done:true}),''].join('\n')})
 }
 if(path.endsWith('/api/processes'))return json([])
 if(path==='/api/session')return json({authenticated:true,account:'test',tenantId:'11'})
 if(path==='/api/task-queue')return r.request().method()==='POST'?r.fulfill({status:204}):json({account:'test',owner:'test',state:null})
 const pages={'/ipqc/':'ipqc','/report/':'reporting','/transfer/':'transfer','/legacy-transfer/':'legacytransfer','/wip-import/':'wipentry','/upgrade/':'upgrade','/route/':'route','/route/change':'route/change','/material-trace/':'upgrade/trace','/customer-label/':'customerlabel','/ncr/':'ncr','/ncr/status':'ncr/status','/mold-link/':'upgrade/mold'}
 if(pages[path]){
 const [dir,file='index']=pages[path].split('/')
 return r.fulfill({path:'internal/'+dir+'/web/'+file+'.html'})
 }
 if(['/ncr/api/defects','/ncr/api/employees','/ncr/api/history','/ncr/api/routes'].includes(path))return json([])
 if(path==='/mesconv/')return r.fulfill({contentType:'text/html',body:read('internal/mesconv/webui/index.html').replace('<!--@STYLE-->',()=>'<style>'+read('internal/mesconv/webui/style.css')+'</style>')})
 if(path==='/ncr/i18n.js')return r.fulfill({path:'internal/ncr/web/i18n.js'})
 if(path==='/customer-label/api/preview')return json({rows:r.request().postDataJSON().pairs.map(x=>({...x,status:'linked'}))})
 if(path==='/flow-compare/')return r.fulfill({path:'internal/flowcompare/web/index.html'})
 if(path==='/flow-compare/api/search'){
 const {code}=r.request().postDataJSON();events.push(code)
 return json({code,smom:{ok:true},legacy:{ok:true},comparisons:[]})
 }
 return json({})
 })
 await p.goto('http://127.0.0.1:8901/')
 await p.route('**/api/platform/changelog',route=>route.fulfill({body:require('node:fs').readFileSync('CHANGELOG.md','utf8'),contentType:'text/plain; charset=utf-8'}))
 await p.waitForFunction(()=>session.authenticated)


 await p.evaluate(()=>selectModule('faq'))
 const f=p.frameLocator('iframe[data-module="faq"]')
 await f.locator('.shot img').click()
 await f.locator('.lightbox[open]').waitFor()
 await p.keyboard.press('ArrowRight')
 assert.equal(await f.locator('.photo-stage img').getAttribute('alt'),'second')
 await p.keyboard.press('Escape')
 assert.equal(await f.locator('.md-body img').getAttribute('width'),'50%')
 await f.locator('.md-body img').click()
 await f.locator('.lightbox[open]').waitFor()
 await p.keyboard.press('Escape')
 assert.equal(await f.locator('.side-fixed').count(),0)
 console.log('FAQ width',await f.locator('.article').evaluate(el=>el.clientWidth))
 await p.locator('[data-faq-path="/resources/attachments"]').click()
 await f.getByText('更新与历史').click()
 await f.getByText('上传新版本').waitFor()
 await f.locator('.overlay').getByText('关闭',{exact:true}).click()
 await f.getByText('新建问题',{exact:true}).first().click()
 await f.locator('.q-input').fill('test')
 const paste=el=>{
 const data=new DataTransfer()
 data.items.add(new File(['png'],'image.png',{type:'image/png'}))
 el.dispatchEvent(new ClipboardEvent('paste',{clipboardData:data,bubbles:true,cancelable:true}))
 }
 await f.locator('.ProseMirror').click(); await f.locator('.ProseMirror').evaluate(paste); await p.waitForTimeout(350); console.log(errors,await f.locator('.ProseMirror').innerHTML(),await f.locator('body').innerText().then(x=>x.slice(-120)))
 await f.locator('.ProseMirror img').waitFor()
 await f.locator('.ProseMirror img').click()
 await f.locator('.picture-config select').selectOption('%')
 await f.getByRole('button',{name:'50%',exact:true}).click()
 await f.locator('.picture-config button[type=submit]').click()
 assert.equal(await f.locator('.ProseMirror img').getAttribute('width'),'50%')
 await f.locator('.seg-btn').filter({hasText:'Markdown'}).click()
 const md=f.locator('.md-input')
 assert.match(await md.inputValue(),/wb-width=50%/)
 await md.evaluate(paste)
 await p.waitForFunction(()=>true)
 await p.frames().find(x=>x.url().includes(':8902/')).waitForFunction(()=>document.querySelector('.md-input').value.split('shot.png').length===3)
 await md.fill('![a](/images/shot.png "wb-width=50%")\n\n![b](/images/shot.png "wb-width=50%")')
 await f.locator('.seg-btn').filter({hasText:'可视化'}).click()
 await f.locator('.ProseMirror img').nth(1).waitFor()
 const rects=await f.locator('.ProseMirror img').evaluateAll(els=>els.map(el=>el.getBoundingClientRect().toJSON()))
 console.log(await f.locator('.ProseMirror').innerHTML(),rects)
 assert.ok(rects[0].top===rects[1].top&&rects[1].left>rects[0].left)
 await p.locator('#releaseHistory').evaluate(el=>el.click())
 await p.waitForFunction(()=>document.querySelector('#noteCount').textContent.length>0)
 await p.locator('#noteList details').first().waitFor()
 await p.fill('#filterNotes','1.17.14')
 assert.ok((await p.locator('#noteList').innerText()).includes('操作日志'))
 assert.ok(await p.locator('main#historyView').isVisible())
 await p.evaluate(()=>selectModule('faq'))
 assert.ok(await p.locator('#historyView').isHidden())
 console.log('FAQ pair passed')
 await p.evaluate(()=>selectModule('flowCompare'))
 const frame=p.frameLocator('iframe[data-module="flowCompare"]')
 await frame.locator('summary').first().click()
 await frame.locator('textarea').fill('A B C A')
 await frame.locator('input[type=number]').first().fill('2')
 await frame.getByText('加入队列',{exact:true}).click()
 await frame.getByText('开始 / 继续',{exact:true}).click()
 await p.locator('summary').filter({hasText:'平台管理'}).click()
 await p.locator('#queueNav').click()
 await p.waitForTimeout(1700)
 console.log('queue',events,await p.locator('#queueView').innerText())
 assert.deepEqual(events,['A','B','C'])
 const names=['flowCompare','molding','prefixSeq','cleaner','customerLabel','ipqc','report','transfer','legacyTransfer','wipImport','upgrade','route','routeChange','materialTrace','ncr','barcodeStatus','mesconv','moldLink']
 for(const name of names) {
 await p.evaluate(n=>selectModule(n),name)
 const local=['molding','prefixSeq','cleaner'].includes(name)
 if(name==='cleaner')await p.evaluate(()=>navigateCleaner('repair'))
 const frm=local?p.locator('#view-'+(name==='cleaner'?'repair':name)):p.frameLocator('iframe[data-module="'+name+'"]')
 const panel=frm.locator('summary').filter({hasText:'批量执行队列'}).first()
 await panel.waitFor({state:'attached'})
 for(const width of [1440,1024,430]){
 await p.setViewportSize({width,height:900})
 const sizes=await panel.evaluate(el=>{
 const host=el.getRootNode().host||el.parentElement
 const doc=el.ownerDocument.documentElement
 return [false,true].map(open=>{
 el.parentElement.open=open
 const rect=host.getBoundingClientRect()
 const scan=doc.querySelector('.scan textarea,.scan-box textarea')
 return {width:Math.round(rect.width),overflow:Math.max(doc.scrollWidth-doc.clientWidth,Math.round(rect.right-doc.clientWidth)),input:scan?.clientWidth}
 })
 })
 for(const x of sizes){
 assert.ok(x.width>=260&&x.overflow<=1,name+' '+width+' '+JSON.stringify(x))
 if(['ipqc','report','transfer'].includes(name))assert.ok(x.input>250,name+' input squeezed')
 }
 assert.equal(sizes[0].input,sizes[1].input)
 }
 await panel.evaluate(el=>el.parentElement.open=false)
 await p.setViewportSize({width:1480,height:940})
 console.log('layout OK',name)
 if(name==='report'||name==='barcodeStatus'){
 if(name==='report'){
 await frm.locator('#process').selectOption('1')
 await frm.locator('#responsibilityList').getByText('tester').waitFor()
 }
 await panel.click()
 await frm.getByPlaceholder('粘贴后加入队列，也可使用上方输入区').fill('T1 T2 T3')
 await frm.getByText('加入队列',{exact:true}).last().click()
 await frm.getByText('开始 / 继续',{exact:true}).click()
 if(name==='report'){
 await frm.getByText(/待核对 1 · 待处理 1/).first().waitFor()
 assert.deepEqual(reports,['T1','T2'])
 }else await frm.getByText(/总计 3 · 成功 3/).first().waitFor()
 }
 if(name==='customerLabel'){
 await panel.click()
 await frm.getByPlaceholder('粘贴后加入队列，也可使用上方输入区').fill('P1,C1\nP2,C2')
 await frm.getByText('加入队列',{exact:true}).last().click()
 await frm.getByText('开始 / 继续',{exact:true}).click()
 await frm.getByText(/跳过 2/).first().waitFor()
 }
 }
 assert.deepEqual(errors,[])
 assert.equal(await p.locator('#cleanerWorkspace').getByText(/批量执行队列/).count(),3)
 
 }finally{await b.close()}
})().catch(e=>{console.error(e);process.exitCode=1})


