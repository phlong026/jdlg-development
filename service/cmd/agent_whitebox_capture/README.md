# 白模主动补拍机位

`agent_whitebox_capture` 执行一条已经由冻结证据生成的白模补拍请求。它只读取本地 `report.json`、对应楼层 OBJ 和请求 JSON，不访问网络，不调用 ImageGen，也不改写原相机或原效果图。

```sh
go build -mod=readonly -o /tmp/agent_whitebox_capture ./cmd/agent_whitebox_capture
/tmp/agent_whitebox_capture -request request.json -out NEW_DIRECTORY
```

程序校验报告和 OBJ 的 SHA-256，从物理构件编号恢复真实网格。为了补查被原机位裁切或遮挡的构件，它可以在只读场景副本中把本次目标及区分对象加入指定站位房间的观察集合，站立合法性仍按真实房间、墙体和家具约束计算。

机位先由 `whitebox.PlanPhoto` 给出种子，再在同一合法眼位、视场、俯仰和水平转角约束内，对目标中心和联合中心做局部细化。候选在 320×240 深度预览后取前六项，重新按 960×720 精确渲染与测量。最终接受条件包括目标占比、目标无遮挡比例、区分对象可辨、至少消除一项原始贴边、机位改变以及站姿和镜头约束；局部细化无法满足时仍输出最佳候选并给出原因，由上层复核返回 `needs_replan`。

## 补拍的目标部位

请求 `target` 可以增加 `required_surface`，未提供时沿用原先的面积、遮挡和构图条件。区分对象不接受这个参数。

| 字段值 | 在原有条件上增加的要求 |
|---|---|
| `front` | 至少两个像素落在柜体等目标的最外层正面 |
| `opening` | 两侧立框，或一侧立框与上框、窗台中的一项同时可见，各至少两个像素 |

这两种要求都排除发生近裁剪的目标。精确候选的 `target.surface` 保留 `parts`、`near_clipped` 和 `in_frame`，定义见[构件语义投影](../agent_whitebox_semantics/README.md#可见面证据)。识别使用完整目标网格和整层真实遮挡。开口任务会额外检查水平、上仰和下俯角度，合格候选中优先保留两侧立框及横框均有证据的视角。同分时优先选择入画比例较高的视角。

如果当前站位缺少必需部位，会继续检查请求允许的下一间房。未找到合格候选时，保留 `accepted=false` 和失败原因。缺少指定面或发生近裁剪时列出 `required_surface_missing`。补拍结果只能反映该视点的白模证据，无法代替原镜头成图复核。两个像素是几何存在性筛查的下限，不能替代构造细节清晰度判断。

## 输出

输出目录必须不存在，包含以下内容。

- `whitebox.png`：补充白模。
- `evidence.png`：目标与区分对象的精确可见边界叠加。
- `masks/<component-id>.png`：逐构件精确可见掩膜。
- `capture.json`：请求摘要、最终机位、精确像素测量、候选、失败站位和 `effect_imagegen_calls=0`。

`finish_control capture` 会在调用前构建受哈希绑定的请求，在独立暂存目录执行该工具，校验所有输出哈希与 PNG 尺寸，应用局部证据复核后再原子移动到目标目录。
