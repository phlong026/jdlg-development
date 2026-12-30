# 工作流二 · 构造复读、跨空间机位与联合摄影

在本机复用[原图测量](WHITEBOX.md)、[整层构件](FLOORBOX.md)和[已冻结的构造复核](STUDIO.md)。输出工程白模、机位和对照资料。工具无装修绘制、供应商调用、扣费和生产写入入口。

## 复跑

在 service 目录执行。REQUEST、LABELS、READERS、BASE、FLOOR 沿用上一轮，STUDIO 指上轮 studio.py 成功输出的目录。PDF 为同一源文件。每批输入用新目录，保留上轮文件。先按 STUDIO.md 复核基准。上轮使用拓扑和公共地面时，run 末尾须追加同一份 `--extra "$EXTRA" --common`。仅用拓扑时追加 `--extra "$EXTRA"`。

```sh
set -eu
umask 077
RUN="$(mktemp -d)"
TOOL="$RUN/agent_room_review"
HOST=cmd/agent_room_review/joint.py
go build -mod=readonly -o "$TOOL" ./cmd/agent_room_review
python3 -B "$HOST" prepare "$STUDIO" "$READERS" "$PDF" "$RUN/readers"
# 两个角色分别提交 answers.json 后运行
python3 -B "$HOST" freeze "$STUDIO" "$READERS" "$PDF" "$RUN/readers" "$RUN/context.json"
python3 -B "$HOST" run "$REQUEST" "$LABELS" "$READERS" "$TOOL" "$BASE" \
  "$FLOOR" "$STUDIO" "$RUN/readers" "$RUN/context.json" "$RUN/result"
```

prepare 由未定围护、偏置柜体、内部隔断和开放边外的保留地面分派任务，不按房间编号、名称或得分筛选。核对原 PDF 页与测量页的像素摘要，按原比例尺扩大约 1.2 m，再从 PDF 按三倍分辨率取局部。沿用原测量批次的文档和页码约定。只支持可按同一渲染参数复现的 PDF。

## 独立观察

outline 看边线和连续关系，section 看构件类型、开启和收口证据。各自只看自己的 packet.json、原页和局部图。不得提供模型答案、分数、其他人的判断或预期坐标。每人提交 role、packet_sha256、rows，空题包也返回空 rows。每行含 id、note 和下列四个数组，未分派或无证据的项留空。填写原页左上角坐标系下的整数像素，局部图读数除以 factor 后再加 origin。线段与多边形限定正交。

| 字段 | 数据 | 判断 |
|---|---|---|
| envelope | 每条为 [类型,x1,y1,x2,y2,依据] | 类型取 window、corner_window、guard、parapet、screen、unknown。依据取 sash、curtain_return、rail_post、label、parallel、unclear |
| divider | 每条为 [类型,x1,y1,x2,y2] | 取 solid、screen、cabinet、continuous、unknown。材质和开启不明的连续隔断只填 continuous |
| zone | 多边形顶点 [x,y] 序列 | 自行判断柜背、面向、柱与凹位。比较两份分区，保留原独立测量基准 |
| apron | 多边形顶点 [x,y] 序列 | 只填确认可落脚的开放通道。候选站位只能落在两份读数与已建保留地面的交集内 |

freeze 重建题包并冻结原结果、资源清单、题包与答卷摘要。摘要可检测冻结后的修改，无法证明读图者独立。run 校验图纸、测量、机位、标签、上一轮整层和构造报告、补充资料与旧机位图片。两次读图必须同意构件、端点和强证据，且有对应线轨，才候选补窗。转角窗还需相交两边都成立。窗帘和平行线只能提示疑点。明确的非窗构造会阻止沿用旧窗提案。连续隔断须核对模型中心线，矛盾未解决时本房及使用该来源的镜头不计综合通过。

## 机位与验算

- 命令 `--joint` 在 `--studio` 的输入上可为房间增加 apron 的 first、second 两份多边形。低层入口仅作几何试算，须用 joint.py 完成证据检查。原本房方案保留作对照。
- 只借用同层连通的门洞、开放界面、已核对的公共或保留地面。校验开口两面和无遮挡的 0.60 m 宽通道，从开口按 0.20 m 网格搜索，最多 4096 节点。路径检查地面与障碍，正交站位要求四周 0.12 m 支撑。主体中心视线穿过同一开口，实际遮挡再用整层深度图验算。通道余量是取景参数，未校验门扇旋转或施工规范。
- 先保留可用的本房镜头，其次试跨空间单镜，再对 2 至 5 个主体枚举子集。每组至多 40 次子集或机位域搜索、32 个开口，选择最多 3 镜组成覆盖。优先少镜头、少借位，再比较最弱镜头分数。不同分镜需水平或高度相差至少 0.18 m，或方向相差至少 12°。有限搜索会漏解。
- 每一镜按 STUDIO.md 的原构图门槛进行 960×720 像素复算。每组须覆盖该原任务全部构件编号。多镜间须通过占屏至少 0.5% 的同房构件形成连通关系，允许间接相连。仅局部任务可加补镜，继续单列。
- index.html 可切换图层、定位房间、打开逐项测量。report.json 的 previous.composed_ok 为上轮，composed_ok 为本轮限本房，joint_ok 为整间综合，joint[].pass 为原镜头任务组达标。context_evidence 保留新读数和冲突，unresolved_edges 仍须另报。每组只计一次，同一主体不因多镜重复加分。没有合格新镜头时展示本房失败透视。整间判定只覆盖原计划和已建模型，不能据此确认层高、材质、所有围护或最终效果图。
- 停用时直接使用 studio.py 和上轮输出。回归可在 service 运行 `go test -mod=readonly ./agent/... ./cmd/agent_room_review` 及 `(cd cmd/agent_room_review && python3 -B -m unittest)`。
