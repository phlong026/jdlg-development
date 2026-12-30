# 工作流二 · 整层空间白模与构件复核

[单间白模](WHITEBOX.md) 的同批回放入口。它按图纸页将原图量测、门窗、家具和原定相机装配成共享场景，在本地出图前诊断。所有镜头投射整层三角面，测量目标只绑定本房有记录的实例。未调用供应商，未改生产绘图、报价或计费。

## 使用

在 service 目录，先按单间白模说明建立并保留 REQUEST、LABELS、READERS、BASE 和上一轮输出 OLD。使用项目已有 Go 工具链及 Python 3.9 以上标准库。每次输出使用新目录。

```sh
set -eu
umask 077
RUN="$(mktemp -d)"
TOOL="$RUN/agent_room_review"
HOST=cmd/agent_room_review/floorbox.py
go build -mod=readonly -o "$TOOL" ./cmd/agent_room_review
python3 -B "$HOST" run "$REQUEST" "$LABELS" "$READERS" "$TOOL" "$BASE" "$OLD" "$RUN/floor"
```

可选独立读图。需要复核连通性或补公共走廊时，先运行以下准备命令。

```sh
python3 -B "$HOST" prepare "$REQUEST" "$LABELS" "$READERS" "$TOOL" "$BASE" "$RUN/readers"
```

每个角色单独查看其目录中 packet.json 和 PNG 原图，写入本目录的 answers.json。不得提前提供模型结果、旧答案或其他读图员结果。每份答卷带 role 和 packet_sha256，后者为本目录题包文件的 SHA-256 小写十六进制值。

- links 记录 links 数组。每项有 rooms（同页两个房间编号）、kind（door、window、virtual）、point（原页洞口中心或开放段上的点）、note（可见依据）。同两房之间的不连续虚拟段按一组关系验，多个独立门窗单列。uncertain 字符串数组记录隔柜、隔公共过道或其他不确定处。只用于结果对照。
- common 和 commoncheck 各自记录 pages 数组。每项有 page（文件名）、polygon（顺序列出公共走道地面正交轮廓像素点，不重复首点，未确定可为空数组）、note（依据和疑点）。不包含井道、踏步、露台和房间。仅建两份读图共同支持且没有被原地面或柜体占据的地面。不会补墙、认定入口通行或新增房间。当前支持每页一片公共地面。

```sh
# 仅增加对照证据，保持几何输入与单间相同
python3 -B "$HOST" run "$REQUEST" "$LABELS" "$READERS" "$TOOL" "$BASE" "$OLD" "$RUN/fixed" --extra "$RUN/readers"
# 另测公共地面，不覆盖同输入结果
python3 -B "$HOST" run "$REQUEST" "$LABELS" "$READERS" "$TOOL" "$BASE" "$OLD" "$RUN/common" --extra "$RUN/readers" --common
```

使用可信本地文件。旧报告和固定镜头文件先核对清单，再校验基准、原始读数、比例和机位。复测请保留原始题包、答卷与摘要。没有额外读图时省略 --extra 和 --common。所有原页、测量答卷和输出保存在私有目录。

## 模型和限制

- Go 命令 --floorbox 沿用 --whitebox 的 delivery、rooms，另可带 landings 数组。按图纸页首次出现顺序提交 id、page_sha256、survey、check。两组坐标均按原图左上原点，不能混用缩放尺寸。输入上限 1 MiB。每行输出一个 [FloorWhiteModel](../../agent/room_floorbox.go)。出现错误即弃用整批，宿主验证成功才发布目录。hold 或缺测不生成残缺楼层。
- 图纸页是场景边界。不同来源、楼层和相同比例的其他图纸不会共用构件。输入应每页一层且同页共用一个标尺。多人测量按房间编号排序。同页的房间标签只用于展示。多房间要求简单正交轮廓，超范围明确报错。单间斜边可保留原面，未计算斜边柜体外延。没有拼接楼层标高，未建模区域留空。
- 将房间轮廓和与其相交或距离不超过 3 厘米的柜体占地按扫描带分解，每片地面仅铺一次。cells 的 rooms 与 fitted 是本页 rooms 数组的零起始下标。owners 为分区归属，-1 表示争议。贴边柜体不得用来侵占邻室单独区域。交叠区仅在柜体占地或一侧柜体端部与虚拟线有明确对应时推定归属。争议面留在场景中，但不计入任何一间的分区得分。
- 未开口的轮廓段按读图内边挤出示意墙。open 遇到柜体前沿、隔断或柱会按投影范围分段，剩余标注为虚拟分区。unknown 保留缺证。柜体本身参与遮挡，柜前线和虚拟线不挤墙。不能证明原始读图已穷尽全部实墙。
- 共享门窗要求相向、同类、唯一、沿墙端差不超过 8 厘米。门两侧相距至多 30 厘米，窗允许至多 45 厘米的窗洞深度。两侧端点有偏差时取共同洞口并记录裁切，门窗证据相冲突则不建立通行关系。门槛和墙厚来自两面量测，单侧默认厚度 12 厘米。窗仅建立邻接关系。开口有实体遮挡时保留警告，passage 仅为采样判断的可能通行，不代表净宽或建筑规范验收。
- 构件 id 由图纸页和类型序号组成，同次装配的各房与相机共用一个编号。index 是渲染掩码索引，对应 OBJ 中的 kind_index 组。0 表示没有实体面。opposite 为另一侧测线。编号不承诺跨图纸修订不变。OBJ 以米为单位，Z 向上，Y 对原页取反。门头、窗下墙和门槛不计作门窗可见像素。

## 读报告

打开 index.html 可分层查看原图、墙线、柜体、虚拟及未知边界、构件编号和原机位对照。report.json 与 manifest.json 保存量测和输出摘要。

1. fixed_delta 保持 [原始规则](whitebox-v1.json) 和原始轮廓、目标点，仅调整场景与其实际构件和遮挡。保留计划视场角、站位和朝向。可见目标达到像素阈值不保证外形完整。局部与下俯试算不计入整间。
2. zone_iou 以去重且包含柜体的功能区与独立轮廓对比。zone_plan_ok 只调整分区。instance_plan_ok 还允许核对同类不同门窗。要求本房该类只有一个目标，双方有同一共享构件，独立洞口清单唯一证实计划点、类型与两端，原复测点另有不同的唯一同类开口。缺证据、受阻门洞和歧义无法借其他实例通过。instance_ok 还要求原定镜头达标且属于整间。均为附加诊断，不改原始记录。
3. topology 按房间对、类型和位置与独立读图核对。matches 中 other_segments 只代表同关系的其他分段，缺少独立取点。missed、extra 和 unknown 分开保留。边界原始记录有分歧时仍须查看原图。不能据此宣布效果图、全楼结构或工程交付已达标。

```sh
go test -mod=readonly ./agent/whitebox ./agent ./cmd/agent_room_review -run '^Test(Floor|Aperture|Mesh|RoomFloor|RoomWhitebox)'
(cd cmd/agent_room_review && python3 -B -m unittest)
```

停用时继续运行原 --whitebox。无新增数据库、依赖或线上配置。
