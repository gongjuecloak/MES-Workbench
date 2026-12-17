(() => {
  const request = window.fetch.bind(window);
  const pending = new Map();
  let interval;
  let indicator;
  const messages = {
    'zh-CN': ['正在加载', '秒'],
    'zh-TW': ['正在載入', '秒'],
    vi: ['Đang tải', 'giây']
  };

  function update() {
    const oldest = Math.min(...pending.values());
    const seconds = Math.floor((Date.now() - oldest) / 1000);
    if (!document.body || seconds < 1 || !pending.size) {
      if (indicator) indicator.hidden = true;
      return;
    }
    if (!indicator) {
      indicator = document.createElement('div');
      indicator.dataset.noI18n = '';
      indicator.style.cssText = 'position:fixed;top:8px;right:16px;z-index:2147483647;min-width:145px;padding:7px 12px;border:1px solid var(--wb-line,#a6cdca);border-radius:8px;background:var(--wb-surface,#fff);color:var(--wb-brand-dark,#175d58);font:13px var(--wb-sans,system-ui);box-shadow:0 2px 8px #0002;pointer-events:none';
      const label = document.createElement('span');
      label.setAttribute('role','status');
      const elapsed = document.createElement('span');
      elapsed.setAttribute('aria-hidden','true');
      const progress = document.createElement('progress');
      progress.style.cssText = 'display:block;width:100%;height:5px;margin-top:3px;accent-color:var(--wb-brand,#16786f)';
      progress.setAttribute('aria-hidden','true');
      indicator.append(label, elapsed, progress);
      document.body.append(indicator);
    }
    const [label, unit] = messages[localStorage.getItem('smom-helper-language')] || messages['zh-CN'];
    if (indicator.firstElementChild.textContent !== label) indicator.firstElementChild.textContent = label;
    indicator.children[1].textContent = ` · ${seconds} ${unit}`;
    indicator.hidden = false;
  }

  window.fetch = async (input, options) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href);
    const headers = new Headers(options?.headers || (input instanceof Request ? input.headers : undefined));
    const isAPI = /(^|\/)api\//.test(url.pathname);
    if (url.origin !== location.origin || !isAPI || headers.get('Accept') === 'application/x-ndjson') {
      return request(input, options);
    }
    const id = Symbol();
    pending.set(id, Date.now());
    if (!interval) interval = setInterval(update, 250);
    function done() {
      pending.delete(id);
      if (!pending.size) {
        clearInterval(interval);
        interval = undefined;
      }
      update();
    }
    try {
      return await request(input, options);
    } finally {
      done();
    }
  };
})();
