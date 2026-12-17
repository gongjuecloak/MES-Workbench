// 统一 API 客户端：对接现有 Go 后端，保持登录态、统一错误处理。

export class ApiError extends Error {
  status: number
  body: string
  constructor(status: number, body: string) {
    super(`HTTP ${status}: ${body}`)
    this.status = status
    this.body = body
  }
}

let onUnauthorized: (() => void) | null = null
export function setUnauthorizedHandler(fn: () => void) { onUnauthorized = fn }

export interface RequestOpts extends RequestInit {
  json?: unknown
  silent?: boolean
}

export async function request<T = unknown>(path: string, opts: RequestOpts = {}): Promise<T> {
  const { json, silent, headers, ...rest } = opts
  const h = new Headers(headers)
  if (json !== undefined && !(json instanceof FormData)) h.set('Content-Type', 'application/json')
  h.set('X-Requested-With', 'XMLHttpRequest')

  let res: Response
  try {
    res = await fetch(path, {
      credentials: 'same-origin',
      ...rest,
      headers: h,
      body: json instanceof FormData ? json : json !== undefined ? JSON.stringify(json) : rest.body,
    })
  } catch (e) {
    throw new Error(`网络错误：无法连接服务（${(e as Error).message}）`)
  }

  if (!res.ok) {
    const body = await res.text().catch(() => '')
    if (res.status === 401 && path !== '/api/login') onUnauthorized?.()
    if (!silent) console.warn('[api]', path, res.status, body.slice(0, 200))
    throw new ApiError(res.status, body)
  }

  const ct = res.headers.get('content-type') || ''
  if (ct.includes('application/json')) return res.json() as Promise<T>
  return res.text() as unknown as T
}

export const api = {
  get: <T = unknown>(p: string, silent = false) => request<T>(p, { silent }),
  post: <T = unknown>(p: string, json?: unknown, silent = false) => request<T>(p, { method: 'POST', json, silent }),
  put: <T = unknown>(p: string, json?: unknown, silent = false) => request<T>(p, { method: 'PUT', json, silent }),
  del: <T = unknown>(p: string, json?: unknown, silent = false) => request<T>(p, { method: 'DELETE', json, silent }),
}
