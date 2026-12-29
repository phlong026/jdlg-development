# 客户管理移动端

## 编辑器与类型支持

[VSCode](https://code.visualstudio.com/) + [Volar](https://marketplace.visualstudio.com/items?itemName=Vue.volar) (and disable Vetur).

## Type Support for `.vue` Imports in TS

TypeScript cannot handle type information for `.vue` imports by default, so we replace the `tsc` CLI with `vue-tsc` for type checking. In editors, we need [Volar](https://marketplace.visualstudio.com/items?itemName=Vue.volar) to make the TypeScript language service aware of `.vue` types.

## Customize configuration

See [Vite Configuration Reference](https://vite.dev/config/).

## 本地校验

使用 仓库根目录 .nvmrc 指定的 Node.js 24.24.0、npm 11.15.0 及仓库中的锁文件。在本目录执行以下命令可复现持续集成检查。

```sh
bash ../../../.github/scripts/standalone-frontend.sh
```

脚本使用 `npm ci --engine-strict --strict-peer-deps`，核对完整依赖树，分别审计全部及生产依赖。类型检查和回归全部通过后才执行生产构建。测试包含故意注入的类型错误，校验编译器仍会拦截无效输入。

使用 `npm run dev` 启动开发服务器，使用 `npm run build` 执行强制类型检查和生产构建。单独执行 `npm test` 可验证接口、上传、路由、分页、图标和实际构建产物。执行 `npm run lint` 会自动修复文件，CI 通过 `node node_modules/eslint/bin/eslint.js . --max-warnings=0` 只读检查。

应用和构建配置都参与类型检查。应用包含旧版 JavaScript 文件。站点配置文件已改名为 `sys.config.ts`，保留原有站点和自定义站点逻辑。客户投诉接口改用 `src/views/customerComplaint/api.ts`。生成的 SVG 精灵保留原虚拟模块，优化器 SVGO 仅用于开发构建。

上传走服务端 `/file/openUpload`。授权地址与文件地址优先读取服务端成功响应中的 `data`，兼容旧系统的 `msg`。历史托管站点如需单独获取加密存储配置，须向 `getCosConfig` 提供匹配的解密函数。缺少组件会在请求之前报错。当前工程未提供该托管接口和密钥，常规上传不依赖它。

旧素材详情组件不增加公开路由。复用 `/material/findAll` 的登录校验与精确编号过滤，返回空结果、多个结果或编号不符一律拒绝展示。微信读者身份会与当前会话重新核对。处理投诉需提交原单编号和处理内容，已有举证与原单字段由服务端维护。
