export interface Health {
  status: 'ok'
  service: 'mealmate-server'
}

export type HealthRequest = (url: string) => Promise<{ statusCode: number; data: unknown }>

export async function checkHealth(baseURL: string, request: HealthRequest): Promise<Health> {
  const response = await request(`${baseURL.replace(/\/+$/, '')}/healthz`)
  if (response.statusCode !== 200) {
    throw new Error(`服务返回 HTTP ${response.statusCode}`)
  }
  const data = response.data
  if (typeof data !== 'object' || data === null
      || !('status' in data) || data.status !== 'ok'
      || !('service' in data) || data.service !== 'mealmate-server') {
    throw new Error('服务响应格式不正确')
  }
  return { status: 'ok', service: 'mealmate-server' }
}
