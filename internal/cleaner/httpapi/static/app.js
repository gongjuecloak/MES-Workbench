/* 界面脚本。从 index.html 抽出，构建时内嵌进 exe，不额外分发文件。 */
(function () {
'use strict';

const $ = function (id) { return document.getElementById(id); };
const IN_WORKBENCH = !!document.getElementById('cleanerWorkspace');
// 只有业务参数进 localStorage。连接信息与密码一律由后端加密文件管理，绝不明文落浏览器。
// currentSeq 故意不在持久化字段里：它是「这张工单删完之后该写回多少」，
// 跟着工单走、不跟着人走。存下来会变成「上次填 1，这次还填 1」，
// 而推荐值又因为「手改过就不覆盖」永远盖不上，等于把自动推算废掉了。
const FIELDS = ['woNo', 'woNoSerial', 'businessNo', 'serialPrefix', 'serialCount', 'serialCol'];
const CONN_FIELDS = ['host', 'port', 'database', 'user', 'password', 'sslmode', 'sshHost', 'sshPort', 'sshUser', 'sshPassword', 'sshKeyFile'];
const LEGACY_CONN = ['host', 'port', 'database', 'user', 'sslmode', 'sshHost', 'sshPort', 'sshUser', 'sshKeyFile'];
const PL_SUB_DEFAULT = '需要先点上面的「预览打印记录」看过内容，这个勾选框才会解锁（默认永远是「不动」）。<br>勾选后按<b>工单号整单删除</b>——这张表按批次记起止流水号，没有逐条条码列，无法只删某一个号段。';

/* ================= 状态机 =================
   页面不是靠「哪个区块变绿」来判断能不能点，而是由这一份状态统一决定：
     conn : unknown | testing | ok | error      —— 未连接时只能配置/测试
     seg  : none | picked                       —— 未识别号段不能核对
     plan : none | preparing | ready | expired | used  —— 过期计划禁止执行
     exec : idle | running | done | failed      —— 执行中锁输入
*/
const M = { conn: 'unknown', seg: 'none', plan: 'none', exec: 'idle' };
let lastPreview = null;
let previewed = false;
let planId = '';
let lastPlanId = '';     // 已执行掉的计划号，成功后仍留在界面上便于对账
let seqSug = null;       // current_seq 推算结果（跟着上一次核对走）
let seqManual = false;   // 用户手动改过重置值：改过就不再自动覆盖
let scManual = false;    // 同上，针对 pmc_wo.serial_count
let planExpireAt = 0;
let planTimer = null;
let idemKey = '';
let staleLocked = false;
let vault = { configured: false, unlocked: false, admin: false, updatedAt: '' };
let connAdmin = false;
let connLocked = true;
let connHas = { db: false, ssh: false };
let plTableCols = [], plTableRows = [], plPreviewedWo = '';
let rbState = null, undoState = null;
let cfgCache = null;
let moldingState = null;
let moldingOperation = null;
let moldingBatch = null;
let moldingBatchRunning = false;
let moldingBatchDetailRequest = 0;
let moldingHistoryTimer;

function setM(patch) { Object.assign(M, patch); renderGates(); syncDock(); }

/* ================= 路由 ================= */
const VIEWS = {
  home: { t: '工作台', s: '当前环境、最近一次操作与本机备份状态' },
  repair: { t: '条码修复', s: '选择工单 → 识别数据 → 预览变更 → 确认修复 → 校验结果' },
  molding: { t: '成型过站', s: '输入条码 → 匹配入模任务和空闲资源 → MES 报工 → 自动解绑' },
  trace: { t: '条码追溯', s: '给一个条码，看它在各张表里的残留与归属' },
  prefixSeq: { t: '流水号调整', s: '按条码前缀查规则、按号段调整计数器' },
  history: { t: '修复与恢复', s: '撤销最近一次执行，或从历史备份选择性恢复' },
  settings: { t: '系统配置', s: '共享环境、数据库连接、运行参数与安全边界' },
  log: { t: '操作日志', s: '所有助手共用的工作台运行日志' }
};
let activeView = 'home';

let repairedCodes=[], tracedCodes=[], adjustedPrefixes=[];
window.addEventListener('workbench-session-reset',()=>{
  repairedCodes=[]; tracedCodes=[]; adjustedPrefixes=[]; moldingBatch=null;
});
window.workbenchSuccessCodes=function(name) {
  if(name==='molding')return filteredMoldingBatchItems().filter(x=>x.status==='success').map(x=>x.serialNo);
  if(name==='prefixSeq')return adjustedPrefixes;
  if(name==='cleaner')return activeView==='trace'?tracedCodes:activeView==='repair'?repairedCodes:[];
  return [];
};
function go(view) {
  if (view === 'conn') view = 'settings';
  if (!VIEWS[view]) view = 'home';
  if (view === 'settings' && $('view-conn').firstElementChild) {
    $('view-settings').insertBefore($('view-conn').firstElementChild, $('view-settings').children[1]);
  }
  activeView = view;
  document.querySelectorAll('.view').forEach(function (v) { v.classList.toggle('active', v.id === 'view-' + view); });
  document.querySelectorAll('.nav-item').forEach(function (b) { b.classList.toggle('active', b.dataset.view === view); });
  $('viewTitle').textContent = VIEWS[view].t;
  $('viewSub').textContent = VIEWS[view].s;
  document.querySelector('.dock').style.display = (view === 'repair') ? '' : 'none';
  if (!IN_WORKBENCH && location.hash !== '#/' + view) {
    try { history.replaceState(null, '', '#/' + view); } catch (e) { }
  }
  if (IN_WORKBENCH) document.querySelector('#cleanerWorkspace .body').scrollTop = 0;
  else window.scrollTo({ top: 0, behavior: 'auto' });
  if (view === 'home' && (!IN_WORKBENCH || !$('cleanerWorkspace').hidden)) { loadRecent(); }
  if (view === 'molding') { loadMoldingHistory(); }
  if (view === 'history') { loadBackups(); loadAudit(); }
  if (view === 'settings') { loadConfig(); loadConn().then(autoProbe); }
  if (view === 'log') { loadLog(); }
  if (IN_WORKBENCH) window.dispatchEvent(new CustomEvent('cleaner-view-change', { detail: view }));
}

document.querySelectorAll('.nav-item').forEach(function (b) {
  b.addEventListener('click', function () { go(b.dataset.view); });
});
document.querySelectorAll('[data-goto]').forEach(function (b) {
  b.addEventListener('click', function () { go(b.dataset.goto); });
});
window.addEventListener('workbench-cleaner-navigate', function (event) { go(event.detail); });
if ($('btnPlatformSession')) {
  $('btnPlatformSession').addEventListener('click', function () { window.dispatchEvent(new CustomEvent('platform-session-action')); });
}
// 直接改地址栏 hash 也要能切页（刷新后回到同一页）
if (!IN_WORKBENCH) {
  window.addEventListener('hashchange', function () {
    const v = (location.hash || '').replace('#/', '').replace('#', '');
    if (VIEWS[v] && v !== activeView) go(v);
  });
}

/* ================= 通用 UI ================= */
function esc(s) {
  return String(s == null ? '' : s).replace(/[&<>"]/g, function (c) {
    return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c];
  });
}
function toast(msg, type) {
  const el = document.createElement('div');
  el.className = 'toast' + (type ? ' ' + type : '');
  el.textContent = msg;
  $('toasts').appendChild(el);
  setTimeout(function () {
    el.style.transition = 'opacity .25s'; el.style.opacity = '0';
    setTimeout(function () { el.remove(); }, 260);
  }, 3400);
}
function busy(btn, on) {
  if (!btn) return;
  btn.classList.toggle('loading', !!on); btn.disabled = !!on;
}
function setConn(state, text) {
  const p = $('connPill'); p.dataset.state = state; $('connPillTxt').textContent = text;
  if (state === 'ok') setM({ conn: 'ok' });
  else if (state === 'busy') setM({ conn: 'testing' });
  else if (state === 'err') setM({ conn: 'error' });
}
function setPillTest(state, text) {
  const p = $('pillTest'); p.dataset.state = state; $('pillTestTxt').textContent = text;
}
function setStepPill(id, state, text) {
  const p = $(id);
  if (!p) return;
  p.dataset.state = state;
  p.querySelector('span').textContent = text;
}
function pad2(n) { return n < 10 ? '0' + n : '' + n; }
function clock(sec) {
  sec = Math.floor(sec || 0);
  if (sec < 0) sec = 0;
  return pad2(Math.floor(sec / 60)) + ':' + pad2(sec % 60);
}

/* ================= 存储 ================= */
function saveAll() {
  const o = {};
  FIELDS.forEach(function (f) { const el = $(f); if (el) o[f] = el.value; });
  // 「删除打印记录」不进 localStorage：破坏性选项，每次打开都必须由人重新勾选。
  try { localStorage.setItem('mes-cleaner', JSON.stringify(o)); } catch (e) { }
}
function loadAll() {
  try {
    const o = JSON.parse(localStorage.getItem('mes-cleaner') || '{}');
    if (o.password || o.sshPassword || o.host || o.sshHost) {
      const legacy = {};
      LEGACY_CONN.forEach(function (f) { if (o[f] != null) legacy[f] = o[f]; });
      delete o.password; delete o.sshPassword;
      LEGACY_CONN.forEach(function (f) { delete o[f]; });
      localStorage.setItem('mes-cleaner', JSON.stringify(o));
      LEGACY_CONN.forEach(function (f) {
        if (legacy[f] != null) { const el = $(f); if (el && !el.value) el.value = legacy[f]; }
      });
      setTimeout(function () { toast('已清除浏览器里的明文密码，请重新「加密保存到本机」', 'err'); }, 900);
    }
    // 旧版本把示例工单号写死并当成用户输入存了下来，这里一次性清掉。
    const SAMPLE = ['5133-261020075', '5133-260917006'];
    ['woNo', 'woNoSerial', 'businessNo'].forEach(function (f) {
      if (o[f] != null && SAMPLE.indexOf(String(o[f]).trim()) >= 0) o[f] = '';
    });
    // currentSeq 以前会被存下来，下次打开就当成「手动值」一直沿用，推荐值再也盖不上。
    // 现在它不参与持久化，这里顺手把遗留值从本地存储里删掉。
    if (o.currentSeq != null) {
      delete o.currentSeq;
      localStorage.setItem('mes-cleaner', JSON.stringify(o));
    }
    FIELDS.forEach(function (f) { if (o[f] != null) { const el = $(f); if (el) el.value = o[f]; } });
    if ($('delPrintLog')) $('delPrintLog').checked = false;
  } catch (e) { }
}

/* ================= 数据收集 ================= */
function collect() {
  // 锁定态下表单是空的（后端一个字段都不下发），只能用「请后端用已保存配置」。
  return {
    useSaved: !!vault.configured && !connAdmin,
    dsn: '',
    host: $('host').value.trim(),
    port: $('port').value.trim(),
    user: $('user').value.trim(),
    password: $('password').value.trim(),
    database: $('database').value.trim(),
    sslmode: $('sslmode').value.trim() || 'disable',
    sshHost: $('sshHost').value.trim(),
    sshPort: $('sshPort').value.trim(),
    sshUser: $('sshUser').value.trim(),
    sshPassword: $('sshPassword').value.trim(),
    sshKeyFile: $('sshKeyFile').value.trim(),
    woNo: $('woNo').value.trim(),
    woNoSerial: $('woNoSerial').value.trim(),
    businessNo: $('businessNo').value.trim(),
    serialPrefix: $('serialPrefix').value.trim(),
    segMergeExact: $('segMergeExact').value.trim(),
    segPrefix: $('segPrefix').value.trim(),
    segSeqId: parseInt($('segSeqId').value || '0', 10),
    serialCount: $('serialCount').value.trim() === '' ? -1 : parseInt($('serialCount').value || '0', 10),
    currentSeq: $('currentSeq').value.trim(),
    serialCol: $('serialCol').value.trim() || 'serial_no',
    delPrintLog: !!($('delPrintLog') && $('delPrintLog').checked)
  };
}

/* ================= 状态机 → 界面 ================= */
function segPicked() { return !!$('segPrefix').value.trim(); }
function planReady() { return M.plan === 'ready' && !!planId && Date.now() < planExpireAt; }
function running() { return M.exec === 'running'; }

// 计数器重置值这一行：自动 / 手动 / 手改到会重号，三种状态用颜色区分。
function gateSeqRow() {
  if (!seqSug) return { s: '', t: '计数器重置值', d: '未推算' };
  const v = Number(($('currentSeq').value || '').trim());
  const want = seqSug.suggested;
  if (!seqManual) {
    const tail = seqSug.mode === 'keep' ? '（维持现值，删的不是尾部）'
      : seqSug.mode === 'empty' ? '（整段清零）'
        : seqSug.mode === 'empty_hold' ? '（库里已无条码，维持现值防重号）'
          : seqSug.mode === 'inconsistent' ? '（数据不一致，请确认）' : '（剩余最大流水）';
    return { s: (seqSug.mode === 'inconsistent' || seqSug.mode === 'empty_hold') ? 'warn' : 'ok', t: '计数器重置值', d: '自动 ' + want + tail };
  }
  if (isNaN(v)) return { s: 'err', t: '计数器重置值', d: '手动值为空或非数字' };
  if (v === want) return { s: 'ok', t: '计数器重置值', d: '手动 ' + v + '（与推荐一致）' };
  // 删除作业允许按人工值回退计数器；保留醒目警告，但不阻断执行。
  if (seqSug.mode === 'empty_hold' && v < seqSug.oldSeq) {
    return { s: 'warn', t: '计数器重置值', d: '手动 ' + v + ' < 已分配 ' + seqSug.oldSeq + '，将按手动值执行删除' };
  }
  if (v < seqSug.keepMax) return { s: 'warn', t: '计数器重置值', d: '手动 ' + v + ' < 在用流水 ' + seqSug.keepMax + '，将按手动值执行删除' };
  return { s: 'warn', t: '计数器重置值', d: '手动 ' + v + '（推荐 ' + want + '）' };
}

function renderGates() {
  const seg = $('segPrefix').value.trim();
  const delRows = lastPreview ? (lastPreview.diff ? lastPreview.diff.delRows : 0) : null;
  const fuse = lastPreview ? (lastPreview.fuse || {}) : {};

  const rows = [
    { s: M.conn === 'ok' ? 'ok' : (M.conn === 'error' ? 'err' : ''), t: '数据库连接', d: M.conn === 'ok' ? '已连通' : (M.conn === 'testing' ? '连接中…' : '未连接') },
    { s: seg ? 'ok' : '', t: '号段已锁定', d: seg ? seg : '未选定' },
    { s: M.plan === 'ready' ? 'ok' : (M.plan === 'expired' ? 'err' : (M.plan === 'used' ? 'warn' : '')), t: '操作计划', d: M.plan === 'ready' ? ('有效 ' + clock((planExpireAt - Date.now()) / 1000)) : (M.plan === 'expired' ? '已过期' : (M.plan === 'used' ? '已使用' : '未生成')) },
    { s: lastPreview ? 'ok' : '', t: '只读核对', d: lastPreview ? '已核对' : '未核对' },
    { s: fuse.triggered ? 'warn' : (lastPreview ? 'ok' : ''), t: '删除量熔断', d: fuse.triggered ? (delRows + ' 行 > 阈值 ' + fuse.limit) : (lastPreview ? '未触发（阈值 ' + (fuse.limit || 300) + '）' : '—') },
    gateSeqRow(),
    { s: 'ok', t: '执行前备份', d: '自动写入 backups/' }
  ];

  const box = $('gateList');
  if (box) {
    box.innerHTML = rows.map(function (r) {
      const mark = r.s === 'ok' ? '✓' : (r.s === 'err' ? '!' : (r.s === 'warn' ? '!' : '·'));
      return '<div class="gate" data-s="' + r.s + '"><span class="gi">' + mark + '</span>' +
        '<span class="gt">' + esc(r.t) + '</span><span class="gd">' + esc(r.d) + '</span></div>';
    }).join('');
  }

  const canPreview = M.conn === 'ok' && segPicked() && !running();
  if ($('btnPreview')) $('btnPreview').disabled = !canPreview;
  if ($('btnRepreview')) $('btnRepreview').disabled = !canPreview;
  // 只有非数字才阻断；手动值低于已分配值仅警告，由操作者决定删除后的计数器值。
  const seqBlock = gateSeqRow().s === 'err' ? gateSeqRow().d : '';
  const canApply = planReady() && segPicked() && !running() && !seqBlock;
  if ($('btnApply')) $('btnApply').disabled = !canApply;
  if ($('btnApplyDock')) $('btnApplyDock').disabled = !canApply;

  let hint = '先填工单、抓号段，再做只读核对';
  if (M.conn !== 'ok') hint = '先在「系统配置」测试连接';
  else if (!segPicked()) hint = '先抓取并选定号段';
  else if (M.plan === 'expired') hint = '操作计划已过期，请重新核对';
  else if (M.plan === 'used') hint = '本次计划已执行，如需再执行请重新核对';
  else if (!lastPreview) hint = '点「只读核对」生成计划，核对通过后才能执行';
  else if (running()) hint = '正在执行，请勿关闭窗口';
  else if (seqBlock) hint = '不能执行：' + seqBlock;
  else if (planReady()) hint = '核对完成，可在有效期内执行';
  const h = $('dockHint');
  if (h) { h.textContent = hint; h.className = 'dock-hint' + (planReady() ? ' ok' : (M.plan === 'expired' ? ' warn' : '')); }
  if ($('applyHint')) $('applyHint').textContent = planReady() ? '计划有效，可以执行' : hint;

  // 执行中锁输入
  const lock = running();
  ['woNo', 'woNoSerial', 'businessNo', 'serialPrefix', 'serialCount', 'currentSeq', 'serialCol'].forEach(function (f) {
    const el = $(f); if (el) el.disabled = lock;
  });

  // 步骤胶囊只由状态机决定，避免「计划过期了第 3 步还绿着」
  if (running()) { setStepPill('pillStep3', 'warn', '执行中'); }
  else if (M.plan === 'expired') { setStepPill('pillStep3', 'err', '计划过期'); setStepPill('pillStep2', 'warn', '需重新核对'); }
  else if (M.plan === 'used') { setStepPill('pillStep3', 'ok', '已完成'); }
  else if (planReady()) { setStepPill('pillStep3', 'ok', '可执行'); setStepPill('pillStep2', 'ok', '已核对'); }
  else { setStepPill('pillStep3', 'idle', '未就绪'); }

  if ($('planTag')) {
    const shown = planId || (M.plan === 'used' ? lastPlanId : '');
    if (!shown) {
      $('planTag').textContent = '无操作计划';
      $('planTag').className = 'tag';
    } else if (M.plan === 'used') {
      $('planTag').textContent = shown + '（已执行）';
      $('planTag').className = 'tag ok';
    } else {
      $('planTag').textContent = shown;
      $('planTag').className = 'tag' + (planReady() ? ' brand' : (M.plan === 'expired' ? ' red' : ''));
    }
  }
  if ($('planExpire')) {
    if (M.plan === 'used') $('planExpire').textContent = '计划已用于本次执行';
    else if (M.plan === 'expired') $('planExpire').textContent = '计划已过期，必须重新核对';
    else if (!planId) $('planExpire').textContent = '—';
    else $('planExpire').textContent = '剩余有效期 ' + clock((planExpireAt - Date.now()) / 1000);
  }
}

function syncDock() {
  const wo = $('woNo').value.trim();
  const seg = $('segPrefix').value.trim();
  if ($('dockWo')) $('dockWo').textContent = wo || '未填写';
  if ($('dockSeg')) $('dockSeg').textContent = seg || '未选定';
  const del = lastPreview && lastPreview.diff ? lastPreview.diff.delRows : null;
  const d = $('dockDel');
  if (d) { d.textContent = del == null ? '—' : String(del); d.className = (del > 0 ? 'hot' : ''); }
  const st = $('dockState');
  if (st) {
    let t = '待核对', c = '';
    if (running()) { t = '执行中'; c = ' warn'; }
    else if (M.plan === 'used') { t = '已执行'; c = ' ok'; }
    else if (planReady()) { t = '可执行'; c = ' brand'; }
    else if (M.plan === 'expired') { t = '计划过期'; c = ' red'; }
    st.textContent = t; st.className = 'tag' + c;
  }
  // 工作台 KPI 同步
  if ($('hkWo')) $('hkWo').textContent = wo || '—';
  if ($('hkSeg')) $('hkSeg').textContent = seg || '—';
  if ($('hkDel')) $('hkDel').textContent = del == null ? '—' : String(del);
  if ($('hkPlan')) $('hkPlan').textContent = running() ? '执行中' : (planReady() ? '可执行' : (M.plan === 'expired' ? '已过期' : (M.plan === 'used' ? '已执行' : '未核对')));
}

function tickPlan() {
  if (!planId) return;
  if (M.plan === 'ready' && Date.now() >= planExpireAt) {
    setM({ plan: 'expired' });
    toast('操作计划已过期，请重新核对后再执行', 'err');
  } else if (M.plan === 'ready') {
    if ($('planExpire')) $('planExpire').textContent = '剩余有效期 ' + clock((planExpireAt - Date.now()) / 1000);
  }
}

/* ================= 作废旧计划 ================= */
/* ================= Independent prefix counter lookup ================= */
let prefixSeqRows = [];
let prefixSeqBusy = false;
let selectedGap = null;
function prefixSeqSelection() {
  return prefixSeqRows.find(row => String(row.id) === $('prefixSeqCounter').value);
}
function prefixSeqControls() {
  const row = prefixSeqSelection();
  $('prefixSeqQuery').disabled = $('prefixSeqInput').disabled = prefixSeqBusy;
  $('prefixSeqCounter').disabled = prefixSeqBusy || !prefixSeqRows.length;
  $('prefixSeqValue').disabled = prefixSeqBusy || !row;
  const value = Number($('prefixSeqValue').value);
  $('prefixSeqApply').disabled = prefixSeqBusy || !row || !$('prefixSeqValue').value ||
    !Number.isSafeInteger(value) || value < 0 || value === row.current || (row.hasCodes && value < row.current && (!selectedGap || value !== selectedGap.start-1));
}
async function prefixSeqPost(path, payload) {
  const response = await fetch('/cleaner/api/prefix-seq' + path, {
    method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(payload)
  });
  const data = await response.json();
  if (!response.ok) throw Error(data.error || '请求失败');
  return data;
}
function resetPrefixSeq() {
  adjustedPrefixes=[];
  prefixSeqRows = [];
  selectedGap = null;
  $('prefixSeqUsage').replaceChildren();
  $('prefixSeqMaterials').replaceChildren();
  $('prefixSeqCounter').replaceChildren(new Option('请选择号段', ''));
  $('prefixSeqValue').value = '';
  $('prefixSeqRules').replaceChildren();
  $('prefixSeqStatus').textContent = '';
  prefixSeqControls();
}
$('prefixSeqInput').oninput = resetPrefixSeq;
$('prefixSeqValue').oninput = prefixSeqControls;
$('prefixSeqCounter').onchange = () => {
  const row = prefixSeqSelection();
  $('prefixSeqValue').value = row ? String(row.current) : '';
  selectedGap = null;
  const panel = $('prefixSeqUsage');
  panel.replaceChildren();
  if (row) {
    $('prefixSeqStatus').textContent = row.usage ? '缺号按 1 到已用最高流水或当前计数值计算。' : '号段格式无法识别，暂不能分析缺号。';
    if (row.usage) {
      const used = document.createElement('p');
      used.textContent = '已用流水：'+(row.usage.used.map(range=>range.start+'–'+range.end).join('、')||'无');
      panel.append(used);
      for(const gap of row.usage.missing){
        const line=document.createElement('p');
        line.textContent='缺号 '+gap.start+'–'+gap.end+'，建议设置 '+(gap.start-1)+'，补打数量 '+(gap.end-gap.start+1)+' ';
        const choose=document.createElement('button');
        choose.type='button';choose.className='btn btn-ghost';choose.textContent='采用建议';
        choose.onclick=()=>{selectedGap=gap;$('prefixSeqValue').value=String(gap.start-1);prefixSeqControls()};
        line.append(choose);panel.append(line);
      }
    }
  }
  prefixSeqControls();
};
$('prefixSeqQuery').onclick = async () => {
  const prefix = $('prefixSeqInput').value.trim();
  resetPrefixSeq();
  if (!prefix) { $('prefixSeqStatus').textContent = '请输入条码前缀'; return; }
  prefixSeqBusy = true;
  prefixSeqControls();
  $('prefixSeqStatus').textContent = '正在查询规则和计数器…';
  try {
    const data = await prefixSeqPost('', {prefix});
    prefixSeqRows = data.counters;
    const table=document.createElement('table');
    table.innerHTML='<thead><tr><th>料号</th><th>条码数</th></tr></thead>';
    const body=table.createTBody();
    for(const material of data.materials||[]){
      const row=body.insertRow();
      row.insertCell().textContent=material.material||'未登记料号';
      row.insertCell().textContent=material.count;
    }
    $('prefixSeqMaterials').append(table);
    for (const rule of data.rules) {
      const row = document.createElement('p');
      row.textContent = [rule.code, rule.name, rule.example].filter(Boolean).join(' · ');
      $('prefixSeqRules').append(row);
    }
    for (const row of prefixSeqRows) {
      const label = [row.segment, 'ID ' + row.id, '当前值 ' + row.current, row.ruleCode, row.ruleName].filter(Boolean).join(' · ');
      $('prefixSeqCounter').add(new Option(label, String(row.id)));
    }
    $('prefixSeqStatus').textContent = prefixSeqRows.length
      ? '找到 '+data.rules.length+' 条规则、'+prefixSeqRows.length+' 条计数器，请选定号段'
      : data.rules.length ? '找到了规则，但当前租户未查到可调整的计数器。' : '未找到匹配的规则或计数器。';
  } catch (error) { $('prefixSeqStatus').textContent = error.message; }
  finally { prefixSeqBusy = false; prefixSeqControls(); }
};
$('prefixSeqApply').onclick = async () => {
  const submittedPrefix=$('prefixSeqInput').value.trim();
  const row = prefixSeqSelection(), after = Number($('prefixSeqValue').value);
  if (!row || $('prefixSeqApply').disabled) return;
  if (!confirm('确认将号段 '+row.segment+'（ID '+row.id+'）的 current_seq 从 '+row.current+' 改为 '+after+'？'+(selectedGap?' 本次补打数量必须为 '+(selectedGap.end-selectedGap.start+1)+'，补打后请核对并恢复到原计数上限。':''))) return;
  prefixSeqBusy = true;
  prefixSeqControls();
  try {
    const data = await prefixSeqPost('/apply', {prefix:$('prefixSeqInput').value.trim(), id:row.id, segment:row.segment, before:row.current, after, gapEnd:selectedGap&&after===selectedGap.start-1?selectedGap.end:0, confirm:true});
    resetPrefixSeq();
    adjustedPrefixes=[submittedPrefix];window.workQueues?.finish('prefixSeq',[{code:submittedPrefix,status:'success',message:data.backupDir}]);
    $('prefixSeqStatus').textContent = '修改成功，current_seq = '+after+'。备份：'+data.backupDir+'。'+(data.warning||'可在「修复与恢复」中查找该备份。');
  } catch (error) {
    resetPrefixSeq();
    $('prefixSeqStatus').textContent = error.message;
  } finally { prefixSeqBusy = false; prefixSeqControls(); }
};

/* ================= current_seq 重置值：自动推算 + 手动覆盖 =================
   口径：重置值 = 删完之后本号段在库里还剩的最大流水号（后端按条码去重算）。
   自动只是「默认帮你填」，任何时候手改都以手改的为准，但会标出来并重新核对。
*/
function paintSeqMode() {
  const el = $('seqMode'); if (!el) return;
  if (!seqSug) { el.dataset.mode = 'none'; el.textContent = '未推算'; return; }
  if (seqManual) {
    const v = ($('currentSeq').value || '').trim();
    const same = v !== '' && Number(v) === seqSug.suggested;
    el.dataset.mode = 'manual';
    el.textContent = same ? '手动（同推荐）' : '手动';
    return;
  }
  el.dataset.mode = 'auto';
  el.textContent = seqSug.mode === 'keep' ? '自动（维持不变）'
    : seqSug.mode === 'empty' ? '自动（整段清零）'
      : seqSug.mode === 'empty_hold' ? '自动（维持原值防重号）'
        : seqSug.mode === 'inconsistent' ? '自动（数据不一致）' : '自动';
}

function seqManualWarn(chosen) {
  if (!seqSug || isNaN(chosen)) return '';
  if (chosen === seqSug.suggested) return '';
  if (seqSug.mode === 'empty_hold' && chosen < seqSug.oldSeq) {
    return '手动值 ' + chosen + ' 小于这个号段已经分配到的 ' + seqSug.oldSeq +
      '。本次允许按手动值执行删除；后续重新发号前请确认旧标签已经作废。';
  }
  if (chosen < seqSug.keepMax) {
    return '手动值 ' + chosen + ' 小于本号段仍在使用的最大流水 ' + seqSug.keepMax + '。本次允许执行删除，请确认这是预期的计数器回退。';
  }
  return '手动值 ' + chosen + ' 与推荐值 ' + seqSug.suggested + ' 不一致（差 ' + (chosen - seqSug.suggested) + '）。';
}

function renderSeqHint() {
  const h = $('seqHint'); if (!h) return;
  if (!seqSug) return;
  const s = seqSug;
  let cls = 'seq-hint';
  if (s.mode === 'empty' || s.mode === 'empty_hold' || s.mode === 'inconsistent') cls += ' warn';
  else if (s.mode === 'auto') cls += ' ok';

  let html = esc(s.basis || '');
  if (s.notApplicable) {
    cls += ' warn';
    html = '<b>还没有在号段列表里选中具体那一条记录</b>：本次执行不会改动 sys_code_seq，' +
      '这里的推荐值只供参考。要改计数器就回去选一条再核对。' + html;
  }
  html += '<div style="margin-top:4px" class="mono">现值 ' + (s.hasOld ? s.oldSeq : '—') +
    ' · 删除唯一条码 ' + s.delDistinct + ' · 剩余 ' + s.keepRows +
    ' · 剩余最大流水 ' + s.keepMax + ' · 推荐 <b>' + s.suggested + '</b></div>';
  if (s.hasSerial) {
    html += '<div style="margin-top:4px" class="mono">serial_count 现值 ' + s.oldSerial +
      ' → 推荐 <b>' + s.serialSuggest + '</b>　' + esc(s.serialBasis || '') + '</div>';
  }

  if (seqManual) {
    const v = Number(($('currentSeq').value || '').trim());
    const w = seqManualWarn(v);
    if (w) { cls += ' warn'; html += '<div style="margin-top:4px">⚠ ' + esc(w) + '</div>'; }
    else if (!isNaN(v)) html += '<div style="margin-top:4px">手动值与推荐值一致。</div>';
  }
  if (s.risk) html += '<div style="margin-top:4px">' + esc(s.risk) + '</div>';
  h.className = cls;
  h.innerHTML = html;
}

// 把后端的推荐值落到界面上。用户已经手改过就不覆盖（除非输入框是空的）。
function applySeqSuggestion(sug, silent) {
  seqSug = (sug && sug.hasSeg) ? sug : null;
  if ($('btnAutoSeq')) $('btnAutoSeq').disabled = !seqSug || !!seqSug.notApplicable;
  if (!seqSug) { clearSeqSuggestion(); return; }

  // 没选定具体号段记录时 U2 根本不会生成：这时绝不能往输入框里填值，
  // 否则用户会以为「填了就会改」—— 正是要修掉的那种误导。
  if (seqSug.notApplicable) {
    $('currentSeq').value = '';
    seqManual = false;
  } else if (!seqManual || !($('currentSeq').value || '').trim()) {
    seqManual = false;
    $('currentSeq').value = String(seqSug.suggested);
    if (!silent && seqSug.autoFilled) toast('已按条码去重推算重填：current_seq = ' + seqSug.suggested, 'ok');
  }

  // serial_count 同一套规则：用户没动过才填推荐值。
  if ($('serialCount') && seqSug.hasSerial && !scManual) {
    $('serialCount').value = String(seqSug.serialSuggest);
    if (!silent && seqSug.serialFilled) toast('已按「现值 − 本次删除数」重填：serial_count = ' + seqSug.serialSuggest, 'ok');
  }
  if ($('btnAutoSc')) $('btnAutoSc').disabled = !seqSug.hasSerial;

  paintSeqMode();
  paintScMode();
  renderSeqHint();
}

// serial_count 的模式标签（自动 / 手动），与 current_seq 一致。
function paintScMode() {
  const el = $('scMode'); if (!el) return;
  if (!seqSug || !seqSug.hasSerial) { el.dataset.mode = 'none'; el.textContent = '未推算'; return; }
  if (scManual) {
    const v = ($('serialCount').value || '').trim();
    el.dataset.mode = 'manual';
    el.textContent = (v !== '' && Number(v) === seqSug.serialSuggest) ? '手动（同推荐）' : '手动';
    return;
  }
  el.dataset.mode = 'auto';
  el.textContent = seqSug.serialMode === 'zero' ? '自动（现值 0）'
    : seqSug.serialMode === 'keep' ? '自动（不变）' : '自动';
}

// 参数一变，上一次的推算就不再适用于当前参数，必须作废。
// keepValue=true 用于「用户正在改 currentSeq 本身」：保留他刚敲的值，只摘掉推荐依据。
function clearSeqSuggestion(msg, keepValue) {
  seqSug = null;
  if (!keepValue) {
    seqManual = false; $('currentSeq').value = '';
    scManual = false; if ($('serialCount')) $('serialCount').value = '';
  }
  if ($('btnAutoSeq')) $('btnAutoSeq').disabled = true;
  if ($('btnAutoSc')) $('btnAutoSc').disabled = true;
  paintSeqMode();
  paintScMode();
  const h = $('seqHint');
  if (h) {
    h.className = 'seq-hint';
    h.innerHTML = msg || '先点「只读核对」，程序会按<b>去重后的条码</b>推算重置值：删完之后本号段还剩的最大流水号。也可以手动改成别的值。';
  }
}

if ($('currentSeq')) {
  $('currentSeq').addEventListener('input', function () {
    seqManual = true;
    // 重置值不在 FIELDS 里（不持久化），所以作废旧计划要在这里自己做：
    // 值变了参数指纹就变了，留着旧计划只会在执行时被后端拒掉。
    if (previewed || planId) dropPlan('计数器重置值已变更', false, true);
    else if (seqSug) { paintSeqMode(); renderSeqHint(); renderGates(); }
    syncDock();
  });
}
if ($('serialCount')) {
  $('serialCount').addEventListener('input', function () {
    scManual = true;
    paintScMode();
    if (previewed || planId) dropPlan('serial_count 恢复值已变更', false, true);
    else renderGates();
    syncDock();
  });
}
if ($('btnAutoSc')) {
  $('btnAutoSc').onclick = function () {
    if (!seqSug || !seqSug.hasSerial) { toast('先做一次只读核对，才能推算 serial_count', 'err'); return; }
    scManual = false;
    $('serialCount').value = String(seqSug.serialSuggest);
    paintScMode();
    toast('已填入推荐值 ' + seqSug.serialSuggest, 'ok');
  };
}
if ($('btnAutoSeq')) {
  $('btnAutoSeq').onclick = function () {
    if (!seqSug) { toast('先做一次只读核对，才能按条码推算重置值', 'err'); return; }
    seqManual = false;
    $('currentSeq').value = String(seqSug.suggested);
    paintSeqMode();
    renderSeqHint();
    toast('已填入推荐值 ' + seqSug.suggested, 'ok');
  };
}

function dropPlan(reason, quiet, keepSeqValue) {
  const old = planId;
  planId = ''; planExpireAt = 0; lastPreview = null; previewed = false;
  if (M.plan !== 'used') M.plan = 'none';
  $('previewBody').style.display = 'none';
  $('previewError').innerHTML = '';
  if ($('previewStatus')) { $('previewStatus').className = 'status'; $('previewStatus').textContent = '只读 SELECT，不改任何数据'; }
  setStepPill('pillStep2', 'idle', '待核对');
  if (keepSeqValue) {
    // 只是重置值本身变了：推荐值是按条码算的，跟这个值无关，留着；
    // 但操作计划必须作废（参数指纹变了），要重新核对才能执行。
    paintSeqMode(); renderSeqHint();
  } else {
    clearSeqSuggestion('');
  }
  renderGates(); syncDock();
  if (old) {
    fetch('/cleaner/api/plan/discard', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ planId: old, reason: reason || '参数变更' })
    }).catch(function () { });
  }
  if (!quiet && reason) toast(reason + '，之前的核对结果已作废', 'err');
}

