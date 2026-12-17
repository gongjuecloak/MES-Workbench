import { reactive } from 'vue'

export interface ToastItem { id: number; msg: string; kind: string }

export const toasts = reactive<{ items: ToastItem[] }>({ items: [] })
let seq = 0

export function toast(msg: string, kind: 'success' | 'error' | 'warning' | '' = '', ms = 2800) {
  const id = ++seq
  toasts.items.push({ id, msg, kind })
  setTimeout(() => {
    const i = toasts.items.findIndex(t => t.id === id)
    if (i >= 0) toasts.items.splice(i, 1)
  }, ms)
}
