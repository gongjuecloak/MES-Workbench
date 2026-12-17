'use strict'
const fs = require('node:fs')
const path = require('node:path')
const root = path.join(__dirname, '..')
const modules = ['shared','rules','card','upstream','inspection','transfer','molding','report','dispatch','request']
const source = modules.map(name => {
    const file = path.join(root,'pages',name+'.js')
    return '// pages/'+name+'.js\n'+fs.readFileSync(file,'utf8').trim()+'\n'
}).join('\n;\n')
new Function('employee', source) // syntax and duplicate declarations
if (require.main === module) {
    fs.mkdirSync(path.join(root,'obj'), {recursive:true})
    fs.writeFileSync(path.join(root,'obj','query.js'), source)
}
module.exports = source
