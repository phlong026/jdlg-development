# 客户管理独立管理端

## 本地校验

使用 仓库根目录 .nvmrc 指定的 Node.js 24.24.0、npm 11.15.0 及仓库中的锁文件。在本目录执行以下命令可复现持续集成检查。

```sh
bash ../../../.github/scripts/standalone-frontend.sh
```

脚本使用 `npm ci --engine-strict --strict-peer-deps`，核对完整依赖树，分别审计全部及生产依赖。类型检查和回归全部通过后才执行生产构建。测试包含故意注入的类型错误，校验编译器仍会拦截无效输入。

在本目录执行 `npm run dev` 启动本地服务。生产构建 `npm run build` 仍会执行 `vue-tsc --noEmit`。可单独运行 `npm run type-check`、`npm run check:deps` 和 `node --test tests/*.test.mjs`。

新增 Element Plus 组件时请同时更新 `src/element.ts`，并验证中文语言包、子组件、生产分包和动态加载回归。