/* ================= 密码可见 ================= */
document.querySelectorAll('.pw-btn').forEach(function (b) {
  b.onclick = function () {
    const inp = $(b.dataset.pw); if (!inp) return;
    const show = inp.type === 'password';
    inp.type = show ? 'text' : 'password';
    b.style.color = show ? 'var(--brand)' : '#8B95A4';
  };
});

/* ================= 连接信息：加密保存 / 解锁 / 修改 ================= */
function setConnLocked(locked) {
  connLocked = locked;
  $('connBody').classList.toggle('conn-locked', locked);
  CONN_FIELDS.forEach(function (f) { const el = $(f); if (el) el.disabled = locked; });
}

function renderVaultBar() {
  const bar = $('vaultBar'), edit = $('btnVaultEdit'), save = $('btnVaultSave'), keybtn = $('btnVaultKey');
  const masked = !!vault.configured && !connAdmin;
  $('connBody').classList.toggle('masked', masked);
  $('pgTag').textContent = vault.shared ? '共享连接 · 每 15 秒同步' : '本机连接 · Windows 用户保护';
  $('btnSettingsKey').hidden = !!vault.shared;
  $('keyPwWrap').hidden = !!vault.shared;
  $('sshKeyFile').closest('label').hidden = !!vault.shared;
  if (vault.shared) $('sshKeyFile').value = '';
  keybtn.style.display = (!vault.shared && vault.configured && connAdmin) ? '' : 'none';

  if (!vault.configured) {
    bar.dataset.state = 'none';
    $('vaultText').textContent = '连接信息尚未保存';
    $('vaultMeta').textContent = vault.problem || (vault.shared ? '管理员首次保存后请离线保管 .key，切勿放在共享盘' : '填好后点右侧按钮，加密存到本机');
    edit.style.display = 'none';
    save.textContent = vault.shared ? '加密保存到共享盘' : '加密保存到本机';
    save.style.display = vault.problem ? 'none' : '';
    setConnLocked(!!vault.problem);
    return;
  }
  if (!connAdmin) {
    bar.dataset.state = 'hidden';
    $('vaultText').textContent = (vault.shared ? '共享' : '本机') + '连接已加密保存 · 已锁定';
    $('vaultMeta').textContent = (vault.source === 'bundled' ? '可直接连库' : (vault.updatedAt || ''))
      + (vault.hasKey ? ' · 出示密钥文件可查看和修改' : ' · 尚未绑定密钥文件');
    edit.style.display = ''; edit.textContent = '解锁管理';
    save.style.display = 'none';
    setConnLocked(true);
    return;
  }
  bar.dataset.state = 'saved';
  $('vaultText').textContent = '已解锁 · 可查看与修改';
  $('vaultMeta').textContent = (vault.updatedAt || '') + (vault.hasKey ? ' · 已绑定密钥文件' : ' · 未绑定密钥文件') + ' · 用完建议重新锁定';
  edit.style.display = ''; edit.textContent = '重新锁定';
  save.style.display = ''; save.textContent = '保存修改';
  setConnLocked(false);
}

async function loadConn() {
  try {
    const r = await fetch('/api/platform/connection');
    const d = await r.json();
    if (!r.ok) return;
    vault = d.status || {};
    connAdmin = !!d.admin;
    const cfg = d.config || null;
    if (cfg) {
      connHas = { db: !!cfg.hasDbPassword, ssh: !!cfg.hasSshPassword };
      $('host').value = cfg.host || ''; $('port').value = cfg.port || '5432';
      $('database').value = cfg.database || ''; $('user').value = cfg.user || '';
      $('sslmode').value = cfg.sslmode || 'disable';
      $('sshHost').value = cfg.sshHost || ''; $('sshPort').value = cfg.sshPort || '22';
      $('sshUser').value = cfg.sshUser || ''; $('sshKeyFile').value = cfg.sshKeyFile || '';
      $('password').value = ''; $('sshPassword').value = '';
      $('password').placeholder = connHas.db ? '•••••• 留空 = 不修改' : '未设置';
      $('sshPassword').placeholder = connHas.ssh ? '•••••• 留空 = 不修改' : '未设置';
    } else if (vault.configured) {
      ['host', 'port', 'database', 'user', 'sslmode', 'sshHost', 'sshPort', 'sshUser', 'sshKeyFile'].forEach(function (k) {
        const el = $(k); if (el) el.value = '';
      });
      $('password').value = ''; $('sshPassword').value = '';
      $('password').placeholder = '•••••• 已加密保存';
      $('sshPassword').placeholder = '•••••• 已加密保存';
    }
    renderVaultBar();
    refreshHomeConn();
  } catch (e) { /* 后端未就绪时静默 */ }
}

