/**
 * 新旧 MES 工段收拨比对。纯 ES 模块，无网络请求、无第三方依赖。
 * 每次传入同一个业务日、同一个工段的两组已入账明细。
 * 旧 MES 以指定日期日报的接收、拨出明细为准，不能用流水时间再次过滤。
 * 新 MES 按看板取数，接收取本工段实际接收时间，拨交取本工段移转时间。
 * 时间窗口按越南时间 [当天 08:00, 次日 08:00)。检验、QC 不计入收拨。
 * 示例
 * import { reconcile } from './mes-reconcile.mjs'
 * const row = {sn:'0001', dir:'IN', model:'A', qty:1, time:'2026-12-17 09:00:00'}
 * const result = reconcile({day:'2026-12-17', stage:'胶合',
 *   oldRows:[row], newRows:[{...row,model:'B'}, {...row,dir:'OUT'}]})
 * // 同码异名 1 件，仅新 MES 拨交 1 件。
 *
 * sn 要保留前导零。dir 为 IN 接收或 OUT 拨交。qty 为正整数件数，省略时按 1 件。
 * id 可选，应为本系统内唯一的明细行 ID，同一方向、同一 ID 重复拉取只保留一次。
 * 无可靠行 ID 时须在取数层防止翻页重复。请勿把条码、单头 ID 当作行 ID。
 * time、wo、from、to、status 等原始信息会保留，供进一步追溯。
 * 两边都要完成全量分页并按原报表校验。查询失败时不能把空数组当成零产量。
 */
const directions = ['IN', 'OUT']
function clean(rows, side, day, stage) {
  if (!Array.isArray(rows)) throw Error(side + ' 明细未加载')
  const ids = new Map(), result = []
  for (const r of rows) {
    if (r.day != null && r.day !== day || r.stage != null && r.stage !== stage)
      throw Error(side + ' 明细含其他业务日或工段')
    if (typeof r.sn !== 'string' || !r.sn.trim() || !directions.includes(r.dir))
      throw Error(side + ' 缺少完整的字符串条码或收拨方向')
    const qty = r.qty === undefined ? 1 : Number(r.qty)
    if (!Number.isSafeInteger(qty) || qty <= 0) throw Error('需要正整数件数，条码 ' + r.sn)
    const model = String(r.model ?? '').trim() || (side === '新 MES' ? '编码规则未维护' : '旧 MES 型号为空')
    const line = {...r, sn:r.sn.trim(), model, qty}
    if (r.id != null && String(r.id).trim()) {
      const key = JSON.stringify([r.dir, String(r.id)])
      const sig = JSON.stringify([line.sn, model, qty, r.time, r.wo, r.from, r.to])
      if (ids.has(key)) {
        if (ids.get(key) !== sig) throw Error(side + ' 同一明细 ID 数据冲突 ' + r.id)
        continue
      }
      ids.set(key, sig)
    }
    result.push(line)
  }
  return result
}

export function reconcile({day, stage = '胶合', oldRows, newRows}) {
  if (!day || !stage) throw Error('请指定业务日和工段')
  const groups = new Map(), summary = new Map(), details = []
  const totals = {}
  for (const dir of directions) {
    totals[dir] = {old:0, new:0, delta:0, same:0, differentModel:0, onlyNew:0, onlyOld:0}
  }
  function stat(model, dir) {
    if (!summary.has(model)) {
      const counts = () => ({old:0, new:0, delta:0, onlyNew:0, onlyOld:0, unmatchedDelta:0,
        movedIn:0, movedOut:0})
      summary.set(model, {model, IN:counts(), OUT:counts()})
    }
    return summary.get(model)[dir]
  }
  for (const [side, rows] of [['old',clean(oldRows,'旧 MES',day,stage)], ['new',clean(newRows,'新 MES',day,stage)]]) {
    for (const row of rows) {
      const {sn, dir, model, qty} = row
      const key = JSON.stringify([sn,dir])
      if (!groups.has(key)) groups.set(key,{sn, dir, old:[], new:[]})
      groups.get(key)[side].push({row, left:qty})
      stat(model,dir)[side] += qty
      totals[dir][side] += qty
    }
  }
  // 时间只用于稳定展示。多次动作的配对用于核对数量，不能据此断定是同一轮操作。
  const sortTime = (a,b) => String(a.row.time ?? '').localeCompare(String(b.row.time ?? ''))
  for (const {sn,dir,old:os,new:ns} of groups.values()) {
    os.sort(sortTime)
    ns.sort(sortTime)
    const repeated = os.length > 1 || ns.length > 1
    function take(o,n) {
      const qty = Math.min(o?.left ?? Infinity, n?.left ?? Infinity)
      const kind = !o ? 'onlyNew' : !n ? 'onlyOld' : o.row.model === n.row.model ? 'same' : 'differentModel'
      if (o) o.left -= qty
      if (n) n.left -= qty
      totals[dir][kind] += qty
      if (kind === 'onlyNew') stat(n.row.model,dir).onlyNew += qty
      if (kind === 'onlyOld') stat(o.row.model,dir).onlyOld += qty
      if (kind === 'differentModel') {
        stat(n.row.model,dir).movedIn += qty
        stat(o.row.model,dir).movedOut += qty
      }
      details.push({sn,dir,qty,kind,repeated,old:o?.row ?? null,new:n?.row ?? null})
    }
    // 同一条码同一方向，先抵消同型号，再配对异名，最后保留两边剩余数量。
    for (const sameModelOnly of [true,false]) {
      for (const o of os) {
        if (!o.left) continue
        for (const n of ns) {
          if (!o.left) break
          if (n.left && (!sameModelOnly || n.row.model === o.row.model)) take(o,n)
        }
      }
    }
    for (const o of os) if (o.left) take(o,null)
    for (const n of ns) if (n.left) take(null,n)
  }
  const models = [...summary.values()].sort((a,b) => a.model.localeCompare(b.model))
  for (const dir of directions) {
    const t = totals[dir]
    t.delta = t.new - t.old
    if (t.delta !== t.onlyNew - t.onlyOld || t.old !== t.same + t.differentModel + t.onlyOld)
      throw Error('收拨数量不平衡')
    for (const m of models) {
      const a = m[dir]
      a.delta = a.new - a.old
      a.unmatchedDelta = a.onlyNew - a.onlyOld
      if (a.delta !== a.unmatchedDelta + a.movedIn - a.movedOut) throw Error('型号数量不平衡 ' + m.model)
    }
  }
  const rawDiff = models.filter(m => directions.some(dir => m[dir].delta !== 0))
  // 同型号双方各多一件、条码不同，即使相减为 0 也要显示。
  const barcodeDiff = models.filter(m => directions.some(dir => m[dir].onlyNew || m[dir].onlyOld))
  const differentModel = details.filter(r => r.kind === 'differentModel')
  const unmatched = details.filter(r => r.kind === 'onlyNew' || r.kind === 'onlyOld')
  return {day,stage,totals,models,rawDiff,barcodeDiff,differentModel,unmatched,details}
}
