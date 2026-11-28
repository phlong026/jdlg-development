# 本地验证记录

日期：2026-11-28。后端基线 `6a38692a`，小程序基线 `108f4717`，分开保留既有前后端分支。

| 检查 | 结果 |
| --- | --- |
| 小程序完整测试（显式配置微信wcc及既有TypeScript运行时） | 2670通过，0失败，0跳过 |
| TypeScript | 0 errors |
| tracking / route 全部测试 | 通过（CGO_ENABLED=0） |
| 全service测试（CGO_ENABLED=0，-vet=off） | 通过 |
| 修改包 go vet | 通过 |
| 全service go build | 通过 |
| 微信原生WXML编译及渲染断言 | 通过，包含双悬浮入口与共享分类弹层 |
| JS语法、JSON结构、gofmt、git diff --check | 通过 |
| npm生产依赖漏洞审计 | 0项 |
| 新增代码凭据特征扫描 | 无命中 |
| 前后端独立复核 | 修复发现的问题后均 APPROVE |

首次执行时环境缺少REPORT_TEST_NODE_MODULES、部分测试未显式指定WXML_COMPILER；已指向本机既有运行时及微信编译器，最终完整测试无跳过。未安装新依赖。

环境限制：本机默认CGO route测试会在既有go-m1cpu初始化崩溃，使用CGO_ENABLED=0验证；全service默认vet仍有原有report/report_test.go的Fatalf格式问题，已对修改包单独执行go vet，全service测试使用-vet=off。govulncheck未安装，Go依赖漏洞扫描未执行。

未验证：真机视觉与触摸、生产接口联调、小程序上传、部署和真实用户验收。未发起收费模型调用。

代码回退：两份完整变更均已通过 git apply --check --reverse 的反向补丁检查。线上回退依README中的双端配套与草稿引用说明执行。
