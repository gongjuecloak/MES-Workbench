// 测试用：在 Node 里构造最小 DOM，让 DOMPurify / turndown 能跑。
// 必须作为入口的第一个 import，ESM 按依赖顺序求值，保证全局对象先就位。
import { JSDOM } from 'jsdom'

const dom = new JSDOM('<!doctype html><html><body></body></html>', { url: 'http://127.0.0.1:8787/' })

globalThis.window = dom.window
globalThis.document = dom.window.document
globalThis.location = dom.window.location
globalThis.Node = dom.window.Node
globalThis.HTMLElement = dom.window.HTMLElement
globalThis.DOMParser = dom.window.DOMParser
// Node 22 的 navigator 是只读 getter，用 defineProperty 覆盖
try { Object.defineProperty(globalThis, 'navigator', { value: dom.window.navigator, configurable: true }) } catch { /* 忽略 */ }