function refreshHomeConn() {
  const db = $('homeDb');
  if (!db) return;
  if (vault.configured) {
    db.textContent = '已保存连接';
    $('homeDbMeta').textContent = M.conn === 'ok' ? '已通过连通性测试' : '尚未在本次会话测试';
  } else {
    db.textContent = '未配置';
    $('homeDbMeta').textContent = '在「系统配置」里填写并保存';
  }
}

/* 解锁弹窗：优先读密钥文件（.key），旧配置可以退回主密码。 */
let keyResolver = null;
function askKey() {
  return new Promise(function (resolve) {
    keyResolver = resolve;
    $('keyFile').value = ''; $('keyInput').value = '';
    $('keyErr').style.display = 'none';
    $('keyModal').classList.add('show');
    setTimeout(function () { try { $('keyFile').focus(); } catch (e) { } }, 30);
  });
}
function closeKey(v) {
  $('keyModal').classList.remove('show');
  const r = keyResolver; keyResolver = null; if (r) r(v);
}
$('keyCancel').onclick = function () { closeKey(null); };
$('keyModal').onclick = function (e) { if (e.target === $('keyModal')) closeKey(null); };
$('keyInput').onkeydown = function (e) { if (e.key === 'Enter') { e.preventDefault(); $('keyOk').click(); } };
$('keyOk').onclick = async function () {
  const fail = function (m) { $('keyErr').textContent = m; $('keyErr').style.display = ''; };
  $('keyErr').style.display = 'none';
  const f = $('keyFile').files[0];
  if (f) {
    try {
      const text = await f.text();
      if (!text.trim()) return fail('这个文件是空的');
      closeKey({ keyContent: text, masterPassword: '' });
    } catch (e) { fail('读取密钥文件失败：' + e.message); }
    return;
  }
  const pw = $('keyInput').value;
  if (pw) return closeKey({ keyContent: '', masterPassword: pw });
  fail('请选择密钥文件，或输入旧版主密码');
};

$('btnVaultEdit').onclick = async function () {
  if (connAdmin) {
    try { await fetch('/api/platform/connection/lock', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' }); } catch (e) { }
    connAdmin = false;
    await loadConn();
    toast('已重新锁定，连接信息恢复不可见', 'ok');
    return;
  }
  if (!vault.configured) return;
  const cred = await askKey();
  if (!cred) return;
  const r = await fetch('/api/platform/connection/unlock', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(cred)
  });
  const d = await r.json();
  if (!r.ok) { toast(d.error || '解锁失败', 'err'); return; }
  connAdmin = true;
  await loadConn();
  toast('已解锁，可以查看和修改连接信息', 'ok');
};

$('btnVaultSave').onclick = async function () {
  const config = {
    host: $('host').value.trim(), port: $('port').value.trim(),
    database: $('database').value.trim(), user: $('user').value.trim(),
    password: $('password').value.trim(), sslmode: $('sslmode').value.trim() || 'disable',
    sshHost: $('sshHost').value.trim(), sshPort: $('sshPort').value.trim() || '22',
    sshUser: $('sshUser').value.trim(), sshPassword: $('sshPassword').value.trim(),
    sshKeyFile: $('sshKeyFile').value.trim()
  };
  if (!config.host && !config.sshHost) { toast('主机与 SSH 主机不能都为空', 'err'); return; }
  const body = { masterPassword: '', config: config };
  if (vault.configured && !connAdmin) {
    const cred = await askKey();
    if (!cred) return;
    body.keyContent = cred.keyContent;
    body.masterPassword = cred.masterPassword;
  }
  busy($('btnVaultSave'), true);
  try {
    const r = await fetch('/api/platform/connection/save', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
    const d = await r.json();
    if (!r.ok) { toast(d.error || '保存失败', 'err'); return; }
    connAdmin = true;
    vault = d.status || vault;
    $('password').value = ''; $('sshPassword').value = '';
    await loadConn();
    if (d.keyContent) {
      downloadText(d.keyFileName || 'MES连接密钥.key', d.keyContent);
      showKeyOnce(d.keyContent, d.keyFileName || 'MES连接密钥.key');
    } else {
      toast('已保存连接信息', 'ok');
    }
    probeSaved();
  } catch (e) { toast('网络错误：' + e.message, 'err'); }
  finally { busy($('btnVaultSave'), false); }
};

$('btnVaultKey').onclick = async function () {
  if (!connAdmin) { toast('请先解锁再生成密钥文件', 'err'); return; }
  if (!confirm('生成新的密钥文件后，旧的密钥文件会立即失效。\n确定继续吗？')) return;
  busy($('btnVaultKey'), true);
  try {
    const r = await fetch('/api/platform/connection/keygen', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
    const d = await r.json();
    if (!r.ok) { toast(d.error || '生成失败', 'err'); return; }
    const name = d.fileName || 'MES连接密钥.key';
    downloadText(name, d.content);
    showKeyOnce(d.content, name);
    await loadConn();
  } catch (e) { toast('网络错误：' + e.message, 'err'); }
  finally { busy($('btnVaultKey'), false); }
};
$('btnSettingsKey').onclick = function () { go('settings'); $('btnVaultKey').click(); };

function downloadText(name, text) {
  try {
    const blob = new Blob([text], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url; a.download = name;
    document.body.appendChild(a); a.click(); a.remove();
    setTimeout(function () { URL.revokeObjectURL(url); }, 3000);
  } catch (e) { /* 下载被拦时还有弹窗兜底 */ }
}

function showKeyOnce(content, name) {
  const m = $('keyOnceModal');
  $('keyOnceFile').value = name;
  $('keyOnceBody').value = content;
  $('keyOnceOk').onclick = function () { m.classList.remove('show'); };
  $('keyOnceCopy').onclick = async function () {
    try { await navigator.clipboard.writeText(content); toast('密钥内容已复制', 'ok'); }
    catch (e) { toast('复制失败，请手动选中复制', 'err'); }
  };
  $('keyOnceDl').onclick = function () { downloadText(name, content); };
  m.classList.add('show');
}

async function probeSaved() {
  if (!vault.configured) return;
  try {
    const r = await fetch('/api/platform/connection/probe', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
    const d = await r.json();
    if (!r.ok) {
      setPillTest('err', '已保存但连不上');
      toast('已保存，但用这份配置连不上：' + (d.error || '未知原因'), 'err');
      return;
    }
    setPillTest('ok', '已保存 · 已验证');
    setConn('ok', '已连接');
    toast('已保存的配置验证通过', 'ok');
  } catch (e) { /* 自检失败不影响保存结果 */ }
}

/* 启动自检：用磁盘上已保存的配置连一次库（只读），把顶栏状态点亮。
   连不上不阻塞使用 —— 仍然可以去「系统配置」改配置再测。 */
async function autoProbe() {
  if (!vault.configured || M.conn === 'ok') return;
  setConn('busy', '连接中');
  try {
    const r = await fetch('/api/platform/connection/probe', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
    const d = await r.json();
    if (!r.ok) {
      setConn('err', '连不上');
      setPillTest('err', '已保存但连不上');
      return;
    }
    const full = String(d.version || '');
    const m = full.match(/PostgreSQL\s+[\d.]+/);
    setConn('ok', m ? m[0] : 'PostgreSQL');
    setPillTest('ok', '已连接');
    refreshHomeConn();
  } catch (e) { setConn('err', '连接异常'); }
}

/* ================= 测试连接 ================= */
$('btnTest').onclick = async function () {
  const ts = $('testStatus');
  ts.className = 'status'; ts.textContent = '正在建立隧道并连接…';
  setPillTest('busy', '测试中'); setConn('busy', '连接中');
  busy($('btnTest'), true);
  try {
    const r = await fetch('/api/platform/connection/test', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(collect()) });
    const d = await r.json();
    if (!r.ok) {
      let msg = d.error || '连接失败';
      if (/refused|no such host|actively refused|timeout/i.test(msg) && !$('sshHost').value.trim()) {
        msg += '\n提示：数据库若在远程，请填写「SSH 隧道」，主机保持 127.0.0.1。';
      }
      ts.className = 'status err'; ts.textContent = '✕ ' + msg;
      setPillTest('err', '连接失败'); setConn('err', '连接失败');
      toast('连接失败，到「操作日志」看原因', 'err');
      return;
    }
    const full = String(d.version || '');
    const m = full.match(/PostgreSQL\s+[\d.]+/);
    const ver = m ? m[0] : (full.split(',')[0] || 'PostgreSQL');
    ts.className = 'status ok'; ts.textContent = '✓ 连接成功  |  ' + (full.split(',')[0] || ver);
    setPillTest('ok', '已连接'); setConn('ok', ver);
    setStepPill('pillStep1', 'ok', '已连接');
    toast('连接成功：' + (ver || 'PostgreSQL'), 'ok');
    refreshHomeConn(); renderGates();
  } catch (e) {
    ts.className = 'status err'; ts.textContent = '网络错误：' + e.message;
    setPillTest('err', '失败'); setConn('err', '网络错误');
  } finally { busy($('btnTest'), false); }
};

/* ================= 工作台 ================= */
async function loadConfig() {
  loadLegacyTransferConfig();
  loadMoldingConfig();
  loadReleaseNotes();
  try {
    const r = await fetch('/api/platform/config');
    const d = await r.json();
    if (!r.ok) return;
    cfgCache = d;
    if ($('sideVer')) $('sideVer').textContent = d.version || d.versionDetail || '';
    if ($('sideOperator')) $('sideOperator').textContent = '操作员 · ' + (d.operator || '—');
    if ($('sbLastOp')) { /* 由 loadRecent 填 */ }
    const tb = $('cfgTable');
    if (tb) {
      const rows = [
        ['程序版本', d.version || '—'],
        ['源码提交', d.rev || '—'],
        ['构建时间', d.buildTime || '—'],
        ['操作员', d.operator || '—'],
        ['单次删除阈值', (d.deleteLimit || 300) + ' 行（超过要二次确认工单号末四位）'],
        ['操作计划有效期', (d.planTTL || 600) + ' 秒'],
        ['MES API 请求超时', (d.httpTimeout || 30) + ' 秒（所有生产助手共用）'],
        ['语句超时', (d.statementTimeout || 0) + ' 毫秒'],
        ['日志保留', (d.logRetentionDays || 30) + ' 天（所有助手共用同一日志）'],
        ['备份目录', d.backupDir || '—'],
        ['日志目录', d.logDir || '—'],
        ['当前日志文件', d.logPath || '—'],
        ['连接信息', (d.vault && d.vault.configured) ? ('已保存 · ' + (d.vault.updatedAt || '')) : '未保存']
      ];
      tb.innerHTML = '<tbody>' + rows.map(function (r) {
        return '<tr><td>' + esc(r[0]) + '</td><td>' + esc(r[1]) + '</td></tr>';
      }).join('') + '</tbody>';
    }
  } catch (e) { }
}

async function loadReleaseNotes() {
  if (!$('releaseNotes')) return;
  try {
    const r = await fetch('/api/platform/changelog');
    if (!r.ok) throw new Error('读取失败');
    const text = await r.text(), versions = [];
    let current = null;
    text.split(/\r?\n/).forEach(function (line) {
      const heading = line.match(/^##\s+([^\s]+)\s+-\s+(.+)$/);
      if (heading) { current = { version: heading[1], date: heading[2], items: [] }; versions.push(current); return; }
      const item = line.match(/^[-*]\s+(.+)$/);
      if (item && current) current.items.push(item[1]);
    });
    if (!versions.length) { $('releaseNotes').textContent = text; return; }
    $('releaseNotes').innerHTML = '<div class="release-timeline">' + versions.map(function (version, index) {
      return '<section class="release-item' + (index === 0 ? ' current' : '') + '"><i class="release-dot" aria-hidden="true"></i>' +
        '<div class="release-head"><b>v' + esc(version.version) + '</b><time>' + esc(version.date) + '</time>' + (index === 0 ? '<span class="release-current">当前版本</span>' : '') + '</div>' +
        '<ul>' + version.items.map(function (item) { return '<li>' + esc(item) + '</li>'; }).join('') + '</ul></section>';
    }).join('') + '</div>';
  } catch (e) { $('releaseNotes').textContent = '更新记录暂时无法加载。'; }
}

async function loadMoldingConfig() {
  if (!$('moldingTargetProcess')) return;
  try {
    const r = await fetch('/api/platform/molding'), d = await r.json();
    if (!r.ok) throw new Error(d.error || '读取失败');
    $('moldingMode').value = d.mode || 'mes-first';
    $('moldingTargetProcess').value = d.targetProcess || '入模成型';
    $('moldingEmpId').value = d.empId ?? 876;
    $('moldingWorkstationId').value = d.workstationId ?? 102;
    $('moldingCfgEquipmentCode').value = d.equipmentCode || '8CXXXXXXXX-X';
    $('moldingGenericMold').value = d.genericMold || 'FCM-XXX-XXX-X';
    $('moldingFormingProcess').value = d.formingProcess || '210';
    $('moldingConfigStatus').textContent = d.mode === 'local-first'
      ? '本地优先：先由本地台账判定任务、模具、设备和员工，再问 MES。'
      : 'MES 优先：以官方扫码为唯一判定，固定资源取后台配置。';
  } catch (e) { $('moldingConfigStatus').textContent = '读取失败：' + e.message; }
}

if ($('btnMoldingConfigSave')) $('btnMoldingConfigSave').onclick = async function () {
  const button = this, status = $('moldingConfigStatus');
  try {
    busy(button, true); status.textContent = '正在保存…';
    const r = await fetch('/api/platform/molding', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        mode: $('moldingMode').value,
        targetProcess: $('moldingTargetProcess').value.trim(),
        empId: Number($('moldingEmpId').value),
        workstationId: Number($('moldingWorkstationId').value),
        equipmentCode: $('moldingCfgEquipmentCode').value.trim(),
        genericMold: $('moldingGenericMold').value.trim(),
        formingProcess: $('moldingFormingProcess').value.trim()
      })
    });
    const d = await r.json();
    if (!r.ok) throw new Error(d.error || '保存失败');
    const saved = d.config || d;
    status.textContent = '已保存：' + (saved.mode === 'local-first' ? '本地优先' : 'MES 优先') + '，员工 ' + saved.empId + ' / 工位 ' + saved.workstationId + '。';
    resetMoldingPlan();
    toast('成型校验规则已保存', 'ok');
  } catch (e) { status.textContent = '保存失败：' + e.message; toast('成型校验规则保存失败', 'err'); }
  finally { busy(button, false); }
};

async function loadLegacyTransferConfig() {
  if (!$('legacyTransferBase')) return;
  try {
    const r = await fetch('/api/platform/legacy-transfer');
    const d = await r.json();
    if (!r.ok) throw new Error(d.error || '读取失败');
    $('legacyTransferBase').value = d.baseUrl || '';
    $('legacyTransferPath').value = d.apiPath || '';
    $('legacyTransferTimeout').value = d.timeoutSeconds || 10;
    $('legacyTransferStatus').textContent = '配置已加载；保存后新任务立即使用。';
  } catch (e) { $('legacyTransferStatus').textContent = '读取失败：' + e.message; }
}

if ($('btnLegacyTransferSave')) $('btnLegacyTransferSave').onclick = async function () {
  const button = this, status = $('legacyTransferStatus');
  try {
    busy(button, true); status.textContent = '正在保存…';
    const r = await fetch('/api/platform/legacy-transfer', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({
      baseUrl: $('legacyTransferBase').value.trim(), apiPath: $('legacyTransferPath').value.trim(), timeoutSeconds: Number($('legacyTransferTimeout').value)
    }) });
    const d = await r.json();
    if (!r.ok) throw new Error(d.error || '保存失败');
    status.textContent = '保存成功，新生成的任务将使用这份配置。'; toast('旧系统拨交配置已保存', 'ok');
  } catch (e) { status.textContent = '保存失败：' + e.message; toast(e.message, 'err'); }
  finally { busy(button, false); }
};

async function loadRecent() {
  const box = $('homeRecent');
  if (!box) return;
  try {
    const r = await fetch('/cleaner/api/backups');
    const d = await r.json();
    if (!r.ok) { box.innerHTML = '<div class="empty">' + esc(d.error || '加载失败') + '</div>'; return; }
    const list = d.backups || [];
    const done = list.filter(function (b) { return b.finished; });
    if ($('homeBak')) $('homeBak').textContent = list.length ? (list.length + ' 个') : '无';
    if ($('homeBakMeta')) $('homeBakMeta').textContent = done.length ? ('其中 ' + done.length + ' 次执行成功') : '每次执行都会生成独立备份';
    const badge = $('bakBadge');
    if (badge) { badge.style.display = list.length ? '' : 'none'; badge.textContent = list.length; }

    if (done.length) {
      const b = done[0];
      if ($('homeLastOp')) $('homeLastOp').textContent = (b.opId || b.dir.replace('backup-', '')) ;
      if ($('homeLastOpMeta')) $('homeLastOpMeta').textContent = (b.woNo || '—') + ' · 删 ' + (b.delRows || 0) + ' 行 · ' + (b.stamp || '');
      if ($('sbLastOp')) $('sbLastOp').innerHTML = '<b>最近操作</b>' + esc(b.opId || b.stamp || '—') + ' · 删 ' + (b.delRows || 0) + ' 行';
    } else if ($('sbLastOp')) {
      $('sbLastOp').innerHTML = '<b>最近操作</b>无';
    }

    if (!list.length) {
      box.innerHTML = '<div class="empty">还没有任何备份 —— 执行过一次清理后才会产生。</div>';
      return;
    }
    let html = '<div class="tbl"><div class="scroll" style="max-height:none"><table><thead><tr>' +
      '<th>时间</th><th>操作 ID</th><th>工单</th><th>号段</th><th>删除</th><th>状态</th><th></th></tr></thead><tbody>';
    list.slice(0, 6).forEach(function (b) {
      const st = b.hasManifest ? (b.finished ? '<span class="chip ok">执行成功</span>' : '<span class="chip warn">未确认成功</span>') : '<span class="chip">旧备份</span>';
      html += '<tr><td>' + esc(b.stamp || b.dir) + '</td><td>' + esc(b.opId || '—') + '</td>' +
        '<td>' + esc(b.woNo || '—') + '</td><td>' + esc(b.segPrefix || '—') + '</td>' +
        '<td class="' + (b.delRows ? 'num-del' : 'num-zero') + '">' + (b.delRows || 0) + '</td>' +
        '<td class="txt">' + st + '</td>' +
        '<td class="txt"><button class="btn btn-ghost btn-sm" data-openhist="1">查看</button></td></tr>';
    });
    html += '</tbody></table></div></div>';
    box.innerHTML = html;
    box.querySelectorAll('[data-openhist]').forEach(function (btn) {
      btn.onclick = function () { go('history'); };
    });
  } catch (e) {
    box.innerHTML = '<div class="empty">网络错误：' + esc(e.message) + '</div>';
  }
}

/* ================= 01 工单与号段 ================= */
function needWo() {
  if ($('woNo').value.trim()) return true;
  $('previewError').innerHTML = '<div class="err">请先填写主工单号 wo_no，再继续。</div>';
  toast('主工单号为空', 'err');
  try { $('woNo').focus(); } catch (e) { }
  return false;
}

function resetPrintLog(msg) {
  plTableCols = []; plTableRows = []; plPreviewedWo = '';
  $('plResult').innerHTML = '';
  const cb = $('delPrintLog');
  if (cb) { cb.checked = false; cb.disabled = true; }
  const st = $('plStatus');
  if (st) { st.className = 'status'; st.textContent = msg || '先预览一次，看清这批打印批次再决定删不删'; }
  const sub = $('plSub'); if (sub) sub.innerHTML = PL_SUB_DEFAULT;
  syncDock();
}

$('btnPrintLog').onclick = async function () {
  const wo = $('woNo').value.trim();
  if (!wo) { toast('主工单号为空', 'err'); try { $('woNo').focus(); } catch (e) { } return; }
  const st = $('plStatus');
  busy($('btnPrintLog'), true);
  st.className = 'status'; st.textContent = '正在查询 mes_label_print_log（只读）…';
  try {
    const r = await fetch('/cleaner/api/printlog', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(collect()) });
    const d = await r.json();
    if (!r.ok) {
      resetPrintLog();
      st.className = 'status err'; st.textContent = '✕ 预览失败：' + (d.error || ('HTTP ' + r.status));
      return;
    }
    plTableCols = d.cols || []; plTableRows = d.rows || []; plPreviewedWo = d.woNo || wo;
    renderPrintLogTable(d);
    const cb = $('delPrintLog');
    if ((d.total || 0) > 0) {
      cb.disabled = false;
      st.className = 'status ok'; st.textContent = '✓ 读到 ' + (d.total || 0) + ' 条打印记录（未做任何改动）';
      $('plSub').innerHTML = '已预览到 <b>' + (d.total || 0) + '</b> 条打印批次。不勾 = 不动；勾选后按<b>工单号整单删除</b>。';
    } else {
      cb.disabled = true; cb.checked = false;
      st.className = 'status'; st.textContent = '该工单没有打印记录，不需要删除';
      $('plSub').innerHTML = PL_SUB_DEFAULT;
    }
    dropPlan('打印记录已重新预览', true);
  } catch (e) {
    resetPrintLog();
    st.className = 'status err'; st.textContent = '✕ 网络错误：' + e.message;
  } finally { busy($('btnPrintLog'), false); }
};

function renderPrintLogTable(d) {
  const cols = d.cols || [], rows = d.rows || [], total = d.total || 0;
  if (!total) {
    $('plResult').innerHTML = '<div class="empty" style="margin-top:10px">该工单在 mes_label_print_log 里没有打印记录。</div>';
    return;
  }
  let html = '<div class="tbl" style="margin-top:12px">';
  html += '<div class="tbl-h"><span>mes_label_print_log</span><span class="meta">' + esc(d.woNo || '') + ' · 共 ' + total + ' 条</span></div>';
  html += '<div class="scroll"><table><thead><tr>';
  cols.forEach(function (c) { html += '<th>' + esc(c) + '</th>'; });
  html += '</tr></thead><tbody>';
  rows.forEach(function (r) {
    html += '<tr>';
    r.forEach(function (v) { html += '<td>' + esc(v) + '</td>'; });
    html += '</tr>';
  });
  html += '</tbody></table></div>';
  if ((d.shown || rows.length) < total) html += '<div class="more">仅显示前 ' + (d.shown || rows.length) + ' / 共 ' + total + ' 条。</div>';
  html += '</div>';
  $('plResult').innerHTML = html;
  enhanceTables($('plResult'));
}

/* ================= 抓取号段 ================= */
$('btnDetect').onclick = async function () {
  if (!needWo()) return;
  if (M.conn !== 'ok') { toast('请先到「系统配置」测试一次连接', 'err'); go('settings'); return; }
  dropPlan('', true);
  $('segResult').innerHTML = ''; $('segMergeExact').value = ''; $('segSeqId').value = '';
  $('segPrefix').value = ''; $('segPrefixView').value = '';
  setM({ seg: 'none' });
  const st = $('detectStatus');
  st.className = 'status'; st.textContent = '正在从工单流水号定位号段…';
  busy($('btnDetect'), true);
  try {
    const r = await fetch('/cleaner/api/detect', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(collect()) });
    const d = await r.json();
    if (!r.ok) { st.className = 'status err'; st.textContent = '✕ ' + (d.error || '抓取失败'); return; }
    renderSegments(d);
    const n = (d.segments || []).length;
    st.className = n ? 'status ok' : 'status';
    st.textContent = n ? ('✓ 抓到 ' + n + ' 个候选号段，请点选一条') : '没有抓到号段，请确认工单号';
    if (n) toast('抓到 ' + n + ' 个候选号段，请自己点选', 'ok');
  } catch (e) { st.className = 'status err'; st.textContent = '✕ 网络错误：' + e.message; }
  finally { busy($('btnDetect'), false); }
};

