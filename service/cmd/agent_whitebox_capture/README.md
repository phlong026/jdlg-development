# 白模主动补拍机位

`agent_whitebox_capture` 执行一条已经由冻结证据生成的白模补拍请求。它只读取本地 `report.json`、对应楼层 OBJ 和请求 JSON，不访问网络，不调用 ImageGen，也不改写原相机或原效果图。

```sh
go build -mod=readonly -o /tmp/agent_whitebox_capture ./cmd/agent_whitebox_capture
/tmp/agent_whitebox_capture -request request.json -out NEW_DIRECTORY
```

程序校验报告和 OBJ 的 SHA-256，从物理构件编号恢复真实网格。为了补查被原机位裁切或遮挡的构件，它可以在只读场景副本中把本次目标及区分对象加入指定站位房间的观察集合，站立合法性仍按真实房间、墙体和家具约束计算。

机位先由 `whitebox.PlanPhoto` 给出种子，再在同一合法眼位、视场、俯仰和水平转角约束内，对目标中心和联合中心做局部细化。候选在 320×240 深度预览后取前六项，重新按 960×720 精确渲染与测量。最终接受条件包括目标占比、目标无遮挡比例、区分对象可辨、至少消除一项原始贴边、机位改变以及站姿和镜头约束；局部细化无法满足时仍输出最佳候选并给出原因，由上层复核返回 `needs_replan`。

输出目录必须不存在，包含：

- `whitebox.png`：补充白模。
- `evidence.png`：目标与区分对象的精确可见边界叠加。
- `masks/<component-id>.png`：逐构件精确可见掩膜。
- `capture.json`：请求摘要、最终机位、精确像素测量、候选、失败站位和 `effect_imagegen_calls=0`。

`finish_control capture` 会在调用前构建受哈希绑定的请求，在独立暂存目录执行该工具，校验所有输出哈希与 PNG 尺寸，应用局部证据复核后再原子移动到目标目录。
