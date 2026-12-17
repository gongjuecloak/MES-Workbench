import { api } from './client'

export interface MeInfo {
  name: string
  role: 'admin' | 'editor' | 'viewer'
  authEnabled?: boolean
}

export const authApi = {
  me: () => api.get<MeInfo>('/api/me', true),
}
