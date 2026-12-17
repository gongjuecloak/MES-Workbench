const fs=require('fs'),assert=require('node:assert/strict')
const script=fs.readFileSync('internal/upgrade/web/mold.html','utf8').split('<script>').pop().split('</script>')[0]
new Function(script)
const part=(start,end)=>script.slice(script.indexOf(start),script.indexOf(end,script.indexOf(start)))
eval(part('const now=', 'function save')+part('function failedCodes','$(\'failedCopy\').onclick')+`
const state={jobs:[],size:200},account="test"
append(Array.from({length:3580},(_,i)=>'P'+i))
assert.equal(state.jobs.length,18)
assert.equal(state.jobs.at(-1).items.length,180)
append(['P1','P2'])
assert.equal(state.jobs.length,18)
state.jobs[0].results=['failed','success','unknown','exists','inactive'].map(Status=>({Status}))
assert.deepEqual(failedCodes(),['P0'])
append(failedCodes(),true)
assert.deepEqual(state.jobs.at(-1).items,['P0'])
assert.deepEqual(failedCodes(),[])
`)
