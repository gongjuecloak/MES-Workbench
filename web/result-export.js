const workbenchResultExport = (() => {
  const sections = {
    materialTrace:'#summary,#notice', upgrade:'#progress,#jobNotice,#eventList', route:'#summary,#progress,#jobNotice,#events',
    wipImport:'#resultCard', cleaner:'#view-repair,#view-trace,#view-history',
    molding:'#moldingBatchStatus,#moldingBatchRows', ipqc:'#jobList',
    ncr:'#lastResult,#batchErrors', prefixSeq:'#prefixSeqStatus,#prefixSeqRules,#prefixSeqUsage',
    flowCompare:'#smom,#legacy'
  };
  const visible = node => node.isConnected && node.getClientRects().length > 0;
  function content(node) {
    const copy = node.cloneNode(true);
    copy.querySelectorAll('button,input,select,textarea,script,style,[hidden],.hidden').forEach(child => child.remove());
    return copy.textContent.trim().replace(/[ 	]+/g,' ');
  }
  function previewRows(doc, name) {
    const root = name === 'prefixSeq' ? doc.getElementById('view-prefixSeq') :
      ['cleaner','molding'].includes(name) ? doc.getElementById('cleanerWorkspace') : doc.body;
    if (!root || !visible(root)) return [];
    const output = [];
    for (const table of root.querySelectorAll('table')) {
      if (!visible(table)) continue;
      const data = [...table.rows].filter(row => visible(row) && row.closest('tbody') &&
        !row.querySelector('.empty,[colspan]')).map(row => [...row.cells].map(content));
      if (!data.length) continue;
      if (output.length) output.push([]);
      for (const header of table.tHead?.rows || []) output.push([...header.cells].map(content));
      output.push(...data);
    }
    if (sections[name]) {
      for (const node of root.querySelectorAll(sections[name])) {
        if (!visible(node)) continue;
        const text = node.innerText.trim();
        if (!text) continue;
        output.push([], ...text.split('\n').map(line=>[line]));
      }
    }
    return output.filter((row,index)=>row.length||index>0);
  }
  function exportFile(doc, name, title) {
    const explicit = doc.defaultView.workbenchExportRows?.() || [];
    const rows = [...explicit, ...previewRows(doc,name)];
    if (!rows.length) return false;
    const quote = value => {
      let text = String(value ?? '');
      if (/^[\s]*[=+@-]|^[\t\r\n]/.test(text)) text = "'" + text;
      return '"'+text.replaceAll('"','""')+'"';
    };
    const csv = rows.map(row=>row.map(quote).join(',')).join('\r\n');
    const blob=new Blob(['\ufeff',csv],{type:'text/csv;charset=utf-8'});
    const url=URL.createObjectURL(blob);
    const link=document.createElement('a');
    link.href=url;
    link.download=title+'-'+new Date().toISOString().slice(0,10)+'.csv';
    link.click();
    if(typeof centers!=='undefined')centers.archive(link.download,blob);
    setTimeout(()=>URL.revokeObjectURL(url),1000);
    return true;
  }
  async function copySuccess(source,name) {
    const codes=[...new Set((source?.workbenchSuccessCodes?.(name)||[])
      .map(value=>String(value??'').trim()).filter(value=>value&&!/[\r\n]/.test(value)))];
    if(!codes.length)return 0;
    const text=codes.join('\n');
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      const previous=document.activeElement, field=document.createElement('textarea');
      field.style.cssText='position:fixed;top:0;opacity:0';
      field.value=text;
      document.body.append(field);
      try {
        field.select();
        if(!document.execCommand('copy'))throw Error('copy');
      } finally {
        field.remove();
        previous?.focus({preventScroll:true});
      }
    }
    return codes.length;
  }
  return {exportFile,copySuccess};
})();
