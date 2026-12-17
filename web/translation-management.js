(() => {
  'use strict';
  const localization = window.workbenchLocalization;
  const $ = id => document.getElementById(id);
  const locale = $('locale');
  const pageSize = 40;
  let custom = Object.create(null);
  let dictionary = {traditional:{}, vietnamese:{}};
  let sources = [];
  let page = 0;

  function collectSources() {
    const terms = new Set([...Object.keys(dictionary.traditional), ...Object.keys(dictionary.vietnamese)]);
    for (const language of Object.values(custom)) {
      Object.keys(language.translations).forEach(term => terms.add(term));
    }
    if (parent !== window) {
      parent.workbenchTranslationTerms?.().forEach(term => terms.add(term));
      for (const frame of parent.document.querySelectorAll('iframe')) {
        if (frame.contentWindow === window) continue;
        try { frame.contentWindow.workbenchTranslationTerms?.().forEach(term => terms.add(term)); } catch {}
      }
    }
    sources = [...terms].sort((a,b) => a.localeCompare(b, 'zh-CN'));
  }

  function defaultText(source, lang) {
    if (lang === 'zh-CN') return source;
    if (lang === 'vi' && Object.hasOwn(dictionary.vietnamese, source)) return dictionary.vietnamese[source];
    if (lang === 'zh-TW') {
      return Object.hasOwn(dictionary.traditional, source) ? dictionary.traditional[source] :
        source.replace(/\p{Script=Han}/gu, part => dictionary.traditional[part] ?? part);
    }
    return '';
  }

  function button(label, action) {
    const node = document.createElement('button');
    node.type = 'button';
    node.textContent = label;
    node.onclick = action;
    return node;
  }

  function textCell(text) {
    const cell = document.createElement('td');
    cell.setAttribute('data-no-i18n', '');
    cell.textContent = text;
    return cell;
  }

  function save() {
    localization.save(custom);
    $('message').textContent = '已保存';
  }

  function setTerm(lang, source, value) {
    custom[lang] ||= {label:localization.defaults[lang] || lang, translations:Object.create(null)};
    if (value) custom[lang].translations[source] = value;
    else delete custom[lang].translations[source];
    try { save(); } catch (error) { reload(); throw error; }
  }

  function renderRow(source, lang, translations) {
    const hasOverride = Object.hasOwn(translations, source);
    const fallback = defaultText(source, lang);
    const row = document.createElement('tr');
    const edit = document.createElement('td');
    const controls = document.createElement('td');
    controls.className = 'actions';
    const form = document.createElement('form');
    const input = document.createElement('input');
    input.type = 'text';
    input.required = true;
    input.autocomplete = 'off';
    input.setAttribute('aria-label', '自定义译文');
    input.value = translations[source] ?? '';
    form.append(input);
    edit.append(form);
    const submit = button('保存', () => form.requestSubmit());
    const reset = button('恢复默认', () => {
      try { setTerm(lang, source, ''); render(); } catch (error) { $('message').textContent = error.message; }
    });
    reset.disabled = !hasOverride;
    form.onsubmit = event => {
      event.preventDefault();
      const value = input.value.trim();
      if (!value) return;
      try {
        setTerm(lang, source, value);
        input.value = value;
        reset.disabled = false;
      } catch (error) { $('message').textContent = error.message; }
    };
    controls.append(submit, reset);
    row.append(textCell(source), textCell(fallback || '—'), edit, controls);
    return row;
  }

  function render() {
    const lang = locale.value;
    const translations = custom[lang]?.translations || Object.create(null);
    const filter = $('filter').value;
    const query = $('search').value.trim().toLocaleLowerCase();
    const matches = sources.filter(source => {
      const hasOverride = Object.hasOwn(translations, source);
      if (filter === 'custom' && !hasOverride) return false;
      const fallback = defaultText(source, lang);
      if (filter === 'missing' && (hasOverride || fallback)) return false;
      return !query || [source, translations[source], fallback].some(value => value?.toLocaleLowerCase().includes(query));
    });
    const pages = Math.max(1, Math.ceil(matches.length / pageSize));
    page = Math.min(page, pages - 1);
    $('terms').replaceChildren(...matches.slice(page * pageSize, (page + 1) * pageSize).map(source => renderRow(source, lang, translations)));
    $('summary').textContent = `${matches.length} 条 · ${page + 1} / ${pages}`;
    $('prev').disabled = page === 0;
    $('next').disabled = page + 1 === pages;
  }

  function reload(preferred = locale.value || localization.currentLanguage()) {
    custom = localization.load();
    const labels = {...localization.defaults, ...Object.fromEntries(Object.entries(custom).map(([code, lang]) => [code, lang.label]))};
    locale.replaceChildren(...Object.entries(labels).map(([code, name]) => new Option(name, code, false, code === preferred)));
    collectSources();
    render();
  }

  for (const id of ['locale','search','filter']) $(id).oninput = () => {page = 0; render();};
  $('prev').onclick = () => {page--; render();};
  $('next').onclick = () => {page++; render();};
  $('new-term').onsubmit = event => {
    event.preventDefault();
    const form = event.target;
    const source = form.elements.source.value.trim();
    const value = form.elements.translation.value.trim();
    if (!source || !value) return;
    try {
      setTerm(locale.value, source, value);
      form.reset();
      $('search').value = source;
      $('filter').value = 'all';
      page = 0;
      collectSources();
      render();
    } catch (error) { $('message').textContent = error.message; }
  };
  $('new-language').onsubmit = event => {
    event.preventDefault();
    const form = event.target;
    const code = form.elements.code.value.trim();
    const label = form.elements.label.value.trim();
    if (!code || !label) return;
    if (custom[code] || Object.hasOwn(localization.defaults, code)) {
      $('message').textContent = '该语言已存在';
      return;
    }
    custom[code] = {label, translations:Object.create(null)};
    try { save(); form.reset(); page = 0; reload(code); }
    catch (error) { delete custom[code]; $('message').textContent = error.message; }
  };
  $('export').onclick = () => {
    const url = URL.createObjectURL(new Blob([JSON.stringify(custom, null, 2)], {type:'application/json'}));
    const link = document.createElement('a');
    link.href = url;
    link.download = 'workbench-translations.json';
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };
  const file = $('file');
  $('import').onclick = () => file.click();
  file.onchange = async () => {
    if (!file.files.length) return;
    try {
      if (file.files[0].size > 2 * 1024 * 1024) throw Error('翻译文件不能超过 2 MB');
      const imported = localization.readConfig(await file.files[0].text());
      const merged = localization.load();
      for (const [code, config] of Object.entries(imported)) {
        const terms = merged[code]?.translations ?? Object.create(null);
        merged[code] = {label:config.label, translations:Object.assign(terms, config.translations)};
      }
      localization.save(merged);
      page = 0;
      reload();
      $('message').textContent = '已导入翻译配置';
    } catch (error) { $('message').textContent = error.message; }
    finally { file.value = ''; }
  };
  if (parent !== window) {
    $('back').hidden = false;
    $('back').onclick = () => parent.dispatchEvent(new Event('workbench-translations-back'));
  }
  window.addEventListener('storage', event => {if (event.key === localization.configStorageKey) reload()});
  window.addEventListener('workbench-translations-open', () => reload());
  localization.ready.then(() => {
    dictionary = localization.dictionary();
    reload();
  }).catch(error => {
    reload();
    $('message').textContent = error.message;
  });
})();
