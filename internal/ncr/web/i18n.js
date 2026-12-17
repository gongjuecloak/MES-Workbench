const barcodeI18n = (() => {
  const preference = 'smom-helper-language';
  const labels = {
    'zh-CN': {
      intro:"使用当前 SMOM 登录查询。移转、接收和入模仅显示路线，不执行扫码。",
      probe:"核验 IPQC 条码及报工任务（只读）",
      stop:"停止",
      check:"下一站验证",
      reply:"MES 反馈",
      basis:"路线及依据",
      moldTitle:"要求模具",
      plan:"计划开始时间",
      done:"已完成",
      notDone:"未完成",
      readOnly:"未实测",
      unknown:"节点待核实",
      unregistered:"未配置站点",
      ScanAccepted:"是 · 未提交",
      Rejected:"否 · MES 拒绝",
      TaskFound:"有任务，未扫码",
      NoTask:"未找到任务",
      DirectionRequired:"需选择升阶方向",
      starting:"正在读取 SMOM 流程卡…",
      cancelled:"已停止",
      mismatch:"返回条码不一致",
      halted:"已停止，请核对 MES 待提交明细后再继续",
      summary:"已查 {n} 条，查询异常 {errors} 条，扫码通过 {ok} 条，MES 拒绝 {ng} 条",
      title:'条码状态查询', language:'语言', batch:'批量条码', placeholder:'最多 10000 条，支持换行、空格、逗号或分号分隔',
      query:'查询状态', add:'加入待处理', results:'查询结果', barcode:'条码', current:'当前工序', next:'下一工序',
      completion:'当前工序完成状态', operationTime:'最近操作时间', passTime:'最近过站时间', passProcess:'最近过站工序',
      status:'条码状态', workOrder:'工单', material:'物料', ncr:'不良品单', disposal:'处置状态', warning:'查询提示',
      invalid:'请输入 1 至 10000 个条码', querying:'正在查询 {n} 条', queried:'已查询 {n} 条，异常 {errors} 条',
      failed:'查询失败', noRecord:'无记录', pending:'待确认', init:'正在加载工作台会话', retry:'重新加载',
      loading:'正在加载 {n} / {total}', added:'已加入 {n} 条，失败 {errors} 条，重复 {duplicates} 条',
      WG:'已完工', KG:'已开工', JY:'待检验', NG:'检验不合格', CREATED:'已创建', OK:'合格', BF:'已报废', REVOKE:'已撤销',
      PENDING:'待处理', PROCESSING:'处理中', COMPLETED:'已完成', DISPOSED:'已处置', CLOSED:'已关闭', CANCELLED:'已取消', PROCESSED:'已处理',
      unfinished:'未完工', nextOperation:'下一工序作业', nextAvailability:'下一工序是否可进行', nextReason:'下一工序错误或说明', passed:'已过站', unpassed:'未过站', unverified:'未验证', blocked:'不可进行', ready:'扫码校验通过', noStatus:'MES 未返回状态', unknownStatus:'无法识别状态：{code}', scrollbar:'横向滚动结果表格'
    },
    'zh-TW': {
      intro:"使用目前 SMOM 登入查詢。移轉、接收和入模僅顯示路線，不執行掃碼。",
      probe:"核驗 IPQC 條碼及報工任務（唯讀）",
      stop:"停止",
      check:"下一站驗證",
      reply:"MES 回饋",
      basis:"路線及依據",
      moldTitle:"要求模具",
      plan:"計劃開始時間",
      done:"已完成",
      notDone:"未完成",
      readOnly:"未實測",
      unknown:"節點待核實",
      unregistered:"未設定站點",
      ScanAccepted:"是 · 未提交",
      Rejected:"否 · MES 拒絕",
      TaskFound:"有任務，未掃碼",
      NoTask:"未找到任務",
      DirectionRequired:"需選擇升階方向",
      starting:"正在讀取 SMOM 流程卡…",
      cancelled:"已停止",
      mismatch:"回傳條碼不一致",
      halted:"已停止，請核對 MES 待提交明細後再繼續",
      summary:"已查 {n} 筆，查詢異常 {errors} 筆，掃碼通過 {ok} 筆，MES 拒絕 {ng} 筆",
      title:'條碼狀態查詢', language:'語言', batch:'批次條碼', placeholder:'最多 10000 筆，支援換行、空格、逗號或分號分隔',
      query:'查詢狀態', add:'加入待處理', results:'查詢結果', barcode:'條碼', current:'目前工序', next:'下一工序',
      completion:'目前工序完成狀態', operationTime:'最近操作時間', passTime:'最近過站時間', passProcess:'最近過站工序',
      status:'條碼狀態', workOrder:'工單', material:'物料', ncr:'不良品單', disposal:'處置狀態', warning:'查詢提示',
      invalid:'請輸入 1 至 10000 個條碼', querying:'正在查詢 {n} 筆', queried:'已查詢 {n} 筆，異常 {errors} 筆',
      failed:'查詢失敗', noRecord:'無記錄', pending:'待確認', init:'正在載入工作台工作階段', retry:'重新載入',
      loading:'正在載入 {n} / {total}', added:'已加入 {n} 筆，失敗 {errors} 筆，重複 {duplicates} 筆',
      WG:'已完工', KG:'已開工', JY:'待檢驗', NG:'檢驗不合格', CREATED:'已建立', OK:'合格', BF:'已報廢', REVOKE:'已撤銷',
      PENDING:'待處理', PROCESSING:'處理中', COMPLETED:'已完成', DISPOSED:'已處置', CLOSED:'已關閉', CANCELLED:'已取消', PROCESSED:'已處理',
      unfinished:'未完工', nextOperation:'下一工序作業', nextAvailability:'下一工序能否進行', nextReason:'下一工序錯誤或說明', passed:'已過站', unpassed:'未過站', unverified:'未驗證', blocked:'無法進行', ready:'掃碼驗證通過', noStatus:'MES 未回傳狀態', unknownStatus:'無法辨識狀態：{code}', scrollbar:'橫向捲動結果表格'
    },
    vi: {
      intro:"Dùng phiên SMOM hiện tại. Chuyển giao, tiếp nhận và vào khuôn chỉ hiển thị quy trình, không quét.",
      probe:"Kiểm tra mã IPQC và nhiệm vụ báo công (chỉ đọc)",
      stop:"Dừng",
      check:"Kiểm tra trạm sau",
      reply:"Phản hồi MES",
      basis:"Quy trình và căn cứ",
      moldTitle:"Khuôn yêu cầu",
      plan:"Thời gian dự kiến",
      done:"Đã hoàn thành",
      notDone:"Chưa hoàn thành",
      readOnly:"Chưa quét thử",
      unknown:"Cần kiểm tra bước",
      unregistered:"Chưa cấu hình trạm",
      ScanAccepted:"Có · Chưa gửi",
      Rejected:"Không · MES từ chối",
      TaskFound:"Có nhiệm vụ, chưa quét",
      NoTask:"Không có nhiệm vụ",
      DirectionRequired:"Cần chọn hướng nâng cấp",
      starting:"Đang đọc phiếu quy trình SMOM…",
      cancelled:"Đã dừng",
      mismatch:"Mã trả về không khớp",
      halted:"Đã dừng, hãy kiểm tra chi tiết chờ gửi trên MES",
      summary:"Đã tra {n} mã, lỗi {errors}, quét đạt {ok}, MES từ chối {ng}",
      title:'Tra cứu trạng thái mã vạch', language:'Ngôn ngữ', batch:'Danh sách mã vạch', placeholder:'Tối đa 10000 mã, cách nhau bằng dòng mới, dấu cách, dấu phẩy hoặc dấu chấm phẩy',
      query:'Tra cứu trạng thái', add:'Thêm vào danh sách chờ xử lý', results:'Kết quả tra cứu', barcode:'Mã vạch',
      current:'Công đoạn hiện tại', next:'Công đoạn tiếp theo', completion:'Tiến độ công đoạn hiện tại',
      operationTime:'Thao tác gần nhất', passTime:'Qua công đoạn gần nhất', passProcess:'Công đoạn đã qua gần nhất',
      status:'Trạng thái mã vạch', workOrder:'Lệnh sản xuất', material:'Vật liệu', ncr:'Phiếu NCR', disposal:'Trạng thái xử lý', warning:'Ghi chú tra cứu',
      invalid:'Nhập từ 1 đến 10000 mã vạch', querying:'Đang tra cứu {n} mã', queried:'Đã tra cứu {n} mã, {errors} mã có lỗi',
      failed:'Tra cứu thất bại', noRecord:'Không có bản ghi', pending:'Chờ xác nhận', init:'Đang tải phiên làm việc', retry:'Tải lại',
      loading:'Đang tải {n} / {total}', added:'Đã thêm {n} mã, lỗi {errors} mã, trùng {duplicates} mã',
      WG:'Đã hoàn thành công đoạn', KG:'Đã bắt đầu', JY:'Chờ kiểm tra', NG:'Kiểm tra không đạt', CREATED:'Đã tạo', OK:'Đạt', BF:'Đã loại bỏ', REVOKE:'Đã thu hồi',
      PENDING:'Chờ xử lý', PROCESSING:'Đang xử lý', COMPLETED:'Đã hoàn thành', DISPOSED:'Đã xử lý', CLOSED:'Đã đóng', CANCELLED:'Đã hủy', PROCESSED:'Đã xử lý',
      unfinished:'Chưa hoàn thành', nextOperation:'Thao tác ở công đoạn tiếp theo', nextAvailability:'Khả năng thực hiện công đoạn tiếp theo', nextReason:'Lỗi hoặc lý do ở công đoạn tiếp theo', passed:'Đã qua công đoạn', unpassed:'Chưa qua công đoạn', unverified:'Chưa kiểm chứng', blocked:'Không thể thực hiện', ready:'Đạt kiểm tra quét mã', noStatus:'MES chưa trả về trạng thái', unknownStatus:'Không nhận diện được trạng thái: {code}', scrollbar:'Cuộn ngang bảng kết quả'
    }
  };
  const supported = lang => Object.hasOwn(labels, lang) ? lang : 'zh-CN';
  function text(lang, key, values = {}) {
    return (labels[supported(lang)][key] ?? key).replace(/\{(\w+)\}/g, (match, name) => values[name] ?? match);
  }
  function apply(lang) {
    document.querySelectorAll('[data-barcode-text]').forEach(el => {el.textContent = text(lang, el.dataset.barcodeText)});
    document.querySelectorAll('[data-barcode-placeholder]').forEach(el => {el.placeholder = text(lang, el.dataset.barcodePlaceholder)});
  }
  function status(lang, value) {
    if (value?.startsWith('无法识别状态：')) return text(lang, 'unknownStatus', {code:value.split('：')[1]});
    const keys = {'已过站':'passed', '未过站':'unpassed', '未验证':'unverified', '不可进行':'blocked', '扫码校验通过':'ready', '状态未返回':'noStatus', '待确认':'pending', '已完工':'WG', '未完工':'unfinished', '待检验':'JY', '检验不合格':'NG'};
    return value ? text(lang, Object.hasOwn(keys, value) ? keys[value] : value) : '';
  }
  async function query(values, progress) {
    const response = await fetch('api/query', {
      method:'POST',
      headers:{'Content-Type':'application/json', Accept:'application/x-ndjson'},
      body:JSON.stringify({barcodes:values.join('\n')})
    });
    if (!response.ok) {
      const error = await response.json().catch(() => ({}));
      throw new Error(error.error || `HTTP ${response.status}`);
    }
    const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
    let pending = '', rows;
    function consume(line) {
      if (!line.trim()) return;
      const event = JSON.parse(line);
      if (Array.isArray(event.rows)) rows = event.rows;
      else progress(event.completed, event.total);
    }
    try {
      while (true) {
        const {done, value} = await reader.read();
        if (done) break;
        pending += value;
        const lines = pending.split('\n');
        pending = lines.pop();
        lines.forEach(consume);
      }
      consume(pending);
      if (!rows) throw new Error(text(localStorage.getItem(preference), 'failed'));
      return rows;
    } finally {
      await reader.cancel().catch(() => {});
    }
  }
  function reason(row) {
    if (['扫码校验通过','只读预检通过'].includes(row.nextAvailability)) return '';
    return row.nextReason || row.error;
  }
  function decision(lang, availability) {
    const labels = supported(lang) === 'vi' ? ['Không', 'Có'] : ['否', '是'];
    return labels[Number(availability === '扫码校验通过' || availability === '只读预检通过')];
  }
  return {preference, supported, text, apply, status, query, decision, reason};
})();