function renderSegments(d) {
  let html = '';
  if (d.warnings && d.warnings.length) {
    html += '<div class="alert alert-warn" style="margin-top:10px"><span class="ico">!</span><div><b>号段提示</b><ul>' +
      d.warnings.map(function (w) { return '<li>' + esc(w) + '</li>'; }).join('') + '</ul></div></div>';
  }
  if (!d.segments || !d.segments.length) {
    html += '<div class="seg-chosen">没有抓到号段：请确认工单号填对，且该工单已产生流水号。</div>';
    $('segResult').innerHTML = html; return;
  }
  html += '<div class="seg-list">';
  d.segments.forEach(function (s) {
    const total = (s.sources || []).reduce(function (a, x) { return a + (x.rows || 0); }, 0);
    html += '<div class="seg-item"><div class="seg-item-h"><b>' + esc(s.prefix) + '</b>' +
      (total ? ('<span class="chip">合计 ' + total + ' 条</span>') : '') +
      '<span class="meta">' + (s.sources || []).map(function (x) { return esc(x.table) + ' ' + x.rows + ' 条'; }).join(' · ') + '</span></div>' +
      '<div class="seg-samples">样例 ' + (s.samples || []).map(esc).join('　') + '</div>';
    if (!s.codeSeqs || !s.codeSeqs.length) {
      html += '<div class="empty">该号段在 sys_code_seq 里没有记录，无法重置。</div>';
    } else {
      s.codeSeqs.forEach(function (cs) {
        html += '<label class="seg-opt"><input type="radio" name="segPick" data-seg="' + esc(cs.segMerge) + '"' +
          ' data-id="' + cs.id + '" data-cur="' + cs.currentSeq + '" data-prefix="' + esc(s.prefix) + '" />' +
          '<code>' + esc(cs.segMerge) + '</code>' +
          '<span class="chip">current_seq ' + cs.currentSeq + '</span>' +
          '<span class="chip">id ' + cs.id + '</span></label>';
      });
    }
    html += '</div>';
  });
  html += '</div>';
  html += '<div id="segChosen" class="seg-chosen">尚未选择 —— 请点选上面任意一条记录，选定后才会锁定删除范围</div>';
  $('segResult').innerHTML = html;

  document.querySelectorAll('input[name="segPick"]').forEach(function (el) {
    el.onchange = function () {
      $('segMergeExact').value = el.dataset.seg;
      $('segSeqId').value = el.dataset.id;
      $('segPrefix').value = el.dataset.prefix || '';
      $('segPrefixView').value = el.dataset.prefix || '';
      const tip = $('segChosen');
      if (tip) {
        tip.className = 'seg-chosen picked';
        tip.innerHTML = '已选定 <b>' + esc(el.dataset.seg) + '</b>（id ' + el.dataset.id + ' · 当前 current_seq ' + el.dataset.cur + '）<br>' +
          '只会更新这一条记录；删除范围限定为 <b>' + esc(el.dataset.prefix || '') + '</b> 开头的条码，同工单其它号段不会被删。';
      }
      $('currentSeq').placeholder = '该号段当前是 ' + el.dataset.cur + '，填要恢复到的整数';
      setM({ seg: 'picked', plan: 'none' });
      setStepPill('pillStep1', 'ok', '号段已锁定');
      $('step1Hint').textContent = '号段已锁定：删除范围限定为 ' + (el.dataset.prefix || '') + ' 开头的条码。';
      dropPlan('号段已变更', true);
      renderGates(); syncDock();
    };
  });
}

/* ================= 02 只读核对 ================= */
$('btnPreview').onclick = async function () { await doPreview(); };
$('btnRepreview').onclick = async function () { await doPreview(); };

async function doPreview() {
  if (!needWo()) return;
  if (!segPicked()) { toast('请先抓取并选定号段', 'err'); go('repair'); return; }
  if (M.conn !== 'ok') { toast('请先测试连接', 'err'); go('settings'); return; }
  // 第三个参数保住用户手填的重置值：重新核对就是要拿它去算，不能先抹掉。
  dropPlan('', true, true);
  setM({ plan: 'preparing' });
  $('previewError').innerHTML = '';
  const st = $('previewStatus');
  st.className = 'status'; st.textContent = '正在查询这几张表（只读，不会改动任何数据）…';
  busy($('btnPreview'), true); busy($('btnRepreview'), true);
  try {
    const r = await fetch('/cleaner/api/preview', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(collect()) });
    const d = await r.json();
    if (!r.ok) {
      $('previewError').innerHTML = '<div class="err">' + esc(d.error || '请求失败') + '</div>';
      st.className = 'status err'; st.textContent = '✕ 核对失败';
      setM({ plan: 'none' });
      if (d.code === 'no_segment') setM({ seg: 'none' });
      return;
    }
    renderPreview(d);
    applySeqSuggestion(d.seqSuggestion);
    planId = d.planId || '';
    lastPlanId = planId;
    planExpireAt = Date.now() + (d.ttlSec || 600) * 1000;
    setM({ plan: 'ready' });
    setStepPill('pillStep1', 'ok', '号段已锁定');
    setStepPill('pillStep2', 'ok', '已核对');
    setStepPill('pillStep3', 'ok', '可执行');
    $('step1Hint').textContent = '号段与工单已确认，可以核对数据。';
    st.className = 'status ok';
    st.textContent = '✓ 核对完成：' + (d.selects || []).length + ' 张表，计划 ' + planId;
    toast('核对完成：' + d.diff.delRows + ' 行将被删除，计划 ' + planId, 'ok');
    go('repair');
    setTimeout(function () { $('sec2').scrollIntoView({ behavior: 'smooth', block: 'start' }); }, 60);
  } catch (e) {
    $('previewError').innerHTML = '<div class="err">网络错误：' + esc(e.message) + '</div>';
    st.className = 'status err'; st.textContent = '✕ 网络错误';
    setM({ plan: 'none' });
  } finally {
    busy($('btnPreview'), false); busy($('btnRepreview'), false);
    renderGates();
  }
}

function renderPreview(data) {
  lastPreview = data;
  previewed = true;
  $('previewBody').style.display = '';

  const diff = data.diff || { tables: [], counters: [], links: [], delRows: 0, keepRows: 0, hitRows: 0 };
  $('kpiHit').textContent = diff.hitRows || 0;
  $('kpiDel').textContent = diff.delRows || 0;
  $('kpiKeep').textContent = diff.keepRows || 0;
  $('kpiKeepMeta').textContent = (diff.keepRows || 0) > 0 ? '不会被删' : '本次没有跨号段保留';
  $('kpiCtr').textContent = (diff.counters || []).length;
  $('kpiDelMeta').textContent = (data.fuse && data.fuse.triggered) ? ('超过阈值 ' + data.fuse.limit + '，需二次确认') : '按所选号段';

  // 预警
  let w = '';
  if (data.warnings && data.warnings.length) {
    w = '<div class="alert alert-warn"><span class="ico">!</span><div><b>执行前请先看这些预警（' + data.warnings.length + ' 条）</b><ul>' +
      data.warnings.map(function (x) { return '<li>' + esc(x) + '</li>'; }).join('') + '</ul></div></div>';
  }
  if (data.fuse && data.fuse.triggered) {
    w += '<div class="alert alert-danger"><span class="ico">!</span><div><b>删除量熔断已触发</b>本次要删 ' + data.fuse.delRows +
      ' 行，超过单次阈值 ' + data.fuse.limit + ' 行；执行时除确认词外，还要输入工单号末四位。</div></div>';
  }
  $('diffWarnings').innerHTML = w;

  renderDiffPane(diff);
  renderLinksPane(diff);
  renderCountersPane(diff);
  renderRawPane(data.selects || []);
  renderPlanPane(data.plan || []);
  applyGlobalFilter();
  syncDock(); renderGates();
}

function renderDiffPane(diff) {
  const rows = diff.tables || [];
  let html = '<div class="tbl"><div class="tbl-h"><span>按数据表汇总</span>' +
    '<span class="meta">' + rows.length + ' 张表 · 删除 ' + (diff.delRows || 0) + ' 行 / 保留 ' + (diff.keepRows || 0) + ' 行</span></div>';
  if (!rows.length) {
    html += '<div class="empty">本次没有命中任何业务表。</div>';
  } else {
    html += '<div class="scroll" style="max-height:none"><table><thead><tr>' +
      '<th>数据表</th><th>分类</th><th>命中</th><th>预计删除</th><th>保留</th><th>条码起止（本号段）</th><th>条码样例</th></tr></thead><tbody>';
    rows.forEach(function (t) {
      const cls = t.category === 'printlog' ? '<span class="chip warn">打印记录</span>' : '<span class="chip">业务记录</span>';
      const lo = t.delMin || '', hi = t.delMax || '';
      const range = (lo && hi) ? (esc(lo) + ' ~ ' + esc(hi)) : (esc(lo || hi) || '—');
      const sm = (t.samples || []).slice(0, 3).map(esc).join('　') || '—';
      html += '<tr>' +
        '<td class="txt"><b>' + esc(t.table) + '</b>' + (t.note ? '<div style="font-weight:400;color:var(--faint);font-size:10.5px;margin-top:2px;max-width:340px;white-space:normal">' + esc(t.note) + '</div>' : '') + '</td>' +
        '<td class="txt">' + cls + '</td>' +
        '<td>' + (t.hit || 0) + '</td>' +
        '<td class="' + ((t.delete || 0) > 0 ? 'num-del' : 'num-zero') + '">' + (t.delete || 0) + '</td>' +
        '<td class="' + ((t.keep || 0) > 0 ? 'num-keep' : 'num-zero') + '">' + (t.keep || 0) + '</td>' +
        '<td>' + range + '</td>' +
        '<td style="font-size:10.5px;color:var(--muted)"><span style="display:inline-block;max-width:300px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;vertical-align:bottom">' + sm + '</span></td></tr>';
    });
    html += '</tbody></table></div>';
  }
  html += '</div>';
  html += '<p class="note">数字全部来自这次真实查询；条码起止只统计<b>本号段</b>会被删掉的部分。执行为单事务，失败整体回滚。</p>';
  $('pane-diff').innerHTML = html;
  enhanceTables($('pane-diff'));
}

function renderLinksPane(diff) {
  const rows = diff.links || [];
  let html = '<div class="tbl"><div class="tbl-h"><span>同一条码的跨表关联</span>' +
    '<span class="meta">基于本次取样的前 200 行 · 共 ' + (diff.linkTotal || 0) + ' 个条码</span></div>';
  if (!rows.length) {
    html += '<div class="empty">没有可关联的条码（或本次只涉及打印批次）。</div>';
  } else {
    html += '<div class="scroll"><table><thead><tr><th>条码 / 流水号</th><th>出现表数</th><th>涉及数据表</th><th>处理提示</th></tr></thead><tbody>';
    rows.forEach(function (g) {
      const n = (g.tables || []).length;
      const tip = n >= 2 ? '<span class="chip del">多处残留</span>' : '<span class="chip">单表</span>';
      html += '<tr><td>' + esc(g.serial) + '</td><td class="' + (n >= 2 ? 'num-del' : '') + '">' + n + '</td>' +
        '<td style="font-size:10.5px">' + (g.tables || []).map(esc).join('　') + '</td>' +
        '<td class="txt">' + tip + '</td></tr>';
    });
    html += '</tbody></table></div>';
    if ((diff.linkTotal || 0) > rows.length) html += '<div class="more">仅显示前 ' + rows.length + ' 个，导出/筛选后可继续查看。</div>';
  }
  html += '</div>';
  html += '<p class="note">「出现表数 ≥ 2」说明同一个条码在多张表里都有记录；如果只想清掉业务表而保留打印记录，请确认打印记录勾选框是关闭的。</p>';
  $('pane-links').innerHTML = html;
  enhanceTables($('pane-links'));
}

function renderCountersPane(diff) {
  const rows = diff.counters || [];
  let html = '<div class="tbl"><div class="tbl-h"><span>计数器变更（与业务记录删除分开）</span>' +
    '<span class="meta">' + rows.length + ' 项</span></div>';
  if (!rows.length) {
    html += '<div class="empty">本次没有计数器变更。</div>';
  } else {
    html += '<div class="scroll" style="max-height:none"><table><thead><tr>' +
      '<th>表</th><th>定位</th><th>字段</th><th>执行前</th><th>执行后</th><th>变化</th></tr></thead><tbody>';
    rows.forEach(function (c) {
      const chg = c.changed ? '<span class="chip warn">会变更</span>' : '<span class="chip">无变化</span>';
      html += '<tr><td>' + esc(c.table) + '</td><td>' + esc(c.key || '—') + '</td><td>' + esc(c.field) + '</td>' +
        '<td>' + esc(c.before || '—') + '</td><td><b>' + esc(c.after || '—') + '</b></td>' +
        '<td class="txt">' + chg + (c.note ? '<div style="font-weight:400;color:var(--faint);font-size:10.5px;margin-top:2px;white-space:normal;max-width:320px">' + esc(c.note) + '</div>' : '') + '</td></tr>';
    });
    html += '</tbody></table></div>';
  }
  html += '</div>';
  html += '<p class="note">计数器是 UPDATE，不是 DELETE：删条码不会自动把流水号退回去，所以这里单独列出「改之前 / 改之后」，请确认恢复值填对。</p>';
  $('pane-counters').innerHTML = html;
  enhanceTables($('pane-counters'));
}

function renderRawPane(sels) {
  let html = '';
  if (!sels.length) { html = '<div class="empty">没有查询结果。</div>'; }
  sels.forEach(function (s) {
    html += '<div class="tbl"><div class="tbl-h"><span>' + esc(s.label) + '</span><span class="meta">' + s.key + ' · 命中 ' + s.count + ' 行</span></div>';
    if (s.count > 0 && s.rows && s.rows.length) {
      html += '<div class="scroll"><table><thead><tr>';
      s.cols.forEach(function (c) { html += '<th>' + esc(c) + '</th>'; });
      html += '</tr></thead><tbody>';
      s.rows.forEach(function (r) {
        html += '<tr>';
        r.forEach(function (v, i) {
          const cn = s.cols[i] || '';
          const cls = cn.indexOf('will_delete') === 0 ? ' class="num-del"' : (cn.indexOf('will_keep') === 0 ? ' class="num-keep"' : '');
          html += '<td' + cls + '>' + esc(v) + '</td>';
        });
        html += '</tr>';
      });
      html += '</tbody></table></div>';
      if (s.count > s.rows.length) html += '<div class="more">仅显示前 ' + s.rows.length + ' / 共 ' + s.count + ' 行；执行时备份 CSV 含全部。</div>';
    } else {
      html += '<div class="empty">（无数据）</div>';
    }
    html += '</div>';
  });
  $('pane-raw').innerHTML = html;
  enhanceTables($('pane-raw'));
}

function renderPlanPane(plan) {
  let html = '<div class="plan-list">';
  plan.forEach(function (p) {
    const cls = p.key[0] === 'D' ? 'del' : (p.key[0] === 'U' ? 'upd' : '');
    html += '<div class="plan-item ' + cls + '"><div class="plan-top">' +
      '<span class="k">' + esc(p.key) + '</span><span>' + esc(p.label) + '</span>' +
      '<span class="chip' + (cls === 'del' ? ' del' : '') + '" style="margin-left:auto">预计影响 ' + p.estCount + ' 行</span></div>' +
      '<code>' + esc(p.sql) + '</code>' +
      '<div class="plan-args">' + (p.args || []).map(function (a, i) { return '$' + (i + 1) + ' = ' + esc(String(a)); }).join('　') + '</div></div>';
  });
  html += '</div>';
  html += '<p class="note">以上语句尚未执行。执行时后端会重新数一遍行数并校验计划，不一致就中止。</p>';
  $('pane-plan').innerHTML = html;
}

/* ================= 标签页 / 筛选 / 复制 / 导出 ================= */
document.querySelectorAll('#diffTabs .tab').forEach(function (b) {
  b.onclick = function () {
    document.querySelectorAll('#diffTabs .tab').forEach(function (x) { x.classList.toggle('active', x === b); });
    document.querySelectorAll('#view-repair .panel').forEach(function (p) {
      p.classList.toggle('active', p.id === 'pane-' + b.dataset.tab);
    });
    applyGlobalFilter();
  };
});

$('diffSearch').addEventListener('input', applyGlobalFilter);

function applyGlobalFilter() {
  const k = ($('diffSearch').value || '').trim().toLowerCase();
  const pane = document.querySelector('#view-repair .panel.active');
  if (!pane) return;
  pane.querySelectorAll('table tbody tr').forEach(function (tr) {
    const ok = !k || tr.textContent.toLowerCase().indexOf(k) >= 0;
    tr.classList.toggle('hide', !ok);
  });
}

