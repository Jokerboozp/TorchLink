import { defineConfig, loadEnv } from 'vite'
import { fileURLToPath, URL } from 'node:url'
import net from 'node:net'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'

// 本地调试时 API（尤其是 Go 调试构建）通常比 Vite 晚就绪：接口请求先等待 API 端口可连接，
// 避免启动阶段页面报错、终端刷出代理错误；等待超时后照常转发，由代理报告真实故障。
function apiStartupGate(apiTarget, timeoutMs = 90000) {
  const { hostname, port, protocol } = new URL(apiTarget)
  const address = { host: hostname, port: Number(port) || (protocol === 'https:' ? 443 : 80) }
  let state = 'unknown' // unknown：需要等待；ready：已连通；down：等待超时，直接转发
  let waiting = null
  const reachable = () =>
    new Promise(resolve => {
      const socket = net.connect(address)
      const done = ok => {
        socket.destroy()
        resolve(ok)
      }
      socket.setTimeout(1000, () => done(false))
      socket.once('connect', () => done(true))
      socket.once('error', () => done(false))
    })
  const waitReady = async logger => {
    const deadline = Date.now() + timeoutMs
    let announced = false
    while (!(await reachable())) {
      if (Date.now() >= deadline) {
        logger.warn(`API 在 ${timeoutMs / 1000} 秒内未就绪：${apiTarget}`, { timestamp: true })
        return 'down'
      }
      if (!announced) logger.info(`等待 API 就绪：${apiTarget}`, { timestamp: true })
      announced = true
      await new Promise(resolve => setTimeout(resolve, 500))
    }
    if (announced) logger.info('API 已就绪', { timestamp: true })
    return 'ready'
  }
  return {
    configure(proxy) {
      proxy.on('proxyRes', () => {
        state = 'ready'
      })
      proxy.on('error', () => {
        if (state === 'ready') state = 'unknown'
      }) // API 重启后重新等待
    },
    plugin: {
      name: 'torchlink-api-startup-gate',
      configureServer(server) {
        server.middlewares.use(async (req, res, next) => {
          if (state !== 'unknown' || !/^\/(api|health|mcp)(\/|\?|$)/.test(req.url || '')) return next()
          waiting ??= waitReady(server.config.logger)
            .then(result => {
              state = result
            })
            .finally(() => {
              waiting = null
            })
          await waiting
          next()
        })
      }
    }
  }
}

// 依赖按优先级从高到低分组：无样式原语 Reka UI、Vue 框架、图标库。
const vendorGroups = [
  ['reka', /[\\/]node_modules[\\/](reka-ui|@floating-ui)[\\/]/],
  ['vue', /[\\/]node_modules[\\/](vue|@vue|vue-router|pinia)[\\/]/],
  ['icons', /[\\/]node_modules[\\/]@lucide[\\/]/]
]
// mqtt 与 mpegts.js 仅在实时通道或视频播放按需加载，不并入首屏公共块。
const lazyVendor = /[\\/]node_modules[\\/](mqtt|mpegts\.js)[\\/]/

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), '')
  const apiTarget = env.VITE_API_PROXY_TARGET || 'http://localhost:8081'
  const apiGate = apiStartupGate(apiTarget)
  const apiProxy = { target: apiTarget, changeOrigin: true, ws: true, configure: apiGate.configure }
  return {
    plugins: [
      vue() /* 编译 Vue 页面。 */,
      tailwindcss() /* 保留业务页面已有的原子样式。 */,
      apiGate.plugin /* 本地开发时等待 API 启动完成再转发接口请求。 */
    ],
    resolve: {
      alias: {
        '@': fileURLToPath(new URL('./src', import.meta.url))
      }
    },
    server: {
      proxy: {
        '/api': apiProxy,
        '/health': apiProxy,
        '/mcp': apiProxy
      }
    },
    build: {
      outDir: 'dist',
      emptyOutDir: true,
      rollupOptions: {
        output: {
          entryFileNames: 'app.js',
          // 框架、组件库、图标与其他依赖分别成块：业务代码更新后浏览器仍可复用缓存，单块也不过大。
          // mqtt 只在需要时按需加载，不并入这些块。
          codeSplitting: {
            groups: vendorGroups
              .map(([name, test], index) => ({
                name,
                test: id => !lazyVendor.test(id) && test.test(id),
                priority: vendorGroups.length - index
              }))
              .concat({
                name: 'vendor',
                test: id => /[\\/]node_modules[\\/]/.test(id) && !lazyVendor.test(id),
                priority: 0
              })
          },
          chunkFileNames: 'assets/[name]-[hash].js',
          assetFileNames: 'assets/[name]-[hash][extname]'
        }
      }
    }
  }
})
