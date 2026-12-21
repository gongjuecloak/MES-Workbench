(() => {
  'use strict';
  const preference = 'smom-helper-language';
  const fontPreference = 'smom-workbench-font';
  const storageKey = 'smom-workbench-translations-v1';
  const defaults = {'zh-CN':'简体中文', 'zh-TW':'繁體中文', vi:'Tiếng Việt'};
  const ignored = 'script,style,pre,code,[contenteditable],[data-no-i18n]';
  const ignoredText = ignored + ',textarea';
  const content = /\p{Script=Han}/u;
  const savedText = new WeakMap();
  const savedAttrs = new WeakMap();
  const attrs = ['title', 'placeholder', 'aria-label', 'alt'];
  let custom = Object.create(null);
  let dictionary = {traditional:{}, vietnamese:{}};
  let vietnamesePattern;
  let vietnameseTemplates = [];
  let lang = 'zh-CN';
  let translationPattern;
  let controls;
  let pending = new Set();
  let scheduled = false;

  function readConfig(value) {
    const data = JSON.parse(value || '{}');
    if (!data || typeof data !== 'object' || Array.isArray(data)) throw Error('配置必须是 JSON 对象');
    const output = Object.create(null);
    for (const [locale, entry] of Object.entries(data)) {
      if (!/^[a-z]{2,3}(?:-[a-zA-Z0-9]{2,8})*$/.test(locale) || !entry || typeof entry !== 'object' ||
          typeof entry.label !== 'string' || !entry.label.trim() || !entry.translations ||
          typeof entry.translations !== 'object' || Array.isArray(entry.translations)) throw Error('语言配置格式无效');
      const translations = Object.create(null);
      for (const [original, translated] of Object.entries(entry.translations)) {
        if (!original.trim() || typeof translated !== 'string') throw Error('每条译文都需要原文和文本值');
        translations[original.trim()] = translated;
      }
      output[locale] = {label:entry.label.trim(), translations};
    }
    return output;
  }

  function pattern(keys) {
    const terms = keys.filter(Boolean).sort((a,b) => b.length-a.length);
    return terms.length ? new RegExp(terms.map(term => term.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|'), 'g') : null;
  }

  function translate(value) {
    const original = value.trim();
    const exact = custom[lang]?.translations;
    if (exact && Object.hasOwn(exact, original)) return value.replace(original, () => exact[original]);
    if (!content.test(value)) return value;
    if (lang === 'zh-TW') {
      return value.split(/(确认保存)/).map(part => part === '确认保存' ? part :
        part.replace(translationPattern || /\p{Script=Han}/gu,
          term => exact?.[term] ?? dictionary.traditional[term] ?? term)).join('');
    }
    if (lang === 'vi' && (translationPattern || vietnamesePattern)) {
      if (Object.hasOwn(dictionary.vietnamese, original)) return value.replace(original, () => dictionary.vietnamese[original]);
      for (const [matcher, keys, target] of vietnameseTemplates) {
        const match = original.match(matcher);
        if (!match) continue;
        const values = Object.fromEntries(keys.map((key,index)=>[key,match[index+1]]));
        return value.replace(original,()=>target.replace(/\{(\w+)\}/g,(token,key)=>values[key]??token));
      }
      return value.split(/(确认保存)/).map(part => part === '确认保存' ? part :
        part.replace(translationPattern || vietnamesePattern, term => exact?.[term] ?? dictionary.vietnamese[term] ?? term)).join('');
    }
    return value;
  }

  function updateText(node) {
    const parent = node.parentElement;
    if (!parent || parent.closest(ignoredText)) return;
    const current = node.nodeValue;
    const previous = savedText.get(node);
    const original = previous?.rendered === current ? previous.original : current;
    if (!original.trim()) return;
    const rendered = translate(original);
    savedText.set(node, {original, rendered});
    if (current !== rendered) {
      // An option without a value uses its label as the submitted value.
      if (parent.tagName === 'OPTION' && !parent.hasAttribute('value')) parent.value = parent.value;
      node.nodeValue = rendered;
    }
  }

  function updateAttributes(element) {
    if (element.closest(ignored)) return;
    const previous = savedAttrs.get(element) || {};
    for (const attr of attrs) {
      const current = element.getAttribute(attr);
      if (current === null) {
        delete previous[attr];
        continue;
      }
      const original = previous[attr]?.rendered === current ? previous[attr].original : current;
      const rendered = translate(original);
      previous[attr] = {original, rendered};
      if (current !== rendered) element.setAttribute(attr, rendered);
    }
    if (Object.keys(previous).length) savedAttrs.set(element, previous);
  }

  function walk(root) {
    if (root.nodeType === Node.TEXT_NODE) return updateText(root);
    if (root.nodeType !== Node.ELEMENT_NODE || root.closest(ignored)) return;
    updateAttributes(root);
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT, {
      acceptNode(node) {
        return node.nodeType === Node.ELEMENT_NODE && node.matches(ignored) ? NodeFilter.FILTER_REJECT : NodeFilter.FILTER_ACCEPT;
      }
    });
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      if (node.nodeType === Node.TEXT_NODE) updateText(node);
      else updateAttributes(node);
    }
  }

  let needsTranslation = false;
  function refresh() {
    const restoreOriginals = needsTranslation;
    try { custom = readConfig(localStorage.getItem(storageKey)); } catch {}
    lang = localStorage.getItem(preference) || 'zh-CN';
    const locales = {...defaults, ...Object.fromEntries(Object.entries(custom).map(([code, value]) => [code, value.label]))};
    if (!Object.hasOwn(locales, lang)) lang = 'zh-CN';
    document.documentElement.lang = lang;
    const keys = Object.keys(custom[lang]?.translations || {});
    translationPattern = keys.length && lang === 'vi' ? pattern([...keys, ...Object.keys(dictionary.vietnamese)]) :
      keys.length && lang === 'zh-TW' ? pattern([...keys, ...Object.keys(dictionary.traditional)]) : null;
    if (controls) {
      controls.language.replaceChildren(...Object.entries(locales).map(([code, label]) => new Option(label, code, false, code === lang)));
      controls.edit.textContent = translate('编辑翻译');
      controls.language.setAttribute('aria-label', translate('界面语言'));
    }
    needsTranslation = lang !== 'zh-CN' || keys.length > 0;
    if (needsTranslation || restoreOriginals) walk(document.documentElement);
    dispatchEvent(new Event("workbench-localization-updated"));
  }

  function terms() {
    const result = new Set();
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      if (!node.parentElement || node.parentElement.closest(ignoredText + ',.translation-editor')) continue;
      const original = (savedText.get(node)?.original || node.nodeValue).trim();
      if (original && original.length <= 180) result.add(original);
    }
    document.querySelectorAll('[title],[placeholder],[aria-label],[alt]').forEach(element => {
      if (element.closest(ignored + ',.translation-editor')) return;
      for (const attr of attrs) {
        const value = savedAttrs.get(element)?.[attr]?.original || element.getAttribute(attr);
        if (value?.trim()) result.add(value.trim());
      }
    });
    return [...result];
  }
  window.workbenchTranslationTerms = terms;

  function setupControls() {
    const mount = document.getElementById('workbench-language');
    if (!mount) return;
    const language = document.createElement('select');
    const edit = document.createElement('button');
    edit.type = 'button';
    edit.className = 'head-login';
    edit.onclick = () => document.querySelector('.module-link[data-module="translations"]')?.click();
    language.onchange = () => {
      localStorage.setItem(preference, language.value);
      refresh();
    };
    mount.append(language, edit);
    controls = {language, edit};
  }

  function applyFont() {
    const saved = localStorage.getItem(fontPreference);
    const allowed = ['system', 'source-sans', 'source-serif', 'yahei', 'dengxian', 'harmony', 'sarasa',
      'pingfang', 'inter', 'aptos', 'roboto', 'arial', 'wenkai', 'songti', 'kaiti'];
    const font = allowed.includes(saved) ? saved : 'system';
    document.documentElement.dataset.wbFont = font;
    const picker = document.getElementById('workbenchFont');
    if (picker) picker.value = font;
  }

  const observer = new MutationObserver(records => {
    if (!needsTranslation) return;
    for (const record of records) {
      if (record.type === 'childList') for (const node of record.addedNodes) pending.add(node);
      else pending.add(record.target);
    }
    if (scheduled || !pending.size) return;
    scheduled = true;
    requestAnimationFrame(() => {
      scheduled = false;
      const changed = pending;
      pending = new Set();
      for (const node of changed) if (node.isConnected) walk(node);
    });
  });
  setupControls();
  applyFont();
  document.getElementById('workbenchFont')?.addEventListener('change', event => {
    localStorage.setItem(fontPreference, event.target.value);
    applyFont();
  });
  refresh();
  observer.observe(document.documentElement, {subtree:true, childList:true, characterData:true, attributes:true, attributeFilter:attrs});
  addEventListener('storage', event => {
    if (event.key === preference || event.key === storageKey || event.key === null) refresh();
    if (event.key === fontPreference || event.key === null) applyFont();
  });
  addEventListener('workbench-language-change', refresh);
  for (const name of ['alert','confirm']) {
    const original = window[name].bind(window);
    window[name] = message => original(typeof message === 'string' ? translate(message) : message);
  }
  // Same-origin module frames can reuse the shell's parsed dictionary.
  let shared
  try { if (parent !== window) shared = parent.workbenchLocalization } catch {}
  const ready = (shared ? shared.ready.then(() => shared.dictionary()) : fetch('/assets/translations.json').then(response => {
    if (!response.ok) throw Error('基础词库加载失败');
    return response.json();
  })).then(data => {
    dictionary = data;
    vietnamesePattern = pattern(Object.keys(dictionary.vietnamese).filter(term=>!term.includes('{')));
    vietnameseTemplates = Object.entries(dictionary.vietnamese).filter(([term])=>/\{\w+\}/.test(term)).map(([term,target])=>{
      const parts=term.split(/\{(\w+)\}/);
      const escaped=parts.map((part,index)=>index%2?'(.+?)':part.replace(/[.*+?^${}()|[\]\\]/g,'\\$&'));
      return [new RegExp('^'+escaped.join('')+'$'),parts.filter((_,index)=>index%2),target];
    });
    refresh();
  });
  ready.catch(() => {});
  window.workbenchLocalization = {
    defaults,
    translate,
    ready,
    dictionary: () => dictionary,
    readConfig,
    load: () => readConfig(localStorage.getItem(storageKey)),
    save: data => {
      localStorage.setItem(storageKey, JSON.stringify(readConfig(JSON.stringify(data))));
      dispatchEvent(new Event('workbench-language-change'));
    },
    currentLanguage: () => lang,
    configStorageKey: storageKey
  };
})();