function paneData() {
  const pane = document.querySelector('#view-repair .panel.active');
  if (!pane) return { cols: [], rows: [] };
  const out = { cols: [], rows: [] };
  pane.querySelectorAll('.tbl').forEach(function (tbl) {
    const cols = [].slice.call(tbl.querySelectorAll('thead th')).map(function (t) { return t.textContent.trim(); });
    const trs = [].slice.call(tbl.querySelectorAll('tbody tr')).filter(function (tr) { return !tr.classList.contains('hide'); });
    if (!cols.length) return;
    if (out.cols.length && out.cols.join('|') === cols.join('|')) {
      // 同结构的多张表合并成一张，导出后可以直接排序筛选
    } else if (out.cols.length) {
      out.rows.push([]);
      out.rows.push([tbl.querySelector('.tbl-h span') ? tbl.querySelector('.tbl-h span').textContent : '']);
      out.rows.push(cols);
    } else {
      out.cols = cols;
    }
    trs.forEach(function (tr) {
      out.rows.push([].slice.call(tr.children).map(function (td) { return td.textContent.trim(); }));
    });
  });
  return out;
}

$('btnCopyPane').onclick = async function () {
  const d = paneData();
  if (!d.rows.length) { toast('当前视图没有可复制的内容', 'err'); return; }
  const text = [d.cols.join('\t')].concat(d.rows.map(function (r) { return r.join('\t'); })).join('\n');
  try {
    await navigator.clipboard.writeText(text);
    toast('已复制当前视图（' + d.rows.length + ' 行）', 'ok');
  } catch (e) { toast('复制失败，请用「导出 CSV」', 'err'); }
};

$('btnExportPane').onclick = function () {
  const d = paneData();
  if (!d.rows.length) { toast('当前视图没有可导出的内容', 'err'); return; }
  const name = 'MES核对_' + (($('woNo').value.trim() || 'work') + '_' + (new Date().toISOString().slice(0, 16).replace(/[:T-]/g, '')));
  downloadText(name + '.csv', '\ufeff' + toCSV(d.cols, d.rows.filter(function (r) { return r.length; })));
  toast('已导出 ' + d.rows.length + ' 行', 'ok');
};

function tableData(tbl) {
  const cols = [].slice.call(tbl.querySelectorAll('thead th')).map(function (t) { return t.textContent.trim(); });
  const trs = [].slice.call(tbl.querySelectorAll('tbody tr')).filter(function (tr) { return !tr.classList.contains('hide'); });
  return { cols: cols, rows: trs.map(function (tr) { return [].slice.call(tr.children).map(function (td) { return td.textContent; }); }) };
}
function csvEscape(v) {
  const s = String(v == null ? '' : v);
  return /[",\n\r]/.test(s) ? '"' + s.replace(/"/g, '""') + '"' : s;
}
function toCSV(cols, rows) {
  const head = cols.map(csvEscape).join(',');
  const body = rows.filter(function (r) { return r && r.length; }).map(function (r) {
    const line = [];
    for (let i = 0; i < cols.length; i++) line.push(csvEscape(r[i] == null ? '' : r[i]));
    return line.join(',');
  });
  return [head].concat(body).join('\r\n') + '\r\n';
}

// 每张结果表自带本地筛选、导出与单元格点击复制（纯前端，不重新查库）。
function enhanceTables(root) {
  if (!root) return;
  root.querySelectorAll('.tbl').forEach(function (tbl) {
    if (tbl.dataset.enh) return;
    tbl.dataset.enh = '1';
    const h = tbl.querySelector('.tbl-h'); if (!h) return;
    const tools = document.createElement('div');
    tools.className = 'tbl-tools';
    tools.innerHTML = '<input class="tbl-q" placeholder="筛选本表…" autocomplete="off" />' +
      '<span class="tbl-hit"></span>' +
      '<button class="btn btn-ghost btn-sm tbl-exp" type="button">导出</button>';
    h.appendChild(tools);
    const q = tools.querySelector('.tbl-q'), hit = tools.querySelector('.tbl-hit');
    const rows = function () { return [].slice.call(tbl.querySelectorAll('tbody tr')); };
    const applyFilter = function () {
      const k = q.value.trim().toLowerCase();
      let shown = 0;
      rows().forEach(function (tr) {
        const ok = !k || tr.textContent.toLowerCase().indexOf(k) >= 0;
        tr.classList.toggle('hide', !ok);
        if (ok) shown++;
      });
      hit.textContent = k ? (shown + ' / ' + rows().length + ' 行') : '';
    };
    q.addEventListener('input', applyFilter);
    applyFilter();
    tools.querySelector('.tbl-exp').onclick = function () {
      const d = tableData(tbl);
      const name = ((h.querySelector('span') || {}).textContent || 'table').replace(/[\\/:*?"<>|]/g, '_');
      downloadText(name + '.csv', '\ufeff' + toCSV(d.cols, d.rows));
      toast('已导出当前可见的 ' + d.rows.length + ' 行', 'ok');
    };
    tbl.addEventListener('click', async function (e) {
      const td = e.target.closest('td'); if (!td) return;
      if (td.classList.contains('txt')) return;
      const v = td.textContent;
      if (!v || v === '—') return;
      try {
        await navigator.clipboard.writeText(v);
        td.classList.add('copied');
        setTimeout(function () { td.classList.remove('copied'); }, 450);
        toast('已复制：' + (v.length > 26 ? v.slice(0, 26) + '…' : v), 'ok');
      } catch (err) { toast('复制失败，请手动选中该单元格', 'err'); }
    });
  });
}

/* ================= 03 确认与执行 ================= */
// 确认弹窗里的计数器一行：把「用什么值、从多少变成多少、是自动还是手填」写死在这里。
function confirmSeqFact() {
  if (!seqSug || !seqSug.hasSeg) return '';
  const v = ($('currentSeq').value || '').trim();
  if (!v) return '<div class="fact wide"><span>current_seq 重置</span><b style="font-size:11px">未填写（本次不改计数器？）</b></div>';
  const from = seqSug.hasOld ? seqSug.oldSeq : '—';
  const src = seqManual ? '手动' : '自动';
  const cls = (seqSug.mode === 'empty' || (Number(v) < seqSug.keepMax)) ? ' danger' : '';
  return '<div class="fact wide' + cls + '"><span>current_seq 重置（' + src + '）</span><b style="font-size:11px">' +
    from + ' → ' + esc(v) + (Number(v) === seqSug.suggested ? '（= 推荐值）' : '（推荐 ' + seqSug.suggested + '）') + '</b></div>';
}

function openConfirm() {
  if (!needWo()) return;
  if (!segPicked()) { toast('请先选定号段：未锁定号段时删除会波及该工单所有条码', 'err'); return; }
  if (M.plan === 'expired') { toast('操作计划已过期，请重新核对', 'err'); return; }
  if (!lastPreview || !planReady()) { toast('请先点「只读核对」生成计划', 'err'); return; }
  const diff = lastPreview.diff || {};
  const dels = (lastPreview.plan || []).filter(function (p) { return p.key[0] === 'D'; });
  const ups = (lastPreview.plan || []).filter(function (p) { return p.key[0] === 'U'; }).length;
  const delPl = $('delPrintLog').checked;
  const plTotal = (diff.tables || []).filter(function (t) { return t.category === 'printlog'; }).reduce(function (a, t) { return a + (t.delete || 0); }, 0);

  if (delPl && plPreviewedWo && plPreviewedWo !== $('woNo').value.trim()) {
    toast('打印记录预览的是工单 ' + plPreviewedWo + '，与当前工单不一致，请重新预览', 'err');
    return;
  }

  $('confirmFacts').innerHTML =
    '<div class="fact danger"><span>将删除</span><b>' + (diff.delRows || 0) + ' 行</b></div>' +
    '<div class="fact"><span>将更新</span><b>' + ups + ' 步</b></div>' +
    '<div class="fact ' + ((diff.keepRows || 0) > 0 ? 'ok' : '') + '"><span>保留（其它号段）</span><b>' + (diff.keepRows || 0) + ' 行</b></div>' +
    '<div class="fact ' + (delPl ? 'danger' : 'ok') + '"><span>打印记录</span><b>' + (delPl ? ('删 ' + plTotal + ' 行') : ('保留 ' + plTotal + ' 行')) + '</b></div>' +
    '<div class="fact wide"><span>删除范围（条码前缀）</span><b style="font-size:11px">' + esc($('segPrefix').value.trim()) + '</b></div>' +
    confirmSeqFact() +
    '<div class="fact wide"><span>操作计划</span><b style="font-size:11px">' + esc(planId) + ' · ' + esc(clock((planExpireAt - Date.now()) / 1000)) + ' 后失效</b></div>';

  if (delPl) {
    const bi = plTableCols.indexOf('print_batch_no'), si = plTableCols.indexOf('start_serial_no'), ei = plTableCols.indexOf('end_serial_no');
    const items = plTableRows.map(function (r) {
      if (bi < 0) return '';
      const range = (si >= 0 && ei >= 0) ? ('  ' + r[si] + ' ~ ' + r[ei]) : '';
      return '<li><code>' + esc(r[bi] || '') + '</code>' + esc(range) + '</li>';
    }).filter(Boolean);
    $('confirmPl').innerHTML = '<div class="note" style="border-left-color:#E0B4AE;background:#FDF4F2">' +
      '<b>将删除这 ' + plTableRows.length + ' 条打印批次（整单，按 wo_no）</b>' +
      '<ul style="margin:6px 0 0;padding-left:16px;line-height:1.8">' + items.join('') + '</ul></div>';
  } else {
    $('confirmPl').innerHTML = '';
  }

  const word = String(lastPreview.confirmWord || '').toUpperCase();
  $('confirmLabel').innerHTML = '请输入号段 <code>' + esc($('segPrefix').value.trim()) + '</code> 的末 4 位以继续';
  $('confirmInput').value = '';
  $('confirmInput').placeholder = word ? '号段末 4 位' : '请先选定号段';

  const fuse = lastPreview.fuse || {};
  if (fuse.triggered) {
    $('confirmFacts').innerHTML += '<div class="fact danger" style="grid-column:1/-1"><span>删除量熔断</span><b>' +
      fuse.delRows + ' 行 &gt; 单次阈值 ' + fuse.limit + ' 行</b></div>';
    $('woConfirmWrap').style.display = '';
    $('woConfirmLabel').innerHTML = '请再输入工单号 <code>' + esc($('woNo').value.trim()) + '</code> 的末四位';
    $('woConfirmInput').value = '';
  } else {
    $('woConfirmWrap').style.display = 'none';
    $('woConfirmInput').value = '';
  }
  $('staleBox').innerHTML = '';
  staleLocked = false;
  $('confirmRow').classList.add('show');
  setTimeout(function () { $('confirmInput').focus(); }, 30);
}

$('btnApply').onclick = openConfirm;
$('btnApplyDock').onclick = function () {
  if (!planReady()) { go('repair'); setTimeout(function () { $('sec3').scrollIntoView({ behavior: 'smooth', block: 'start' }); }, 80); return; }
  openConfirm();
};
$('btnCancel').onclick = function () { $('confirmRow').classList.remove('show'); };
$('confirmRow').onclick = function (e) { if (e.target === $('confirmRow')) $('confirmRow').classList.remove('show'); };
$('confirmInput').onkeydown = function (e) { if (e.key === 'Enter') $('btnConfirm').click(); };
$('woConfirmInput').onkeydown = function (e) { if (e.key === 'Enter') $('btnConfirm').click(); };
document.addEventListener('keydown', function (e) { if (e.key === 'Escape') { $('confirmRow').classList.remove('show'); } });

$('btnConfirm').onclick = async function () {
  if (!lastPreview || !planReady()) { toast('计划不可用，请重新核对', 'err'); return; }
  const word = String(lastPreview.confirmWord || '').toUpperCase();
  const typed = $('confirmInput').value.trim().toUpperCase();
  if (!word) { toast('没有确认词：请重新核对一次', 'err'); return; }
  if (typed !== word) { toast('确认词不对：要填所选号段的末 4 位', 'err'); try { $('confirmInput').select(); } catch (e) { } return; }

  const fuse = lastPreview.fuse || {};
  if (fuse.triggered) {
    const tail = ($('woNo').value.trim().toUpperCase().replace(/[^A-Z0-9]/g, '')).slice(-4);
    if ($('woConfirmInput').value.trim().toUpperCase() !== tail) {
      toast('工单号末四位不对，未执行', 'err'); try { $('woConfirmInput').select(); } catch (e) { } return;
    }
  }

  idemKey = planId + '-exec';
  setM({ exec: 'running' });
  setStepPill('pillStep3', 'warn', '执行中');
  busy($('btnConfirm'), true);
  repairedCodes=[];
  $('execResult').innerHTML = '<div class="empty">正在复核数据、备份并执行（单事务），请稍候…</div>';
  try {
    const r = await fetch('/cleaner/api/apply', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        params: collect(),
        planId: planId,
        idemKey: idemKey,
        confirm: typed,
        woConfirm: $('woConfirmInput').value.trim()
      })
    });
    const d = await r.json();
    if (!r.ok) {
      const code = d.code || '';
      if (code === 'stale') {
        staleLocked = true;
        const diffs = d.diffs || [];
        $('staleBox').innerHTML = '<div class="err" style="margin-bottom:12px">' + esc(d.error || '数据已变化，已中止') +
          (diffs.length ? ('<ul style="margin:6px 0 0;padding-left:16px">' + diffs.map(function (x) { return '<li>' + esc(x) + '</li>'; }).join('') + '</ul>') : '') +
          '<div style="margin-top:6px">已中止，<b>未对数据库做任何修改</b>。请关掉窗口重新核对。</div></div>';
        setM({ exec: 'idle', plan: 'stale' });
        toast('数据已变化，已中止', 'err');
        return;
      }
      if (code === 'fuse') {
        $('woConfirmWrap').style.display = '';
        $('woConfirmInput').value = ''; try { $('woConfirmInput').focus(); } catch (e) { }
        setM({ exec: 'idle' });
        toast(d.error || '删除量超过阈值', 'err');
        return;
      }
      if (code === 'bad_confirm') {
        try { $('confirmInput').select(); } catch (e) { }
        setM({ exec: 'idle' });
        toast(d.error || '确认词不正确', 'err');
        return;
      }
      // 计划类错误：必须重新核对
      if (code === 'plan_expired' || code === 'plan_unknown' || code === 'plan_mismatch' || code === 'plan_used' || code === 'plan_discarded' || code === 'no_plan') {
        $('staleBox').innerHTML = '<div class="err" style="margin-bottom:12px">' + esc(d.error || '计划已失效') + '</div>';
        setM({ exec: 'idle', plan: (code === 'plan_expired' ? 'expired' : 'none') });
        toast(d.error || '计划已失效，请重新核对', 'err');
        return;
      }
      $('confirmRow').classList.remove('show');
      setM({ exec: 'failed', plan: 'none' });
      $('execResult').innerHTML = '<div class="done fail"><h3>✕ 执行失败，已回滚</h3>' +
        '<div class="li">' + esc(d.error || '执行失败') + '</div>' +
        ((d.steps || []).length ? '<div class="li" style="margin-top:6px">已执行步骤（已回滚）：</div>' + d.steps.map(function (s) { return '<div class="li">· ' + esc(s) + '</div>'; }).join('') : '') +
        (d.backupDir ? '<div class="li">备份目录：' + esc(d.backupDir) + '</div>' : '') +
        '<div class="li" style="margin-top:6px">数据保持原样，可以修正后重试。</div></div>';
      setStepPill('pillStep3', 'err', '执行失败');
      toast('执行失败，事务已回滚', 'err');
      return;
    }

    // 成功
    $('confirmRow').classList.remove('show');
    repairedCodes=d.successCodes||[];
    setM({ exec: 'done', plan: 'used' });
    setStepPill('pillStep3', 'ok', '已完成');
    setStepPill('pillStep2', 'ok', '已执行');
    // 执行后回读：把库里现在的实际状态直接摆出来，省得用户再去查一遍、
    // 也省得「工具说成功但数据看着还在」这种疑心。
    let afterHTML = '';
    if ((d.after || []).length) {
      afterHTML = '<div class="li" style="margin-top:8px"><b>执行后核实（提交前在同一事务内回读）</b></div>' +
        d.after.map(function (a) {
          const row = (a.rows && a.rows[0]) || [];
          const cols = a.cols || [];
          let val = '';
          ['current_seq', 'serial_count'].forEach(function (name) {
            const i = cols.indexOf(name);
            if (i >= 0 && row[i] != null) val = '：<b>' + esc(row[i]) + '</b>';
          });
          const cnt = (a.key === 'S6' || a.key === 'S7') ? '' : '（剩 ' + a.count + ' 行）';
          return '<div class="li">✓ ' + esc(a.label) + cnt + val + '</div>';
        }).join('');
    }
    $('execResult').innerHTML = '<div class="done"><h3>✓ 执行成功</h3>' +
      '<div class="li">操作 ID：<b>' + esc(d.opId || '—') + '</b>　计划：' + esc(d.planId || planId) + '</div>' +
      '<div class="li">删除 ' + (d.delRows || 0) + ' 行；保留其它号段 ' + (d.keepRows || 0) + ' 行</div>' +
      '<div class="li">备份目录：' + esc(d.backupDir || '') + '（CSV + manifest.json 指纹清单）</div>' +
      (d.finishedAt ? '<div class="li">完成时间：' + esc(d.finishedAt) + '</div>' : '') +
      '<div class="li" style="margin-top:6px">逐步结果：</div>' +
      (d.steps || []).map(function (s) { return '<div class="li">✓ ' + esc(s) + '</div>'; }).join('') +
      afterHTML +
      '<div style="margin-top:10px;display:flex;gap:8px;flex-wrap:wrap">' +
      '<button class="btn btn-outline-danger btn-sm" id="btnUndoNow">撤销这次执行</button>' +
      '<button class="btn btn-ghost btn-sm" id="btnGoHist">打开恢复中心</button></div></div>';
    const un = $('btnUndoNow');
    if (un) un.onclick = function () { startUndo(); };
    const gh = $('btnGoHist');
    if (gh) gh.onclick = function () { go('history'); };
    window.workQueues?.finish('cleaner',[{code:$('woNo').value.trim(),status:'success'}]);
    toast('执行成功，已生成备份', 'ok');
    lastPreview = null; previewed = false; planId = ''; planExpireAt = 0;
    clearSeqSuggestion('本次已执行完毕。要再清理下一批，请重新核对，程序会按新的剩余条码再算一次重置值。');
    renderGates(); syncDock();
    resetPrintLog('打印记录已按本次操作处理，如需再看请重新预览');
    loadBackups(); loadRecent(); loadAudit();
  } catch (e) {
    setM({ exec: 'failed', plan: 'none' });
    $('execResult').innerHTML = '<div class="done fail"><h3>✕ 网络错误</h3><div class="li">' + esc(e.message) + '</div>' +
      '<div class="li">请求可能已经到达后端：如果日志里显示执行成功，请不要重复提交，先到「修复与恢复」确认。</div></div>';
    toast('网络错误：' + e.message, 'err');
  } finally {
    busy($('btnConfirm'), false);
    if (staleLocked) $('btnConfirm').disabled = true;
    $('confirmInput').value = ''; $('woConfirmInput').value = '';
    renderGates();
  }
};

/* ================= 条码追溯 ================= */
$('btnTrace').onclick = async function () {
  const serial = $('traceInput').value.trim();
  if (!serial) { toast('请输入要追溯的条码', 'err'); try { $('traceInput').focus(); } catch (e) { } return; }
  if (M.conn !== 'ok') { toast('请先到「系统配置」测试一次连接', 'err'); go('settings'); return; }
  const st = $('traceStatus');
  st.className = 'status'; st.textContent = '正在查询…';
  busy($('btnTrace'), true);
  $('traceResult').innerHTML = '';
  tracedCodes=[];
  try {
    const r = await fetch('/cleaner/api/trace', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ params: collect(), serial: serial })
    });
    const d = await r.json();
    if (!r.ok) { st.className = 'status err'; st.textContent = '✕ ' + (d.error || '查询失败'); return; }
    renderTrace(d);
    if(d.total)tracedCodes=[serial];
    st.className = 'status' + (d.total ? ' ok' : '');
    st.textContent = d.total ? ('✓ 共命中 ' + d.total + ' 行') : '没有查到这条条码（可能已经清干净了）';
  } catch (e) { st.className = 'status err'; st.textContent = '✕ 网络错误：' + e.message; }
  finally { busy($('btnTrace'), false); }
};
$('traceInput').onkeydown = function (e) { if (e.key === 'Enter') $('btnTrace').click(); };

