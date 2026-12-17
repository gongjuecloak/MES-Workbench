// 行级差异：给「历史版本」与「最近更改 → 差异」共用。
// 采用 LCS；行数过多时退化为整体替换，避免 O(n*m) 拖慢页面。

export type DiffType = 'same' | 'add' | 'del'
export interface DiffRow {
  type: DiffType
  text: string
  beforeLine?: number
  afterLine?: number
}

function splitLines(s: string): string[] {
  if (!s) return []
  return s.replace(/\r\n/g, '\n').split('\n')
}

/** 返回 before → after 的逐行差异。 */
export function lineDiff(before: string, after: string): DiffRow[] {
  const a = splitLines(before)
  const b = splitLines(after)
  if (a.length * b.length > 1_200_000) {
    return [
      ...a.map(text => ({ type: 'del' as const, text })),
      ...b.map(text => ({ type: 'add' as const, text })),
    ]
  }
  const n = a.length
  const m = b.length
  // dp[i][j] = a[i..] 与 b[j..] 的最长公共子序列长度
  const dp: number[][] = Array.from({ length: n + 1 }, () => new Array<number>(m + 1).fill(0))
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1])
    }
  }
  const rows: DiffRow[] = []
  let i = 0, j = 0
  while (i < n && j < m) {
    if (a[i] === b[j]) {
      rows.push({ type: 'same', text: a[i], beforeLine: i + 1, afterLine: j + 1 })
      i++; j++
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      rows.push({ type: 'del', text: a[i], beforeLine: i + 1 })
      i++
    } else {
      rows.push({ type: 'add', text: b[j], afterLine: j + 1 })
      j++
    }
  }
  while (i < n) { rows.push({ type: 'del', text: a[i], beforeLine: i + 1 }); i++ }
  while (j < m) { rows.push({ type: 'add', text: b[j], afterLine: j + 1 }); j++ }
  return rows
}

/** 统计增删行数，用于「+3 −1」这类摘要。 */
export function diffStat(rows: DiffRow[]) {
  let add = 0, del = 0
  for (const r of rows) {
    if (r.type === 'add') add++
    else if (r.type === 'del') del++
  }
  return { add, del }
}
