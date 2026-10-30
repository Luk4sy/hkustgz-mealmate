import Taro from '@tarojs/taro'
import { checkHealth } from './health'

export function getHealth() {
  return checkHealth(__API_BASE_URL__, (url) => Taro.request({
    url,
    method: 'GET',
    timeout: 5000,
  }))
}
