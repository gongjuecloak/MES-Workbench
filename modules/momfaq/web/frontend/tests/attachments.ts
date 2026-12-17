import './setup-dom.js'
import assert from 'node:assert/strict'
import {renderMarkdown} from '../src/services/markdown'
import {htmlToMarkdown} from '../src/services/html2md'

for (const path of ['html:guide.html','html:./html/guide.html','./html/guide.html','/html/guide.html']) {
  const html = renderMarkdown('[操作说明](' + path + ')')
  const el = document.createElement('div')
  el.innerHTML = html
  const link = el.querySelector('a')!
  assert.equal(link.getAttribute('href'), '/html/guide.html')
  assert.equal(link.target, '_blank')
  assert.ok(link.rel.includes('noopener'))
  assert.equal(htmlToMarkdown(html), '[操作说明](html:guide.html)')
}
assert.ok(!renderMarkdown('[bad](html:../private.html)').includes('href='))
assert.ok(!renderMarkdown('[bad](javascript:alert(1))').includes('href='))
assert.ok(!renderMarkdown('`[demo](html:guide.html)`').includes('<a '))
console.log('Attachment rendering and editor round trip passed')