function renderTrace(d) {
  let html = '<div class="kpis" style="margin-top:14px">' +
    '<div class="kpi"><span>条码</span><b style="font-size:13px">' + esc(d.serial) + '</b><em>只读追溯</em></div>' +
    '<div class="kpi brand"><span>识别号段</span><b style="font-size:13px">' + esc(d.segPrefix || '—') + '</b><em>由流水号解析</em></div>' +
    '<div class="kpi"><span>涉及工单</span><b style="font-size:13px">' + ((d.woNos || []).length || '—') + '</b><em>' + esc((d.woNos || []).join(' / ') || '未识别') + '</em></div>' +
    '<div class="kpi ' + (d.total ? 'danger' : 'ok') + '"><span>命中行数</span><b>' + (d.total || 0) + '</b><em>全部表合计</em></div>' +
    '</div>';
  if (d.warnings && d.warnings.length) {
    html += '<div class="alert alert-warn"><span class="ico">!</span><div><b>提示</b><ul>' +
      d.warnings.map(function (w) { return '<li>' + esc(w) + '</li>'; }).join('') + '</ul></div></div>';
  }
  (d.hits || []).forEach(function (h) {
    html += '<div class="tbl"><div class="tbl-h"><span>' + esc(h.table) + '</span>' +
      '<span class="meta">' + (h.category === 'printlog' ? '打印批次' : '业务记录') + ' · 命中 ' + h.count + ' 行</span></div>';
    if (h.count > 0 && h.rows && h.rows.length) {
      html += '<div class="scroll"><table><thead><tr>';
      h.cols.forEach(function (c) { html += '<th>' + esc(c) + '</th>'; });
      html += '</tr></thead><tbody>';
      h.rows.forEach(function (row) {
        html += '<tr>' + row.map(function (v) { return '<td>' + esc(v) + '</td>'; }).join('') + '</tr>';
      });
      html += '</tbody></table></div>';
      if (h.count > h.rows.length) html += '<div class="more">仅显示前 ' + h.rows.length + ' / 共 ' + h.count + ' 行。</div>';
    } else {
      html += '<div class="empty">该表没有这条条码的记录。</div>';
    }
    html += '</div>';
  });
  $('traceResult').innerHTML = html;
  enhanceTables($('traceResult'));
}

/* ================= 修复与恢复：备份列表 ================= */
/* 执行流水：一行一次操作，来自 _data/audit.jsonl（只追加，不可改） */
async function loadAudit() {
  const box = $('auditList');
  if (!box) return;
  box.innerHTML = '<div class="empty">加载中…</div>';
  try {
    const r = await fetch('/cleaner/api/audit?limit=50');
    const d = await r.json();
    if (!r.ok) { box.innerHTML = '<div class="empty">' + esc(d.error || '加载失败') + '</div>'; return; }
    const list = d.items || [];
    if (!list.length) {
      box.innerHTML = '<div class="empty">还没有执行记录 —— 清理或撤销之后会写在这里。</div>';
      return;
    }
    box.innerHTML = list.map(function (a) {
      const ok = a.ok ? '<span class="chip ok">成功</span>' : '<span class="chip warn">失败/已回滚</span>';
      const op = a.op === 'undo' ? '<span class="chip warn">撤销</span>' : '<span class="chip">清理</span>';
      let counters = '';
      if (a.seqBefore || a.seqAfter) {
        counters += '<span class="chip">current_seq ' + esc(a.seqBefore || '—') + ' → ' + esc(a.seqAfter || '—') + '</span>';
      }
      if (a.serialBefore || a.serialAfter) {
        counters += '<span class="chip">serial_count ' + esc(a.serialBefore || '—') + ' → ' + esc(a.serialAfter || '—') + '</span>';
      }
      return '<div class="seg-opt" style="align-items:flex-start;cursor:default">' +
        '<span style="display:flex;flex-direction:column;gap:3px;min-width:0">' +
        '<span style="display:flex;gap:7px;align-items:center;flex-wrap:wrap">' +
        '<code>' + esc(a.at || '') + '</code>' + op + ok +
        (a.woNo ? '<span class="chip">' + esc(a.woNo) + '</span>' : '') +
        (a.segPrefix ? '<span class="chip">' + esc(a.segPrefix) + '</span>' : '') +
        '<span class="chip' + (a.delRows ? ' del' : '') + '">' + (a.op === 'undo' ? '插回 ' : '删除 ') + (a.delRows || 0) + ' 行</span>' +
        counters + '</span>' +
        '<span style="font-family:var(--mono);font-size:10px;color:var(--faint)">' +
        (a.operator ? esc(a.operator) + ' · ' : '') + (a.backupDir ? esc(a.backupDir) : '') +
        (a.durMs ? ' · ' + a.durMs + ' ms' : '') +
        (a.error ? ' · ' + esc(a.error) : '') + '</span></span></div>';
    }).join('');
  } catch (e) {
    box.innerHTML = '<div class="empty">网络错误：' + esc(e.message) + '</div>';
  }
}

async function loadBackups() {
  const box = $('bakList');
  if (!box) return;
  box.innerHTML = '<div class="empty">加载中…</div>';
  try {
    const r = await fetch('/cleaner/api/backups');
    const d = await r.json();
    if (!r.ok) { box.innerHTML = '<div class="empty">' + esc(d.error || '加载失败') + '</div>'; return; }
    const list = d.backups || [];
    const badge = $('bakBadge');
    if (badge) { badge.style.display = list.length ? '' : 'none'; badge.textContent = list.length; }
    if (!list.length) {
      box.innerHTML = '<div class="empty">还没有任何备份 —— 执行过一次清理后才会产生。</div>';
      renderGotoUndo(null);
      return;
    }
    box.innerHTML = list.map(function (b) {
      const ins = (b.files || []).filter(function (f) { return f.kind === 'insert'; }).reduce(function (a, f) { return a + (f.rows || 0); }, 0);
      const st = b.hasManifest
        ? (b.finished ? '<span class="chip ok">执行成功</span>' : '<span class="chip warn">未确认成功</span>')
        : '<span class="chip">旧备份</span>';
      return '<label class="seg-opt" style="align-items:flex-start">' +
        '<input type="radio" name="bakPick" value="' + esc(b.dir) + '" />' +
        '<span style="display:flex;flex-direction:column;gap:3px;min-width:0">' +
        '<span style="display:flex;gap:7px;align-items:center;flex-wrap:wrap">' +
        '<code>' + esc(b.stamp || b.dir) + '</code>' +
        (b.opId ? '<span class="chip">' + esc(b.opId) + '</span>' : '') +
        (b.woNo ? '<span class="chip">' + esc(b.woNo) + '</span>' : '') +
        (b.segPrefix ? '<span class="chip">' + esc(b.segPrefix) + '</span>' : '') +
        '<span class="chip' + (b.delRows ? ' del' : '') + '">删除 ' + (b.delRows || 0) + ' 行</span>' +
        '<span class="chip">备份 ' + ins + ' 行</span>' +
        (b.updSteps ? '<span class="chip warn">计数 ' + b.updSteps + ' 项</span>' : '') +
        st + '</span>' +
        '<span style="font-family:var(--mono);font-size:10px;color:var(--faint)">' + esc(b.dir) +
        (b.operator ? ' · ' + esc(b.operator) : '') + (b.hasSchema ? ' · 含结构指纹' : '') + '</span>' +
        '</span></label>';
    }).join('');
    document.querySelectorAll('input[name="bakPick"]').forEach(function (el) {
      el.onchange = function () { $('rbResult').innerHTML = ''; rbState = null; };
    });
    renderGotoUndo(list.filter(function (b) { return b.finished; })[0] || null);
  } catch (e) { box.innerHTML = '<div class="empty">网络错误：' + esc(e.message) + '</div>'; }
}
function renderGotoUndo(b) {
  if ($('undoStatus') && !b) $('undoStatus').textContent = '还没有执行成功的记录，暂时无法撤销';
}
$('btnReloadBak').onclick = function () { loadBackups(); loadRecent(); loadAudit(); };
if ($('btnReloadAudit')) $('btnReloadAudit').onclick = function () { loadAudit(); };

/* ================= 选择性恢复 ================= */
$('btnRbPreview').onclick = async function () {
  const sel = document.querySelector('input[name="bakPick"]:checked');
  if (!sel) { toast('请先选择一个备份', 'err'); return; }
  $('rbResult').innerHTML = ''; busy($('btnRbPreview'), true);
  try {
    const r = await fetch('/cleaner/api/rollback/preview', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ params: collect(), dir: sel.value })
    });
    const d = await r.json();
    if (!r.ok) { $('rbResult').innerHTML = '<div class="err" style="margin-top:12px">' + esc(d.error || '检查失败') + '</div>'; return; }
    renderRollback(d);
  } catch (e) { $('rbResult').innerHTML = '<div class="err" style="margin-top:12px">网络错误：' + esc(e.message) + '</div>'; }
  finally { busy($('btnRbPreview'), false); }
};

function checksHTML(pf) {
  if (!pf || !pf.checks || !pf.checks.length) return '';
  let html = '<div class="tbl" style="margin-top:12px"><div class="tbl-h"><span>恢复前检查</span>' +
    '<span class="meta">预计插回 ' + (pf.willInsert || 0) + ' 行 · 预计跳过 ' + (pf.willSkip || 0) + ' 行</span></div><div style="padding:4px 0">';
  pf.checks.forEach(function (c) {
    const mark = c.level === 'ok' ? '<span class="chip ok">通过</span>' : (c.level === 'warn' ? '<span class="chip warn">注意</span>' : '<span class="chip del">阻断</span>');
    html += '<div class="gate" data-s="' + (c.level === 'ok' ? 'ok' : (c.level === 'warn' ? 'warn' : 'err')) + '" style="border-top:1px solid var(--line-2)">' +
      '<span class="gi">' + (c.level === 'ok' ? '✓' : '!') + '</span>' +
      '<span class="gt">' + esc(c.title) + '</span>' +
      '<span class="gd" style="white-space:normal;max-width:60%;text-align:left;font-family:var(--sans);font-size:11px;color:var(--muted)">' + esc(c.detail) + '</span></div>';
  });
  html += '</div></div>';
  return html;
}

function renderRollback(d) {
  rbState = d;
  if (!d.groups || !d.groups.length) {
    $('rbResult').innerHTML = '<div class="alert alert-warn" style="margin-top:12px"><span class="ico">!</span><div><b>这个备份里没有可恢复的删除行</b>' +
      '<p class="note">可能当时只改了计数值，或备份里只有空表。</p></div></div>' + checksHTML(d.preflight);
    return;
  }
  const total = d.groups.reduce(function (a, g) { return a + (g.rows || 0); }, 0);
  const exist = d.groups.reduce(function (a, g) { return a + (g.exists || 0); }, 0);

  let html = '<div class="kpis" style="margin-top:14px">' +
    '<div class="kpi"><span>来源备份</span><b style="font-size:12px">' + esc(d.stamp || d.dir || '') + '</b><em>' + esc(d.dir || '') + '</em></div>' +
    '<div class="kpi ok"><span>可恢复</span><b>' + total + '</b><em>备份行数</em></div>' +
    '<div class="kpi"><span>库中已存在</span><b>' + exist + '</b><em>恢复时自动跳过</em></div>' +
    '<div class="kpi brand"><span>计数值</span><b>' + ((d.counters || []).length) + '</b><em>可一并还原</em></div></div>';

  if (d.warnings && d.warnings.length) {
    html += '<div class="alert alert-warn"><span class="ico">!</span><div><b>先看这些提示</b><ul>' +
      d.warnings.map(function (w) { return '<li>' + esc(w) + '</li>'; }).join('') + '</ul></div></div>';
  }

  html += checksHTML(d.preflight);

  html += '<div class="tbl" style="margin-top:12px"><div class="tbl-h"><span>恢复范围（按表 / 号段勾选）</span>' +
    '<span class="meta">默认全选；只想救回误删的那个号段，就把别的取消掉</span></div>';
  html += '<div class="scroll" style="max-height:none"><table><thead><tr>' +
    '<th style="width:48px">选择</th><th>目标表</th><th>号段前缀</th><th>条码样例</th><th>备份行数</th><th>库中已存在</th></tr></thead><tbody>';
  d.groups.forEach(function (g, i) {
    const sm = (g.samples || []).slice(0, 2).join('、');
    html += '<tr>' +
      '<td><input type="checkbox" class="rbPick" checked data-i="' + i + '" /></td>' +
      '<td class="txt">' + esc(g.table) + '</td>' +
      '<td>' + esc(g.seg || '—') + '</td>' +
      '<td style="font-size:10px;color:var(--faint)">' + esc(sm || '—') + '</td>' +
      '<td class="num-keep">' + g.rows + '</td>' +
      '<td class="' + (g.exists ? 'num-del' : 'num-zero') + '">' + g.exists + '</td></tr>';
  });
  html += '</tbody></table></div></div>';

  if (d.counters && d.counters.length) {
    html += '<div class="tbl" style="margin-top:10px"><div class="tbl-h"><span>计数值还原（备份中的「执行前」值）</span></div>' +
      '<div style="padding:10px 12px">' +
      '<label class="seg-opt" style="cursor:pointer;margin-top:0"><input type="checkbox" id="rbCounters" checked />' +
      '<span>同时把这些计数值还原成执行前的值</span></label>' +
      '<table style="margin-top:8px"><tbody>';
    d.counters.forEach(function (c) {
      html += '<tr><td>' + esc(c.table) + '</td><td>' + esc(c.key) + '</td><td>' + esc(c.field) + ' → <b>' + esc(c.oldVal) + '</b></td></tr>';
    });
    html += '</tbody></table></div></div>';
  }

  html += '<div style="margin-top:14px;display:flex;gap:10px;align-items:center;flex-wrap:wrap">' +
    '<button class="btn btn-danger" id="btnRbApply">执行恢复</button>' +
    '<span class="status">恢复会先在 backups/pre-rollback-* 存一份快照，再单事务插入，完成后自动复核行数与计数值</span></div>';

  $('rbResult').innerHTML = html;
  enhanceTables($('rbResult'));
  $('btnRbApply').onclick = function () {
    const picks = [].slice.call(document.querySelectorAll('.rbPick:checked')).map(function (el) {
      const g = rbState.groups[parseInt(el.dataset.i, 10)];
      return { table: g.table, seg: g.seg };
    });
    const counters = $('rbCounters') ? $('rbCounters').checked : false;
    if (!picks.length && !counters) { toast('至少要勾选一项要恢复的内容', 'err'); return; }
    const rows = picks.reduce(function (a, p) {
      const g = rbState.groups.find(function (x) { return x.table === p.table && x.seg === p.seg; });
      return a + (g ? g.rows : 0);
    }, 0);
    $('rbFacts').innerHTML =
      '<div class="fact ok"><span>将插回</span><b>' + rows + ' 行</b></div>' +
      '<div class="fact"><span>勾选分组</span><b>' + picks.length + ' 组</b></div>' +
      '<div class="fact"><span>计数值还原</span><b>' + (counters ? '是' : '否') + '</b></div>' +
      '<div class="fact"><span>来源备份</span><b style="font-size:11px">' + esc(rbState.dir || '') + '</b></div>';
    $('rbConfirm').value = '';
    $('rbModal').classList.add('show');
    setTimeout(function () { $('rbConfirm').focus(); }, 30);
  };
}

$('rbCancel').onclick = function () { $('rbModal').classList.remove('show'); };
$('rbModal').onclick = function (e) { if (e.target === $('rbModal')) $('rbModal').classList.remove('show'); };
$('rbConfirm').onkeydown = function (e) { if (e.key === 'Enter') $('rbGo').click(); };

$('rbGo').onclick = async function () {
  if (!rbState) { toast('请先检查可恢复范围', 'err'); return; }
  if ($('rbConfirm').value.trim() !== 'CONFIRM') { toast('需输入 CONFIRM 才执行', 'err'); return; }
  const picks = [].slice.call(document.querySelectorAll('.rbPick:checked')).map(function (el) {
    const g = rbState.groups[parseInt(el.dataset.i, 10)];
    return { table: g.table, seg: g.seg };
  });
  const counters = $('rbCounters') ? $('rbCounters').checked : false;
  busy($('rbGo'), true);
  try {
    const r = await fetch('/cleaner/api/rollback/apply', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ params: collect(), dir: rbState.dir, confirm: 'CONFIRM', groups: picks, restoreCounts: counters })
    });
    const d = await r.json();
    if (!r.ok) {
      $('rbModal').classList.remove('show');
      $('rbResult').insertAdjacentHTML('afterbegin', '<div class="err" style="margin-top:12px">' + esc(d.error || '恢复失败') + '</div>' + checksHTML(d.preflight));
      toast('恢复失败，事务已回滚', 'err');
      return;
    }
    $('rbModal').classList.remove('show');
    $('rbResult').insertAdjacentHTML('afterbegin', resultBox('✓ 恢复完成', d, '插回 ' + d.inserted + ' 行，跳过已存在 ' + d.skipped + ' 行，还原计数值 ' + d.restored + ' 项'));
    toast('恢复完成：插回 ' + d.inserted + ' 行', 'ok');
    loadBackups();
  } catch (e) {
    $('rbResult').insertAdjacentHTML('afterbegin', '<div class="err" style="margin-top:12px">网络错误：' + esc(e.message) + '</div>');
  } finally { busy($('rbGo'), false); $('rbConfirm').value = ''; }
};

function resultBox(title, d, summary) {
  let html = '<div class="done"><h3>' + esc(title) + '</h3>';
  if (summary) html += '<div class="li">' + esc(summary) + '</div>';
  if (d.preSnap) html += '<div class="li">回滚前快照：' + esc(d.preSnap) + '</div>';
  (d.steps || []).forEach(function (s) { html += '<div class="li">✓ ' + esc(s) + '</div>'; });
  if (d.verification && d.verification.length) {
    html += '<div class="li" style="margin-top:8px">恢复后复核：</div>';
    d.verification.forEach(function (v) { html += '<div class="li">' + esc(v) + '</div>'; });
  }
  html += '</div>';
  return html;
}

/* ================= 一键撤销 ================= */
$('btnUndoLast').onclick = function () { startUndo(); };
$('btnUndoLast2').onclick = function () { startUndo(); };

async function startUndo() {
  const btn = $('btnUndoLast2');
  busy(btn, true);
  try {
    const r = await fetch('/cleaner/api/rollback/undo-last', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ params: collect(), dryRun: true })
    });
    const d = await r.json();
    if (!r.ok) { toast(d.error || '没有可撤销的记录', 'err'); return; }
    undoState = d;
    const rows = (d.groups || []).reduce(function (a, g) { return a + (g.rows || 0); }, 0);
    $('undoFacts').innerHTML =
      '<div class="fact danger"><span>将插回</span><b>' + rows + ' 行</b></div>' +
      '<div class="fact"><span>来源备份</span><b style="font-size:11px">' + esc(d.stamp || d.dir || '') + '</b></div>' +
      '<div class="fact"><span>操作 ID</span><b style="font-size:11px">' + esc(d.opId || '—') + '</b></div>' +
      '<div class="fact ' + (d.delRows ? 'danger' : '') + '"><span>当时删除</span><b>' + (d.delRows || 0) + ' 行</b></div>';
    const items = (d.groups || []).map(function (g) {
      return '<li><code>' + esc(g.table) + '</code> · 号段 ' + esc(g.seg || '—') + ' · <b>' + g.rows + '</b> 行</li>';
    });
    const cs = (d.counters || []).map(function (c) {
      return '<li>计数值 <code>' + esc(c.table) + '</code> ' + esc(c.key) + ' → <b>' + esc(c.oldVal) + '</b></li>';
    });
    $('undoList').innerHTML = '<div class="note" style="border-left-color:#C7E2D3;background:var(--ok-soft)">' +
      '<b>将插回这些内容（库里已存在的自动跳过）</b><ul class="undo-list">' + items.concat(cs).join('') + '</ul></div>';
    $('undoWarn').innerHTML = (d.warnings && d.warnings.length)
      ? '<div class="alert alert-warn" style="margin:10px 0 0"><span class="ico">!</span><div><b>先看这些提示</b><ul>' +
      d.warnings.map(function (w) { return '<li>' + esc(w) + '</li>'; }).join('') + '</ul></div></div>' : '';
    $('undoConfirm').value = '';
    $('undoModal').classList.add('show');
    setTimeout(function () { $('undoConfirm').focus(); }, 30);
  } catch (e) { toast('网络错误：' + e.message, 'err'); }
  finally { busy(btn, false); }
}
$('undoCancel').onclick = function () { $('undoModal').classList.remove('show'); };
$('undoModal').onclick = function (e) { if (e.target === $('undoModal')) $('undoModal').classList.remove('show'); };
$('undoConfirm').onkeydown = function (e) { if (e.key === 'Enter') $('undoGo').click(); };

