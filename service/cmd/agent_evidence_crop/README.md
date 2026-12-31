# 裁切与遮挡局部证据裁剪

`agent_evidence_crop` 为生成后的局部构件复核准备一对同取景区域 PNG：第一张是白模局部，第二张是效果图局部。程序按归一化投影框向外扩展 12% 的画幅作为上下文，在两张图上绘制目标包围框，并把最长边统一到 640 像素。

传入 `-mask full-frame-mask.png` 时，程序还会把白模实际可见像素掩膜按画幅映射到两张局部图：目标区域半透明洋红染色，边界用洋红实线标出。掩膜来自 `agent_whitebox_semantics -mask-dir`，只标记该物理构件的真实入镜像素，避免把包围框内的相邻构件也当成目标。

```sh
agent_evidence_crop \
  -white FOLDER/SHOT.png -image FOLDER/SHOT-result.png \
  -box 0,82.8,6.6,100 -mask FOLDER/masks/SHOT__COMPONENT.png \
  -white-out OUT/SHOT-COMPONENT-white.png \
  -image-out OUT/SHOT-COMPONENT-image.png
```

输出文件独占创建，不覆盖已有证据；输入与输出相同路径会被拒绝。程序只读取本地 PNG，不调用模型或网络。验证命令：

```sh
cd service
go test -mod=readonly ./cmd/agent_evidence_crop
go vet -mod=readonly ./cmd/agent_evidence_crop
```
