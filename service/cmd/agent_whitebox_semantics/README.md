# 白模构件语义投影

`agent_whitebox_semantics` 把整层冻结白模的镜头重新投影到实际入镜的物理构件编号，供工作流二的语义控制单使用。它只做离线几何计算，不调用模型、生图服务、线上接口或支付。

## 输入与输出

标准输入是一份 JSON，包含整层 `.obj` 文件路径、比例尺、构件编号表与冻结镜头。构件索引来自整层联合复核报告，`index=0` 的虚拟边界不进入网格渲染，单独投影为 `boundaries`。程序拒绝符号链接、超大文件、无效的 OBJ 组编号和重复的物理构件编号。

标准输出按请求镜头原序返回每个镜头的：

- `visible`：实际入镜构件的编号、类型、像素数、占屏比例与归一化包围框，按编号稳定排序。另给出单独投影该构件时的 `isolated_pixels`、被其他构件遮挡的比例 `occluded_fraction` 和是否触及画幅边界的 `touches_frame`。
- `boundaries`：物理 `virtual` / `open_boundary` 边界线从地面到墙顶的投影范围。
- `background_fraction`：无构件覆盖的画面比例。

同输入重复运行必须得到完全相同的字节，以便批次摘要冻结后仍能校验。

传入 `-mask-dir DIR` 时，程序还会为每个镜头实际入镜的物理构件写出 `SHOT__COMPONENT.png` 精确像素掩膜，供生成后的裁切或遮挡局部证据复核使用。掩膜只包含白模实际可见像素，不是投影包围框。

## 验证

```sh
cd service
go test -mod=readonly ./cmd/agent_whitebox_semantics
go vet -mod=readonly ./cmd/agent_whitebox_semantics
```