$('undoGo').onclick = async function () {
  if (!undoState) { toast('请先点「撤销上一次执行」', 'err'); return; }
  if ($('undoConfirm').value.trim().toUpperCase() !== 'UNDO') { toast('请输入 UNDO 确认', 'err'); return; }
  busy($('undoGo'), true);
  try {
    const r = await fetch('/cleaner/api/rollback/undo-last', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ params: collect(), dir: undoState.dir, confirm: 'UNDO', dryRun: false })
    });
    const d = await r.json();
    if (!r.ok) {
      $('undoModal').classList.remove('show');
      go('history');
      $('rbResult').insertAdjacentHTML('afterbegin', '<div class="err" style="margin-top:12px">' + esc(d.error || '撤销失败') + '</div>' + checksHTML(d.preflight));
      toast('撤销失败，事务已回滚', 'err');
      return;
    }
    $('undoModal').classList.remove('show');
    go('history');
    $('rbResult').insertAdjacentHTML('afterbegin', resultBox('✓ 已撤销上一次执行', d, '插回 ' + d.inserted + ' 行，跳过已存在 ' + d.skipped + ' 行，还原计数值 ' + d.restored + ' 项'));
    toast('已撤销：插回 ' + d.inserted + ' 行', 'ok');
    loadBackups();
  } catch (e) {
    $('undoModal').classList.remove('show');
    toast('网络错误：' + e.message, 'err');
  } finally { busy($('undoGo'), false); $('undoConfirm').value = ''; }
};

/* ================= 成型过账 ================= */
function resetMoldingPlan() {
  if (moldingOperation) return;
  moldingState = null;
  $('moldingPreviewCard').style.display = 'none';
  $('moldingApplyCard').style.display = 'none';
  $('moldingOnlyAbnormal').checked = false;
  $('moldingCopyFallback').hidden = true;
  $('moldingCopyText').value = '';
  $('moldingError').innerHTML = '';
  $('moldingResult').innerHTML = '';
  $('btnMoldingApply').disabled = false;
  $('moldingStatus').textContent = '等待输入条码';
}

['moldingSerials','moldingEmpCode'].forEach(function (id) {
  $(id).addEventListener('input', function () { if (moldingState) resetMoldingPlan(); });
});

function moldingInput() {
  return { params: collect(), serials: $('moldingSerials').value.trim(), empCode: $('moldingEmpCode').value.trim() };
}

function moldingStatusChip(status, error) {
  const styles = { success: 'ok', partial: 'warn', unknown: 'warn', failed: 'del' };
  return '<span class="chip ' + (styles[status] || '') + '">' + esc(moldingResultLabel(status)) + '</span>' +
    (error ? '<div class="cell-error">' + esc(error) + '</div>' : '');
}

function moldingResultLabel(status) {
  const labels = { success: '成功', partial: '待人工解绑', unknown: '结果待核实', failed: '执行失败', skipped: '核对跳过', pending: '未开始' };
  return labels[status] || '未知';
}

function moldingSourceLabel(source) {
  const labels = { mes: 'MES', ledger: '本地台账', resource: '本地资源或 MES', history: '历史待核实记录' };
  return labels[source] || '';
}

function moldingStateLabel(status) {
  const labels = { JY: 'JY · 已接收待生产', WG: 'WG · 已完成', NG: 'NG · 异常', CREATED: 'CREATED · 未接收' };
  return labels[status] || status || '—';
}

function moldingVisibleRows(items, limit, isAbnormal) {
  const abnormal = items.filter(isAbnormal);
  const normal = items.filter(function (item) { return !isAbnormal(item); });
  return abnormal.concat(normal).slice(0, limit);
}

function moldingPreviewAbnormal(item) {
  return !!item.error;
}

function renderMoldingPreviewRows() {
  const items = moldingState.items || [];
  const onlyAbnormal = $('moldingOnlyAbnormal').checked;
  const matched = onlyAbnormal ? items.filter(moldingPreviewAbnormal) : items;
  const limit = 500;
  const rows = onlyAbnormal ? matched.slice(0, limit) : moldingVisibleRows(matched, limit, moldingPreviewAbnormal);
  $('moldingRows').innerHTML = rows.length ? rows.map(function (item) {
    const c = item.check || {}, rs = item.resources || {};
    return '<tr><td><small>第 ' + esc(c.inputOrder || '—') + ' 项</small><code class="token">' + esc(c.serialNo) + '</code></td>' +
      '<td><b>' + esc(moldingStateLabel(c.currentStatus)) + '</b><small>质量 ' + esc(c.qualityStatus || '—') + ' · 过站 ' + esc(c.passStatus || '—') + (c.locked ? ' · 已锁定' : '') + '</small>' +
      (c.errorMessage && item.errorSource !== 'ledger' ? '<small>本地台账 · ' + esc(c.errorMessage) + '</small>' : '') + '</td>' +
      '<td><b>' + esc(c.currentProcess || '—') + '</b><small>下一道：' + esc(c.nextProcess || '—') + '</small></td>' +
      '<td><b>' + esc(c.materialCode || c.productCode || '—') + '</b><small>' + esc(c.woNo || '—') + '</small></td>' +
      '<td>' + esc(c.taskNo || c.taskId || '—') + '</td><td>' + esc(rs.moldCode || '—') + '</td>' +
      '<td>' + esc(rs.equipmentCode || '—') + '</td><td>' +
      (moldingPreviewAbnormal(item) ? '<span class="chip del">不执行</span><div class="cell-error">' + esc(moldingSourceLabel(item.errorSource) + ' · ' + item.error) + '</div>' : '<span class="chip ok">排队执行</span>') + '</td></tr>';
  }).join('') : '<tr><td colspan="8" class="empty">' + (onlyAbnormal ? '没有异常条码' : '没有核对结果') + '</td></tr>';
  $('moldingPreviewNote').textContent = matched.length > limit
    ? '显示 ' + rows.length + ' / ' + matched.length + ' 项' + (onlyAbnormal ? '异常' : '（异常优先）') + '。复制异常条码包含未显示的异常。'
    : (onlyAbnormal ? '共 ' + matched.length + ' 项异常' : '');
}

$('moldingOnlyAbnormal').addEventListener('change', function () {
  if (moldingState) renderMoldingPreviewRows();
});

$('btnCopyMoldingAbnormalBarcodes').onclick = async function () {
  const plan = moldingState;
  if (!plan) return;
  const bad = (plan.items || []).filter(moldingPreviewAbnormal);
  const content = bad.map(function (item) { return (item.check && item.check.serialNo) || ''; }).filter(Boolean).join('\n');
  if (!content) return;
  try {
    await navigator.clipboard.writeText(content);
    if (moldingState !== plan) return;
    toast('已复制 ' + bad.length + ' 个异常条码（仅条码）', 'ok');
  } catch (_) {
    if (moldingState !== plan) return;
    toast('复制失败，请改用异常清单里的文本手动复制', 'warn');
  }
};
$('btnCopyMoldingAbnormal').onclick = async function () {
  const plan = moldingState;
  if (!plan) return;
  const bad = (plan.items || []).filter(moldingPreviewAbnormal);
  if (!bad.length) return;
  const content = '成型过站异常清单 ｜ ' + new Date().toLocaleString('zh-CN') + ' ｜ 共 ' + bad.length + ' 条\n' +
    bad.map(function (item, i) {
      const sn = (item.check && item.check.serialNo) || '—';
      const reason = [moldingSourceLabel(item.errorSource), item.error].filter(Boolean).join('：').replace(/\s+/g, ' ').trim();
      const status = item.check && item.check.currentStatus ? ' ｜ 状态 ' + moldingStateLabel(item.check.currentStatus) : '';
      return (i + 1) + '. ' + sn + status + (reason ? ' ｜ 报错：' + reason : '');
    }).join('\n');
  const fallback = $('moldingCopyFallback');
  const field = $('moldingCopyText');
  try {
    await navigator.clipboard.writeText(content);
    if (moldingState !== plan) return;
    fallback.hidden = true;
    field.value = '';
    toast('已复制 ' + bad.length + ' 条异常（含报错）', 'ok');
  } catch (_) {
    if (moldingState !== plan) return;
    field.value = content;
    fallback.hidden = false;
    field.focus();
    field.select();
  }
};

function renderMoldingProgress(data) {
  const total = data.total || 0, completed = data.completed || 0;
  $('moldingResult').innerHTML = '<div class="progress-note"><div class="progress-copy"><b>正在执行 ' + esc(completed) + ' / ' + esc(total) + '</b>' +
    '<p>成功 ' + esc(data.success || 0) + ' · 失败 ' + esc(data.failed || 0) + ' · 待解绑 ' + esc(data.partial || 0) + ' · 待核实 ' + esc(data.unknown || 0) +
    (data.current ? ' · 最近完成 ' + esc(data.current) : '') + '</p></div>' +
    '<progress max="' + esc(total || 1) + '" value="' + esc(completed) + '" aria-label="成型批量作业进度"></progress></div>';
}

function pollMoldingProgress(operation) {
  let reading = false;
  return setInterval(async function () {
    if (reading) return;
    reading = true;
    try {
      const r = await fetch('/cleaner/api/molding/progress?id=' + encodeURIComponent(operation.plan.planId));
      if (!r.ok) return;
      const progress = await r.json();
      if (moldingOperation === operation) renderMoldingProgress(progress);
    } catch (_) {} finally { reading = false; }
  }, 800);
}

$('btnMoldingPreview').onclick = async function () {
  if (moldingOperation) { toast('请等待当前批量作业完成', 'err'); return; }
  const input = moldingInput();
  if (!input.serials) { toast('请先输入生产条码', 'err'); return; }
  if (!input.empCode) { toast('请先输入员工编码或扫描 RFID', 'err'); return; }
  busy($('btnMoldingPreview'), true);
  resetMoldingPlan();
  $('moldingStatus').textContent = '正在校验条码状态、下一工序、任务和空闲资源…';
  try {
    const r = await fetch('/cleaner/api/molding/preview', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(input)
    });
    const d = await r.json();
    if (input.serials !== $('moldingSerials').value.trim() || input.empCode !== $('moldingEmpCode').value.trim()) {
      $('moldingStatus').textContent = '输入已修改，请重新只读核对';
      return;
    }
    if (!r.ok) {
      $('moldingError').innerHTML = '<div class="err" style="margin-top:12px">' + esc(d.error || '预检失败') + '</div>';
      $('moldingStatus').textContent = '查询失败';
      return;
    }
    moldingState = d;
    $('moldingPreviewCard').style.display = '';
    $('moldingSummary').textContent = '已生成 ' + d.total + ' 项任务，可排队执行 ' + d.ready + ' 项，无法执行 ' + d.failed + ' 项';
    $('moldingWarnings').innerHTML = (d.warnings || []).length
      ? '<div class="alert alert-warn"><span class="ico">i</span><div><b>预检提示</b><ul>' + d.warnings.map(function (x) { return '<li>' + esc(x) + '</li>'; }).join('') + '</ul></div></div>' : '';
    $('moldingResources').innerHTML =
      '<div class="kpi"><span>输入条码</span><b>' + esc(d.total) + '</b><em>已去重</em></div>' +
      '<div class="kpi"><span>可执行</span><b class="metric-ok">' + esc(d.ready) + '</b><em>将继续执行</em></div>' +
      '<div class="kpi"><span>核对跳过</span><b class="metric-bad">' + esc(d.failed) + '</b><em>批量执行不会提交</em></div>' +
      '<div class="kpi"><span>目标工序规则</span><b style="font-size:14px">' + esc(d.targetProcess || '入模成型') + '</b><em>当前或下一工序匹配</em></div>';
    const copy = $('btnCopyMoldingAbnormal');
    copy.disabled = !d.failed;
    copy.textContent = d.failed ? '复制异常清单（' + d.failed + '）' : '复制异常清单';
    const copyBc = $('btnCopyMoldingAbnormalBarcodes');
    if (copyBc) { copyBc.disabled = !d.failed; copyBc.textContent = d.failed ? '复制异常条码（' + d.failed + '）' : '复制异常条码'; }
    renderMoldingPreviewRows();
    if (d.canApply) {
      $('moldingApplyCard').style.display = '';
      $('moldingStatus').textContent = '执行队列已生成，计划 ' + d.planId + ' 在 ' + d.expiresAt + ' 前有效；共用模具和设备将依次执行';
    } else {
      $('moldingStatus').textContent = '全部条码预检失败，请按明细修正后重新查询';
    }
  } catch (e) {
    $('moldingError').innerHTML = '<div class="err" style="margin-top:12px">网络错误：' + esc(e.message) + '</div>';
    $('moldingStatus').textContent = '查询失败';
  } finally { busy($('btnMoldingPreview'), false); }
};

$('btnMoldingApply').onclick = async function () {
  if (moldingOperation) return;
  if (!moldingState || !moldingState.canApply || moldingState.used) { toast('请先完成只读预检', 'err'); return; }
  const operation = { plan: moldingState, input: moldingInput() };
  moldingOperation = operation;
  busy($('btnMoldingApply'), true);
  ['moldingSerials', 'moldingEmpCode', 'btnMoldingPreview'].forEach(function (id) { $(id).disabled = true; });
  renderMoldingProgress({ total: operation.plan.ready || 0 });
  const progressTimer = pollMoldingProgress(operation);
  try {
    const r = await fetch('/cleaner/api/molding/apply', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(Object.assign(operation.input, { planId: operation.plan.planId }))
    });
    const data = await r.json();
    if (!r.ok) {
      $('moldingResult').innerHTML = '<div class="done fail"><h3>批次未启动</h3><div class="li">' + esc(data.error || '执行失败') + '</div></div>';
      $('moldingStatus').textContent = '批次未启动';
      return;
    }
    operation.plan.used = true;
    const counts = moldingBatchCounts(data.batch.items);
    const complete = !data.interrupted;
    window.workQueues?.finish('molding',data.batch.items.map(x=>({code:x.serialNo,status:['success','skipped','failed'].includes(x.status)?x.status:'unknown',message:x.error})),!complete);
    $('moldingResult').innerHTML = '<div class="batch-summary" data-state="' + (counts.unknown || counts.failed || counts.partial || !complete ? 'mixed' : 'success') + '">' +
      '<div><h3>' + (complete ? '批次已结束' : '批次已停止') + '</h3><p>' + esc(data.interrupted || '在下方查看完整批次，并筛选、复制或导出条码。') + '</p></div>' +
      '<div class="batch-counts"><span><b>' + counts.success + '</b>成功</span><span><b>' + counts.failed + '</b>失败</span>' +
      '<span><b>' + counts.partial + '</b>待解绑</span><span><b>' + counts.unknown + '</b>待核实</span><span><b>' + counts.skipped + '</b>核对跳过</span></div></div>';
    $('moldingStatus').textContent = complete ? '批次已结束' : '批次已停止，请查看记录';
    loadMoldingHistory(data.batch.id);
  } catch (e) {
    operation.plan.used = true;
    $('moldingResult').innerHTML = '<div class="done fail"><h3>未收到批次结果</h3><div class="li">请在下方打开批次 ' +
      esc(operation.plan.planId) + ' 核对进度，再决定如何处理。</div></div>';
    $('moldingStatus').textContent = '暂未收到结果，请查看批次';
    loadMoldingHistory(operation.plan.planId);
  } finally {
    clearInterval(progressTimer);
    moldingOperation = null;
    ['moldingSerials', 'moldingEmpCode', 'btnMoldingPreview'].forEach(function (id) { $(id).disabled = false; });
    busy($('btnMoldingApply'), false);
    $('btnMoldingApply').disabled = !!operation.plan.used;
  }
};

function moldingBatchCounts(items) {
  const counts = { success: 0, failed: 0, partial: 0, unknown: 0, pending: 0, skipped: 0 };
  items.forEach(function (item) { counts[item.status]++; });
  return counts;
}

function filteredMoldingBatchItems() {
  const status = $('moldingBatchFilter').value;
  const query = $('moldingBatchSearch').value.trim().toLowerCase();
  return (moldingBatch ? moldingBatch.items : []).filter(function (row) {
    const text = [row.serialNo, row.error, row.requestId, row.bindId].join(' ').toLowerCase();
    return (!status || row.status === status) && (!query || text.includes(query));
  });
}

function renderMoldingBatchRows(message) {
  const rows = filteredMoldingBatchItems();
  $('btnCopyMoldingBatch').disabled = $('btnExportMoldingBatch').disabled = !rows.length;
  $('btnCopyMoldingErrors').disabled = !(moldingBatch && (moldingBatch.items || []).some(function (row) {
    return ['failed', 'partial', 'unknown', 'skipped'].indexOf(row.status) >= 0;
  }));
  const output = $('moldingBatchRows');
  if (!moldingBatch) {
    output.innerHTML = '';
    $('moldingBatchStatus').textContent = message || '';
    return;
  }
  const displayed = rows.slice(0, 500);
  const state = moldingBatchRunning ? '运行中' : (moldingBatch.finishedAt ? '已结束' : '已中断');
  const counts = moldingBatchCounts(moldingBatch.items);
  const summary = Object.keys(counts).filter(function (key) { return counts[key] > 0; })
    .map(function (key) { return moldingResultLabel(key) + ' ' + counts[key]; }).join(' · ');
  $('moldingBatchStatus').textContent = [message, state, summary, '显示 ' + displayed.length + ' / ' + rows.length + ' 条'].filter(Boolean).join(' · ');
  output.innerHTML = displayed.length ? '<div class="tbl"><div class="scroll" style="max-height:440px"><table><thead><tr>' +
    '<th>条码</th><th>工单 / 任务</th><th>模具 / 设备</th><th>请求编号 / 绑定单</th><th>执行结果</th><th>操作</th></tr></thead><tbody>' +
    displayed.map(function (row) {
      const canReconcile = !moldingBatchRunning && (row.status === 'unknown' || row.status === 'partial');
      const reason = [moldingSourceLabel(row.errorSource), row.error].filter(Boolean).join(' · ');
      return '<tr><td><code class="token">' + esc(row.serialNo) + '</code></td><td>' + esc(row.woNo || '—') + '<small>' + esc(row.taskNo || '—') + '</small></td>' +
        '<td>' + esc(row.moldCode || '—') + '<small>' + esc(row.equipmentCode || '—') + '</small></td>' +
        '<td><code>' + esc(row.requestId || '—') + '</code><small>' + esc(row.bindId || '—') + '</small></td>' +
        '<td>' + moldingStatusChip(row.status, reason) + '</td><td>' +
        (canReconcile ? '<button type="button" class="btn btn-ghost btn-sm" data-molding-reconcile="' + esc(row.serialNo) + '">查 MES</button>' : '—') + '</td></tr>';
    }).join('') + '</tbody></table></div></div>' : '<div class="empty">没有符合条件的条码</div>';
}

async function loadMoldingBatch(id) {
  clearTimeout(moldingHistoryTimer);
  const request = ++moldingBatchDetailRequest;
  if (!id) {
    moldingBatch = null;
    renderMoldingBatchRows();
    return;
  }
  try {
    const r = await fetch('/cleaner/api/molding/batches?id=' + encodeURIComponent(id));
    const data = await r.json();
    if (request !== moldingBatchDetailRequest) return;
    if (!r.ok) throw new Error(data.error);
    moldingBatch = data.batch;
    moldingBatchRunning = data.running;
    renderMoldingBatchRows();
    if (data.running) watchMoldingBatch(id, request);
  } catch (e) {
    if (request !== moldingBatchDetailRequest) return;
    moldingBatch = null;
    renderMoldingBatchRows(e.message);
  }
}

