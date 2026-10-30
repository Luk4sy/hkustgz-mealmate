import { useState } from 'react'
import { Button, Text, View } from '@tarojs/components'
import { getHealth } from '../../services/api'
import './index.css'

export default function Index() {
  const [loading, setLoading] = useState(false)
  const [status, setStatus] = useState('尚未检查连接')

  async function connect() {
    if (loading) return
    setLoading(true)
    try {
      await getHealth()
      setStatus('后端连接正常')
    } catch {
      setStatus('连接失败，请检查服务地址、网络及小程序域名配置')
    } finally {
      setLoading(false)
    }
  }

  return (
    <View className='page'>
      <Text className='title'>MealMate</Text>
      <Text className='description'>校园用餐推荐 · 开发预览</Text>
      <Text className='description'>资料、对话与菜品推荐功能正在开发中。</Text>
      <Button loading={loading} disabled={loading} onClick={connect}>检查后端连接</Button>
      <Text className='status'>{status}</Text>
    </View>
  )
}
