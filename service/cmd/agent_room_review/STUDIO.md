# 工作流二 · 构造识读、白模纠错与室内机位

在本地将两份独立构造读数、原图线条和冻结的[整层白模](FLOORBOX.md)交叉检查。原始单间模型、整层模型和计划相机保留作对照。本入口只输出工程诊断文件，不发起供应商调用或改写正式交付记录。

## 复跑

在 service 目录执行，沿用整层回放的 REQUEST、LABELS、READERS、BASE 和 OLD。FLOOR 指向原整层输出。需要先准备两个只读识图任务的独立目录，分别填写答案，再冻结后运行。若整层对照使用公共走道，整层复跑和本轮 run 均需传相同的 `--extra "$EXTRA" --common`。仅用了关系复核时，均传同一 `--extra "$EXTRA"`。

```sh
set -eu
umask 077
RUN="$(mktemp -d)"
TOOL="$RUN/agent_room_review"
HOST=cmd/agent_room_review/studio.py
go build -mod=readonly -o "$TOOL" ./cmd/agent_room_review
python3 -B "$HOST" prepare "$READERS" "$BASE" "$RUN/readers"
# 两份答案到位后执行
python3 -B "$HOST" freeze "$READERS" "$BASE" "$RUN/readers" "$RUN/observations.json"
python3 -B "$HOST" run "$REQUEST" "$LABELS" "$READERS" "$TOOL" "$BASE" "$OLD" \
  "$FLOOR" "$RUN/readers" "$RUN/observations.json" "$RUN/studio"
```

每个角色只读取自身 packet.json 和随附原页。不提供旧得分、方案轮廓、另一份回答和复测坐标。各写一份 answers.json，包含 role、packet_sha256 与 rows。每行保留 id、note 及下列四个数组。位置按原 PNG 左上角起算，整数像素。未分派、无证据或未发现的项提交空数组。答案摘要用来发现冻结后变动，无法证明两个观察者互相独立。

| 字段 | 单项形式 | 依据 |
|---|---|---|
| envelope | [类型,x1,y1,x2,y2,证据] | 水平或竖直。类型为 window、corner_glass、guard、curtain_wall、unknown。证据为 frame、label、curtain、parallel、unclear。窗帘与平行线只能作为线索 |
| internal | [类型,x1,y1,x2,y2,证据] | 房内隔断的 door 或 gap，证据为 frame 或 unclear。不得把房间外门再算一次 |
| table | [类型,x1,y1,x2,y2] | 按整件包络左上、右下填写 round、composite 或 plain，计入连体水槽台 |
| zone | [[x1,y1],[x2,y2],…] | 单个简单多边形，不重复首点。记录柜后、柜前、走道和分区依据 |

## 验算规则

1. 由 trace 安排识读，原文件和补充记录逐项核对摘要。`--profiles` 读取一行 JSON 头（sha、scale、spans），随后是完整 PNG。沿线段法向两侧各取 0.28 m，查找连续的中性灰线。仅两份有明确框线或标注的同类读数、端点相符且附近存在至少两条轨迹时，才提出窗位或窗体修正。转角还需两份可衔接的返回边。栏杆或幕墙与原窗冲突会阻断语义检查。斜线和不明确的围护不自动改材质。
2. `--studio` 接受原 `--floorbox` 批次加可选 changes，逐项包含 room、action、from、to。低层命令仅做几何试算，完整证据检查由 studio.py 负责。在原图中核对固定设施末端与两份分区，限制开放边移动 1 m、窗进深移动 0.35 m。内门要有两侧隔断，门洞水平投影须在室内且无遮挡。每一步整层重建，拒绝侵占家具、增加冲突、丢失连接或新增装配警告。保留原地面中被虚拟分区释放且未重新分配的部分，单独标记 retained，不分给邻室或机位。每个决定保留原因。该检查不验证门扇旋转净空。
3. 按同房同构件一对一锁定主体，保留原掩膜、相机和目标。支持复合桌时使用原桌体几何中心，并保留原点误差。不能用复测点选择新点位，不能拿另一件同类物体补分。先重建上轮结果并核对归档，未改动的控制镜头还须逐张核对 PNG。修正与相机搜索均不使用独立复测的开口、位置或成绩。
4. 站位由地面分区与实体净距约束。每个水平候选尝试不同机高、朝向、俯仰和水平视场角。按投影外框筛选后用 160×120 深度缓冲初查，失败时改高度、俯仰、焦距及进退距离，接近达标时进一步平移机位。所有选定结果用 960×720 和逐件独立投影复查。不得牺牲已入镜主体。有限搜索未通过不能证明全空间无解。没有可用替代时允许保留原机位并明确失败。
5. 摄影条件固定为机高 1.10 至 1.65 m、水平视场角 56° 至 96°、俯仰不超过 20°、相对原朝向偏转不超过 60°、站位采样留距 0.12 m、背景空白最多 30%。每个计划主体至少占画面 0.15%，投影包围框入画至少 88%，可见像素与独立轮廓之比至少 60%，至少一个主体占画面 2%。这些是本地预检参数，无法代替摄影师审片。

## 结果解释

打开 index.html 对照原图、上轮透视和选定透视。report.json 中 previous 为上轮记录，instance_ok 为纠错后沿用上轮原始锚点与原机位的结果，repaired_ok 加入复合件核对，selected_visible_ok 对选定机位使用原入镜阈值，planned_ok 再要求可站立，composed_ok 进一步要求构图全部满足。prev_standing_ok 和 prev_composed_ok 是对原模型原机位使用新规则的结果。camera_only 为仅换机位的对照。按房间汇总时联合镜头须全部满足，局部镜头不计整间。

所有指标仅针对已量测的白模和当前计划主体。旧阈值为单件至少占画面 0.05%。构图通过时仍要单列 unresolved_edges、未观测区域和接近阈值的目标。没有立面、层高、材质或现场标高时不能宣称已复原。完整回放依赖两份构造读数，不能把人工或视觉模型的输入计作纯程序自动识图。停用时可直接运行原 floorbox.py。
