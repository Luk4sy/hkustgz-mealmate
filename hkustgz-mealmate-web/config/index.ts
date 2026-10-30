import { defineConfig } from '@tarojs/cli'

export default defineConfig({
  projectName: 'hkustgz-mealmate',
  date: '2026-10-30',
  designWidth: 750,
  deviceRatio: { 375: 2, 640: 1.17, 750: 1, 828: 0.905 },
  sourceRoot: 'src',
  outputRoot: 'dist',
  framework: 'react',
  compiler: 'vite',
  plugins: ['@tarojs/plugin-platform-weapp'],
  defineConstants: {
    __API_BASE_URL__: JSON.stringify(process.env.TARO_APP_API_BASE_URL || 'http://127.0.0.1:8080'),
  },
  mini: {},
})
