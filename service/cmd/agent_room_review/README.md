# 工作流二已有成图复核

需要冻结建筑构件语义控制单、保持多镜头装修一致并在成图后自动审计和最多一次纠错时，参见[构件语义控制与自动纠错](FINISH_CONTROL.md)。

主审计遇到被裁切或被遮挡的门窗、家具和固定物时，`finish_control resolve` 会用白模精确像素掩膜与同区域效果图做独立局部核实，逐构件回算数量并保留未知。局部证据仍不足时，程序会根据冻结镜头、相邻同材质构件和缺失的构造边界生成主动补拍请求及可选局部重绘方案；`finish_control capture` 可调用白模机位规划器生成补充白模、精确掩膜和独立局部证据复核。补充白模不修改原效果图，执行前及补充后原效果图仍保留未知；用户另行授权后，`finish_control local-correct` 可用补充白模做一次受控修正，并通过像素级合成保证批准区域外保持原样。详见[构件语义控制与自动纠错](FINISH_CONTROL.md)。

需要用已核定的白模生成装修图、检查轮廓和复核新旧图时，参见[白模驱动效果图与自动对照](WHITEBOX_DRAW.md)。

需要对照相邻空间借位、连续隔断和多镜覆盖时，参见[构造复读、跨空间机位与联合摄影](JOINT.md)。

需要对独立构造读数、整层纠错、原机位和重新选定的机位做离线对照时，参见[构造识读与室内机位](STUDIO.md)。

需要在出图前固定基准、生成原图三维白模和相机透视、核对目标是否入镜时，参见[白模与透视基准](WHITEBOX.md)。

需要逐镜列出交付清单、补齐构造依据或追踪绘后复核时，参见[分镜交付与成图复核](DELIVERY.md)。

需要按可见证据核对透视图、区分构图与结构并联合检查多镜头和邻室时，参见[通用视觉分级与离线重算](VISUAL.md)。

需要按候选机位计算视场或联查跨房间构件时，参见[镜头、共享构件和遮挡复核](VIEWS.md)。

原图预检出现冲突时，可用[自动重规划与复验](REPLAN.md)补查墙段、通道和设施，再搜索可行镜头。

需要核对隔断、设备支承，或为首绘绑定控图标记时，参见[联合镜头与结构控制](STRUCTURE.md)。

只有原图或需要提前检查镜头方案时，请走[出图前空间预检](PREFLIGHT.md)。

这是面向本地复核人员的第二阶段入口。用 [Codex 项目内的复核流程](../../../.agents/skills/jdlg-room-review/SKILL.md)安排独立视觉角色，Python 负责拆页、材料绑定和读取结构化答卷。Go 在甲第独立的 `ToolRegistry` 中只注册 `review_room_geometry`，每次调用限定一个已冻结房间。当前命令不接线上任务、支付、修图或发布流程，也不覆盖第一阶段的 `room_check`。

## 准备

需要 macOS、本机 Codex CLI 与支持图片的 Codex 会话、Go、Python 3.9+ 和 Poppler 的 `pdftoppm`。实测 CLI 为 0.180.0-alpha.5.1。可直接复用已保存的答卷，纯计算复跑无需再次读图。没有联网模型回退。工作资料放在代码库之外。

- `CASE/input.pdf` 和 `CASE/receipt.json` 为原文件和工作流二的完整交付回执。使用 `pages` 指定的原始 PDF 页。当前支持单份 D1 文档、D1P页码R房间序号、从左上角计的 0 至 1 归一化位置框。回执应来自可信的交付流程。摘要用于追踪材料错配，不证明来源真实性。
- `IMAGES` 放回执对应的室内 PNG，文件名为房间编号加 `.png`。准备阶段核对原 PDF 和各图的 SHA-256。平面缩略页、角色题包及答卷分别绑定摘要。
- `CASE/questions.json` 为测试项目的既有问卷。按房间编号分组，每题提供稳定的检查项名称、类别、视角坐标和双侧选项。类别为 `structure` 或 `furniture`。图上、图右、图下、图左由程序根据 `facing` 上、右、下、左换成镜头左右。非方向题设为空字符串，X 保留给证据不足。示例为一个房间的一题。

```json
{"D1P1R1":[{"key":"台盆所在侧","kind":"structure","facing":"下","plan":"台盆在图纸的哪一侧？","plan_choices":["图上","图右","图下","图左"],"render":"台盆贴哪一侧墙？","render_choices":["左","右","中间"]}]}
```

选题和朝向由本轮已有资料给出。两个题包的等义选项用相同值。实际窗口、室内外和阳台题的额外分发条件见 [boundaries.py](boundaries.py)。新增户型要事先核准这些类别、朝向和定位框，无法判断时留待复核。没有自动从任意图纸抽取拓扑或恢复三维尺寸。

## 运行

在仓库的 `service` 目录中执行。将 CASE 和 IMAGES 设为上述本地绝对路径。OUT 应是全新的工作目录。请保留本次对应的提交、题库、原始答卷和结果。

```sh
set -eu
umask 077
OUT="$(mktemp -d)"
go build -mod=readonly -o "$OUT/geometry" ./cmd/agent_room_review
python3 -B cmd/agent_room_review/harness.py prepare "$CASE" "$IMAGES" "$OUT/packets"
```

让 Codex 按项目复核流程分别读取非空题包。四个基础角色为 plan、survey、render、review，两个边界角色为 wall、edge。每份答卷按题包房间和问题原序，写到同一目录的 `角色名.answers.json`。取题包原始文件 SHA-256，choice 使用该题的选项字母或 X，evidence 记录具体可见依据或不能确认的原因。不得读取参考结论再回填。

```json
{"role":"plan","packet_sha256":"题包原始字节的完整摘要","rooms":[{"id":"D1P1R1","answers":[{"choice":"B","evidence":"台盆符号紧靠图右侧墙。"}]}]}
```

```sh
python3 -B cmd/agent_room_review/harness.py review "$CASE" "$OUT/packets" "$OUT/geometry" "$OUT/result.json" --compare
```

命令只执行本地可信构建的工具。几何进程在 `codex sandbox` 中按禁止网络、最小读取、工作区只读的配置运行，标准输入仅含选项值和定位资料。要求几何进程正常退出并完整返回每间房的全部检查项。读图角色使用独立会话和限定材料的任务说明，共用本机资料目录。此实现不提供线上多租户隔离。

## 判读和复测

- `rooms` 包含各角色原始证据和结论。只在双侧证据够用时判断。专项可以从实体边界发现粗分类无法表达的冲突，独立保留理由。窗端被遮挡、同一事实互相矛盾时降为待核。整间按结构冲突、待核、软装差异、所查项吻合排序。逐题结果同时保留，严禁从房间分类推断所有题都已确认。
- `without_boundaries` 为同一个工具、同一批四份观察去掉边界专项后的对照，仅在请求 `--compare` 时写出。与历史房间分类一致不代表新项目准确率。定位框重叠达到较小框面积的 90% 时提示复查，同朝向两侧的反向锚点才提示镜像风险。均不触发自动修图。
- 题包、页图或答案错误时停止，另开新输出目录，保留旧证据。不再调用本地流程即可停用，无生产迁移。回归命令如下。

```sh
go test ./agent ./cmd/agent_room_review
go test -race ./agent ./cmd/agent_room_review -run '^Test(RoomGeometry|InputIsAllOrNothing)'
(cd cmd/agent_room_review && python3 -B -m unittest -v test_harness)
```