function watchMoldingBatch(id, request) {
  moldingHistoryTimer = setTimeout(async function () {
    if (request !== moldingBatchDetailRequest || $('moldingBatchPicker').value !== id) return;
    try {
      const r = await fetch('/cleaner/api/molding/progress?id=' + encodeURIComponent(id));
      if (request !== moldingBatchDetailRequest) return;
      const progress = r.ok ? await r.json() : null;
      if (request !== moldingBatchDetailRequest) return;
      if (!progress || progress.done) { loadMoldingHistory(id); return; }
      $('moldingBatchStatus').textContent = '运行中 · 已处理 ' + progress.completed + ' / ' + progress.total + ' 条 · 可刷新查看明细';
    } catch (_) {}
    watchMoldingBatch(id, request);
  }, 4000);
}

async function loadMoldingHistory(preferred) {
  const picker = $('moldingBatchPicker');
  try {
    const response = await fetch('/cleaner/api/molding/batches');
    const data = await response.json();
    if (!response.ok) throw new Error(data.error);
    const batches = data.items || [];
    const selected = typeof preferred === 'string' ? preferred : picker.value;
    picker.replaceChildren(new Option(batches.length ? '请选择批次' : '暂无成型批次', ''));
    batches.forEach(function (batch) {
      const date = new Date(batch.startedAt).toLocaleString();
      const state = batch.running ? '运行中' : (batch.finishedAt ? '已结束' : '已中断');
      picker.add(new Option(date + ' · ' + state + ' · ' + batch.total + ' 条 · ' + batch.id, batch.id));
    });
    picker.value = batches.some(function (batch) { return batch.id === selected; }) ? selected : (batches.length ? batches[0].id : '');
    if (typeof preferred === 'string' && picker.value !== preferred) {
      picker.value = '';
      ++moldingBatchDetailRequest;
      clearTimeout(moldingHistoryTimer);
      moldingBatch = null;
      renderMoldingBatchRows('暂未找到批次 ' + preferred + '，请刷新后核对');
      return;
    }
    await loadMoldingBatch(picker.value);
  } catch (e) {
    ++moldingBatchDetailRequest;
    clearTimeout(moldingHistoryTimer);
    picker.replaceChildren(new Option('暂无成型批次', ''));
    moldingBatch = null;
    renderMoldingBatchRows(e.message);
  }
}

$('moldingBatchPicker').onchange = function () {
  $('moldingBatchFilter').value = $('moldingBatchSearch').value = '';
  moldingBatch = null;
  renderMoldingBatchRows();
  loadMoldingBatch(this.value);
};
$('moldingBatchFilter').onchange = function () { renderMoldingBatchRows(); };
$('moldingBatchSearch').oninput = function () { renderMoldingBatchRows(); };
$('btnMoldingHistory').onclick = loadMoldingHistory;

$('btnCopyMoldingBatch').onclick = async function () {
  const rows = filteredMoldingBatchItems();
  if (!rows.length) return;
  try {
    await navigator.clipboard.writeText(rows.map(function (row) { return row.serialNo; }).join('\n'));
    toast('已复制 ' + rows.length + ' 个条码', 'ok');
  } catch (_) { toast('剪贴板不可用，可导出筛选结果', 'err'); }
};

$('btnCopyMoldingErrors').onclick = async function () {
  const rows = (moldingBatch && moldingBatch.items ? moldingBatch.items : []).filter(function (row) {
    return ['failed', 'partial', 'unknown', 'skipped'].indexOf(row.status) >= 0;
  });
  if (!rows.length) { toast('当前批次没有异常条码', 'err'); return; }
  const content = '成型过站批次异常清单 ｜ ' + new Date().toLocaleString('zh-CN') + ' ｜ 共 ' + rows.length + ' 条\n' +
    rows.map(function (row, i) {
      const reason = [moldingSourceLabel(row.errorSource), row.error].filter(Boolean).join('：').replace(/\s+/g, ' ').trim();
      const wo = row.woNo ? ' ｜ 工单 ' + row.woNo : '';
      return (i + 1) + '. ' + row.serialNo + ' ｜ ' + moldingResultLabel(row.status) + wo + (reason ? ' ｜ 报错：' + reason : '');
    }).join('\n');
  try {
    await navigator.clipboard.writeText(content);
    toast('已复制 ' + rows.length + ' 条异常（含报错）', 'ok');
  } catch (_) { toast('剪贴板不可用，请导出后查看', 'err'); }
};

$('btnExportMoldingBatch').onclick = function () {
  const rows = filteredMoldingBatchItems();
  if (!rows.length) return;
  const values = rows.map(function (row) {
    return [row.serialNo, moldingResultLabel(row.status), moldingSourceLabel(row.errorSource), row.error || '', row.requestId || '', row.bindId || '']
      .map(function (value) { return /^[\s]*[=+@-]|^[\t\r\n]/.test(value) ? "'" + value : value; });
  });
  downloadText(moldingBatch.id + '.csv', '\ufeff' + toCSV(['条码', '状态', '来源', '原因', '请求编号', '绑定单号'], values));
};

$('moldingBatchRows').onclick = async function (event) {
  const button = event.target.closest('button[data-molding-reconcile]');
  if (!button || !moldingBatch || moldingBatchRunning) return;
  const id = moldingBatch.id;
  const serialNo = button.dataset.moldingReconcile;
  busy(button, true);
  try {
    const r = await fetch('/cleaner/api/molding/reconcile', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: id, serialNo: serialNo, params: collect() }) });
    const data = await r.json();
    if (!r.ok) throw new Error(data.error || '核实失败');
    if ($('moldingBatchPicker').value === id) await loadMoldingBatch(id);
    toast(serialNo + ' · ' + moldingResultLabel(data.item.status), 'ok');
  } catch (e) { toast(e.message, 'err'); } finally { busy(button, false); }
};

$('moldingHistory').parentElement.ontoggle = async function () {
  if (!this.open) return;
  const box = $('moldingHistory');
  try {
    const r = await fetch('/cleaner/api/molding/history?limit=50');
    const data = await r.json();
    if (!r.ok) throw new Error(data.error);
    const rows = data.items || [];
    box.innerHTML = rows.length ? '<div class="tbl"><div class="scroll" style="max-height:400px"><table><thead><tr><th>完成时间</th><th>条码</th><th>绑定单</th><th>结果</th></tr></thead><tbody>' +
      rows.map(function (row) {
        return '<tr><td>' + esc(row.at || '—') + '</td><td><code class="token">' + esc(row.serialNo || '—') +
          '</code></td><td>' + esc(row.bindId || '—') + '</td><td>' + moldingStatusChip(row.result || (row.ok ? 'success' : 'failed'), row.error) + '</td></tr>';
      }).join('') + '</tbody></table></div></div>' : '<div class="empty">暂无旧版作业记录</div>';
  } catch (error) { box.innerHTML = '<div class="err">' + esc(error.message) + '</div>'; }
};


/* ================= 日志 ================= */
let platformLogEntries = [];
let platformLogMatches = null;
const logModules = [
  ['模具关联产品', /^mold_link|^\/mold-link\//],
  ['料号与上阶查询', /^\/material-trace\//],
  ['ERP 转 MES', /^\/mesconv\//],
  ['IPQC 过站', /^ipqc_|^\/ipqc\//],
  ['路线推进', /^routeflow_|^\/route-run\//],
  ['客户码关联', /^customer_label_|^\/customer-label\//],
  ['条码迁移', /^serial_move_|^serial_move|^\/serial-move\//],
  ['料号迁移', /^material_move_|^material_move|^\/material-move\//],
  ['条码状态查询', /^\/ncr\/api\/query/],
  ['返工助手', /^ncr_|^\/ncr\//],
  ['流程卡对比', /^flow_card_|^\/flow-compare\//],
  ['特采移转检查', /^special_transfer|^specialtransfer|^\/special-transfer\//],
  ['旧系统自助拨交', /^legacy_transfer|^\/legacy-transfer\//],
  ['移转接收', /^transfer_|^\/transfer\//],
  ['完工报工', /^completion_report_|^\/report\//],
  ['成型过站', /^molding|^\/cleaner\/api\/molding/],
  ['条码补建工单', /^wipentry_|^\/wip-import\//],
  ['路线批量保存', /^route_|^\/route\//],
  ['上阶工单', /^upgrade_|^job_|^preview_(barcode|input|created)|^\/upgrade\//],
  ['条码修复', /^\/cleaner\//]
];
const logActions = {
  ipqc_preflight_ready:'检验项目已加载', ipqc_preflight_failed:'加载检验项目失败',
  ipqc_submit_failed:'提交检验失败', ipqc_auto_create_failed:'自动提交检验失败',
  ipqc_barcode_scan_failed:'条码扫码失败', ipqc_completed:'检验已提交',
  ipqc_auto_completed:'自动检验已提交', ipqc_rejected_position:'核对条码实时工序',
  ipqc_responsibility_scan_failed:'登记检验责任人失败', ipqc_product_missing:'缺少产品档案',
  ipqc_create_idem_hit:'沿用已有检验结果', routeflow_started:'开始批次路线推进',
  routeflow_finished:'批次路线推进结束', routeflow_stop_requested:'已请求停止批次',
  transfer_completed:'已提交移转单', transfer_auto_completed:'已自动提交移转单',
  transfer_submit_partial:'移转仅部分完成', transfer_scan_failed:'移转扫码失败',
  completion_report_completed:'报工已提交', completion_report_result:'核对报工结果',
  mold_link:'模具关联产品', completion_report_scan_failed:'报工扫码失败', customer_label_link:'提交客户码关联',
  flow_card_compared:'流程卡对比完成', wipentry_prepared:'补建工单预检完成',
  wipentry_run_done:'补建工单执行结束', job_completed:'批次作业结束', job_stopped:'批次作业已停止',
  preview_created:'已生成预览', workbench_started:'工作台已启动', workbench_stopped:'工作台已退出'
};
const logResults = {success:'成功', warning:'需关注', failed:'失败', info:'过程记录'};

function logFields(message) {
  const values=Object.create(null);
  for(const match of message.matchAll(/(?:^|\s)(\w+)=("(?:[^"\\]|\\.)*"|\S+)/g)){
    let value=match[2];
    if(value.startsWith('"')){
      try{value=JSON.parse(value)}catch{value=value.slice(1,-1)}
    }
    values[match[1]]=value;
  }
  return values;
}

function parsePlatformLog(line) {
  if(!line.trim()||line==='(尚无日志文件)')return null;
  const frame=line.match(/^\[([^\]]+)\]\s+(INFO|WARN|ERROR)\s+(.*)$/);
  const wrapped=frame?.[3]||line;
  const inner=wrapped.match(/^(INFO|WARN|ERROR)\s+(.+)$/);
  const level=inner?.[1]||frame?.[2]||'INFO';
  const message=inner?.[2]||wrapped;
  const http=message.match(/^HTTP\s+(\S+)\s+(\S+)\s+(\d{3})(?:\s+(\S+))?/);
  const event=message.match(/^([a-z][a-z0-9_]+)(?:\s|$)/)?.[1]||'';
  const values=logFields(message);
  const source=logModules.find(([,pattern])=>pattern.test(http?.[2]||event))?.[0]||
    (/条码|号段|备份|回滚|撤销/.test(message)?'条码修复':'工作台');
  let result=level==='ERROR'?'failed':level==='WARN'?'warning':'info';
  let action=logActions[event]||'运行记录';
  let reason=values.error||values.message||'';
  const operation=!!(http&&values.account&&['POST','PUT','PATCH','DELETE'].includes(http[1]));
  if(http){
    const status=Number(http[3]);
    result=status>=400?'failed':'info';
    const path=http[2];
    action=operation?(
      path==='/mold-link/api/bindings'?'已关联料号':path==='/mold-link/api/link'?'模具关联产品':path==='/mold-link/api/molds'?'查找模具':path==='/material-trace/api/find'?'筛选候选物料':path==='/material-trace/api/trace'?'查看上阶分支、工单和下达状态':
      path==='/mesconv/api/convert'?'转换物料档案':path==='/mesconv/api/orders/convert'?'转换订单和工单':path==='/mesconv/api/bom/convert'?'转换 BOM':
      /\/rollback\//.test(path)?'恢复备份':/\/prefix-seq\/apply$/.test(path)?'提交流水号调整':
      /\/preflight$|\/preview$/.test(path)?'执行预检':/\/query$|\/prefix-seq$/.test(path)?'查询数据':
      /\/submit$|\/apply$|\/execute$/.test(path)?'提交作业':'执行操作'
    ):'接口请求';
    reason=http[1]+' '+http[2]+' · HTTP '+http[3]+(http[4]?' · '+http[4]:'');
  }else if(/_partial$/.test(event)||values.status==='unknown'){
    result='warning';
  }else if(/_failed$|_missing$|_rejected$/.test(event)||['failed','invalid'].includes(values.status)||values.status==='error'){
    result='failed';
  }else if(event==='routeflow_finished'&&(Number(values.failed)>0||Number(values.ng)>0)){
    result='warning';
  }else if(event==='flow_card_compared'&&(values.smom==='false'||values.legacy==='false')){
    result='warning';
  }else if((event==='customer_label_link'&&values.status==='success')||/^(ipqc_(auto_)?completed|transfer_(auto_)?completed|completion_report_completed)$/.test(event)){
    result='success';
  }
  if(!reason&&!logActions[event]&&!http)reason=message;
  if(event==='ipqc_rejected_position'){
    reason='条码当前位置 ID '+(values.currentProcessId||'—')+'，提交工序 ID '+(values.selectedProcessId||'—');
    if(values.state)reason+='，条码状态 '+values.state;
    result='warning';
  }
  if(event==='routeflow_finished')reason='合计 '+(values.total||0)+' 条 · 成功 '+(values.ok||0)+' · 不合格 '+(values.ng||0)+' · 失败 '+(values.failed||0);
  if(event==='flow_card_compared')reason='SMOM '+(values.smom==='true'?'已读取':'未取得')+' · 旧流程卡 '+(values.legacy==='true'?'已读取':'未取得');
  if(/^ipqc_(auto_)?completed$/.test(event))reason=values.result==='NG'?'检验结果：不合格':values.result==='OK'?'检验结果：合格':reason;
  const facts=[
    ['条码',values.barcode||values.serial||values.serialNo||(event==='flow_card_compared'?values.code:'')],
    ['操作账号',values.account],['客户码',values.customer],['工单',values.woNo||values.currentWo],['工序',values.process||values.processName],
    ['任务',values.taskNo],['单号',values.docNo],['批次',values.jobId],['耗时',values.durationMs?values.durationMs+' ms':'']
  ].filter(([,value])=>value);
  return {time:frame?.[1]||'',source,result,action,reason,facts,raw:line,technical:(!!http&&!operation)||/^查看日志请求/.test(message)};
}

function renderPlatformLog() {
  const result=$('logLevel').value,source=$('logSource').value,query=$('logSearch').value.trim().toLowerCase();
  const technical=$('logTechnical').checked;
  const entries=platformLogEntries.filter(entry=>(technical||!entry.technical)&&(!result||entry.result===result)&&
    (!source||entry.source===source)&&(!query||[entry.raw,entry.source,entry.action,entry.reason,logResults[entry.result]].join(' ').toLowerCase().includes(query)));
  const count=key=>entries.filter(entry=>entry.result===key).length;
  $('logSummary').textContent='显示 '+entries.length+' 条 · 成功 '+count('success')+' · 需关注 '+count('warning')+' · 失败 '+count('failed')+
    (platformLogMatches===null?'':' · 整天命中 '+platformLogMatches+' 条');
  $('logRows').innerHTML=entries.slice().reverse().map(entry=>{
    const time=entry.time.replace(/\.\d+$/,'');
    return '<article class="log-entry log-'+entry.result+'"><header class="log-entry-head"><span class="log-badge">'+esc(logResults[entry.result])+
      '</span><strong>'+esc(entry.action)+'</strong><span class="log-source">'+esc(entry.source)+'</span><time title="'+esc(entry.time)+'">'+esc(time||'—')+'</time></header>'+
      (entry.facts.length?'<div class="log-facts">'+entry.facts.map(([key,value])=>'<span>'+esc(key)+' <b data-no-i18n>'+esc(value)+'</b></span>').join('')+'</div>':'')+
      (entry.reason?'<p class="log-reason">'+esc(entry.reason)+'</p>':'')+
      '<details class="log-raw"><summary>查看原始日志</summary><pre>'+esc(entry.raw)+'</pre></details></article>';
  }).join('')||'<div class="empty">没有符合当前筛选条件的日志</div>';
}

async function loadLog(wholeDay=false) {
  const button=$('btnLogRefresh');
  if(button.disabled)return;
  button.disabled=true;
  $('logSearchDay').disabled=true;
  $('logSummary').textContent='正在加载日志…';
  try {
    const params=new URLSearchParams();
    const date=$('logDate').value;
    if(date)params.set('date',date);
    if(wholeDay===true&&$('logSearch').value.trim())params.set('q',$('logSearch').value.trim());
    const response=await fetch('/api/platform/log?'+params);
    const data=await response.json();
    if(!response.ok)throw Error(data.error||'加载日志失败');
    $('logPath').textContent=data.path||'—';
    const datePicker=$('logDate');
    datePicker.replaceChildren(new Option('最近一天',''),...(data.dates||[]).map(day=>new Option(day,day)));
    if(date && (data.dates||[]).includes(date))datePicker.value=date;
    platformLogMatches=typeof data.matched==='number'?data.matched:null;
    platformLogEntries=(data.log||'').split('\n').map(parsePlatformLog).filter(Boolean);
    const select=$('logSource'),selected=select.value;
    const sources=[...new Set(platformLogEntries.map(entry=>entry.source))].sort();
    select.replaceChildren(new Option('全部模块',''),...sources.map(source=>new Option(source,source)));
    if(sources.includes(selected))select.value=selected;
    renderPlatformLog();
  } catch(error) {
    $('logSummary').textContent=error.message||'加载日志失败';
  } finally {button.disabled=false;$('logSearchDay').disabled=false}
}
$('btnLogRefresh').onclick=()=>loadLog();
$('logDate').onchange=()=>loadLog();
$('logSearchDay').onclick=()=>loadLog(true);
$('logSearch').onkeydown=event=>{if(event.key==='Enter')loadLog(true)};
$('logLevel').onchange=renderPlatformLog;
$('logSource').onchange=renderPlatformLog;
$('logSearch').oninput=renderPlatformLog;
$('logTechnical').onchange=renderPlatformLog;

/* ================= 初始化 ================= */
document.addEventListener('DOMContentLoaded', async function () {
  loadAll();

  const fromHash = IN_WORKBENCH ? '' : (location.hash || '').replace('#/', '').replace('#', '');
  go(VIEWS[fromHash] ? fromHash : 'home');

  // The embedded workspace starts hidden. Read its configuration on first use.
  if (IN_WORKBENCH) {
    window.addEventListener('cleaner-view-change', function initialize(event) {
      if ($('cleanerWorkspace').hidden) return;
      window.removeEventListener('cleaner-view-change', initialize);
      if (event.detail !== 'settings') { loadConn().then(autoProbe); loadConfig(); }
    });
  } else {
    await loadConn();
    autoProbe();
    loadConfig();
  }
  renderGates();
  syncDock();
  setStepPill('pillStep1', 'idle', '待填写');
  setStepPill('pillStep2', 'idle', '待核对');
  setStepPill('pillStep3', 'idle', '未就绪');

  // 参数变化：旧预览与旧计划立刻作废，避免拿过期核对结果去执行
  FIELDS.forEach(function (f) {
    const el = $(f); if (!el) return;
    el.addEventListener('input', function () {
      saveAll();
      if (f === 'woNo') resetPrintLog('工单号已变更，请重新预览这个工单的打印记录');
      // 重置值有独立监听（它不在 FIELDS 里），这里只处理工单类参数。
      if (previewed || planId) dropPlan('参数已变更');
      syncDock();
    });
  });
  // 打印记录删除选项会改变语句，也必须重新核对
  const dpl = $('delPrintLog');
  if (dpl) dpl.addEventListener('change', function () {
    if (previewed || planId) dropPlan('打印记录选项已变更');
    if (dpl.checked) toast('已勾选删除打印记录：按工单号整单删除，不受号段限制', 'err');
    syncDock();
  });

  // 计划有效期倒计时
  setInterval(function () { tickPlan(); }, 1000);

  // 首次进入给一句可执行的提示
  setTimeout(function () {
    if (!IN_WORKBENCH && !vault.configured) toast('还没有保存连接信息：先到「系统配置」填好并保存', 'err');
  }, 1200);
  if (IN_WORKBENCH) window.dispatchEvent(new CustomEvent('cleaner-ready'));
});
})();
