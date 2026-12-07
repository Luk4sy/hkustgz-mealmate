import { readFile, stat } from 'node:fs/promises'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const webRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const distDir = join(webRoot, 'dist')
const indexPath = join(distDir, 'index.html')
const failures = []

function fail(message) {
  failures.push(message)
}

async function nonEmptyFile(path) {
  try {
    const info = await stat(path)
    if (!info.isFile() || info.size === 0) return false
    return true
  } catch {
    return false
  }
}

let html
try {
  html = await readFile(indexPath, 'utf8')
} catch {
  fail('缺少 dist/index.html，请先运行 npm run build')
}

if (html) {
  if (!html.includes('id="root"')) fail('dist/index.html 缺少 #root 挂载节点')
  if (!html.includes('lang="zh-CN"')) fail('dist/index.html 缺少 lang="zh-CN"')

  const references = [...html.matchAll(/(?:src|href)="([^"]+)"/g)]
    .map((match) => match[1])
    .filter((value) => value.startsWith('/assets/'))
  const scripts = references.filter((value) => value.endsWith('.js'))
  const styles = references.filter((value) => value.endsWith('.css'))

  if (scripts.length === 0) fail('dist/index.html 没有引用打包后的 JavaScript')
  if (styles.length === 0) fail('dist/index.html 没有引用打包后的 CSS')

  for (const reference of references) {
    const path = join(distDir, reference.slice(1))
    if (!(await nonEmptyFile(path))) fail(`引用的静态资源不存在或为空：${reference}`)
  }
  console.log(`index.html 引用 ${scripts.length} 个 JS、${styles.length} 个 CSS，资源均存在且非空`)
}

for (const legacy of ['app.json', 'app.js', 'app.wxss', 'project.config.json', 'pages']) {
  try {
    await stat(join(distDir, legacy))
    fail(`dist 中仍存在 Taro 产物：${legacy}`)
  } catch {
    // Expected: the Vite build must not emit Taro mini-program files.
  }
}

if (failures.length > 0) {
  for (const message of failures) console.error(`构建检查失败：${message}`)
  process.exitCode = 1
} else {
  console.log('构建检查通过：dist 为 Vite Web 产物')
}
