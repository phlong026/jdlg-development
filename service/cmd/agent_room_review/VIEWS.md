# 工作流二镜头、共享构件和遮挡复核

用于已有[原图预检](PREFLIGHT.md)和[效果图复核](README.md)材料的本地补充检查。原命令仍可单独运行。新增步骤使用同一可信宿主、只读几何工具和 Codex 沙箱。所有结果均不授予计费、出图、改图或发布权限。业务端仍需显式注入单会话 `RoomPreflightGate`。宿主不得把模型提供的任意 JSON、指引或复核状态直接当作受信快照。

## 1. 冻结原图与镜头

从 service 目录执行。`DETAIL` 包含原始预检清单、PNG 页图、plan 和 shot 独立答卷。选定文档内必须包含全部目标房间。下面选 D1，仅有 JPG 的文档留在基础预检。若已做同墙复核，在两条命令中同时添加 `--orders "$ORDERS"`。题包绑定原始清单、页图、镜头、版本和初读及同墙答卷摘要。任一变动后须重新备题、核验和绑定。

```sh
set -eu
umask 077
OUT="$(mktemp -d)"
go build -mod=readonly -o "$OUT/spatial" ./cmd/agent_room_review
V=cmd/agent_room_review/room_views.py
python3 -B "$V" prepare-plan "$DETAIL" D1 "$OUT/spatial" "$OUT/scene"
# 只给原图读图任务 scene 目录，复核后写回 scene/answers.json
python3 -B "$V" plan "$DETAIL" D1 "$OUT/spatial" "$OUT/plan.json" "$OUT/scene"
```

原图任务按题包顺序独立记录每间房。每份答卷只在原目录写 `answers.json`，目录内仅允许题包、指定原图和答卷。证据文字为单行可打印文本，4 至 512 个字符。以下为格式示意，实际坐标须从原始图纸判读。

```json
{
  "role":"scene","packet_sha256":"本角色 packet.json 字节摘要",
  "rows":[{"id":"D1P1R1","camera":{
    "polygon":[[100,120],[520,120],[520,610],[100,610]],
    "origins":[[230,540],[350,560]],"fov":90,
    "targets":[{"kind":"cooktop","wall":"a","point":[270,160],"required":true}],
    "blockers":[[[140,240],[185,240]]]
  },"note":"灶台贴图上侧墙，左侧高柜遮挡线清楚。"}],
  "shared":[]
}
```

- 坐标为原始 PNG 页像素，左上原点，向右、向下为正，整数。严禁以归一化定位框替代真实墙体。使用 3 到 64 个顺序顶点的简单多边形，不重复首点。开放区可包含真正相通的可拍区域。至少一个实物目标或机位应落在房间定位框内。候选机位须在轮廓内部的空地，避开墙线与家具。
- `origins` 最多 16 点。朝向取已冻结清单，上右下左为 a、b、c、d。水平视场角 `fov` 为 1 到 179 的整数度。最多 32 个目标，种类和所在墙面必须与原图锚点对应，`required` 为必看。目标为代表点，物体局部可能入镜而中心点在视场外。洗烘同位须有同墙证据。目标不能与已确认的同墙顺序冲突。
- `blockers` 可省略，最多 32 条线段。只记录影响视线的屏障。材质和开合未明的隔断可保守按可能遮挡录入，在 note 说明。无法定位时维持待核，不编造坐标。当前仅处理水平视线，不恢复高度、透明度、透视相机内参或照明。
- 程序逐机位旋转点位，检查前后、视场、凹角和挡线。先选阻断原因最少的候选，再选可见点最多的候选，同分取输入顺序。即使返回候选，只有 `status=ready` 才生成约束。已有可信房间概要要求可见的目标也必须通过。结果含 `without_scene`、`rooms[].camera`、原始 `payload` 及证据。按[原图预检的服务端说明](PREFLIGHT.md)加载可信 payload 时，执行器重新计算，不信任预填的结论。
- 共享构件使用 `shared` 数组，按录入顺序分配 run1、run2 等标识。示意见下。要求同页、双向相邻、直线沿墙顺时针、两个锚点及通路都可验证。支持 cabinet、counter、window_band。端点沿两轴须落在对应定位范围附近，容差为该轴框跨度的 10%，仅防错位。每个构件只连两个房间。程序把同一条记录写入两间的预检输入，不从相同名称猜测共享关系。两端的柜列连续不能证明高度相同。

```json
[{"kind":"cabinet","wall":"a","from_room":"D1P1R1","to_room":"D1P1R2","from_kind":"cooktop","to_kind":"table","start":[150,140],"end":[780,140],"note":"上沿柜列跨过开放边界延至餐桌后，未标高度。"}]
```

## 2. 核对已有成图

`CASE` 和 `PACKETS` 是此前复核的完整材料与独立答卷。先冻结 `SCOPE` 文件。checks 为房号、已有检查题名称、证据类型的对应关系。必须覆盖所有声明的共享构件。links 的 run 为 plan.json 中相应构件除 note 外的完整结构，按 runs 顺序填写。端点选项要与两个视角的题卡完全相同，包含“延至”和“止于”描述。柜体题名含“柜”，台面含“台面”“台柜”或“操作台”，窗带含“窗”。仅有存在性选项的题目不能用作跨房间端点判断。无共享构件用空数组。

```json
{
  "checks":{"D1P1R1":{"入口墙段":"entrance","后柜范围":"span"},"D1P1R2":{"后柜范围":"span"}},
  "links":[{"run":{"id":"run1","kind":"cabinet","wall":"a","from_room":"D1P1R1","to_room":"D1P1R2","from_kind":"cooktop","to_kind":"table","width":1000,"height":800,"start":[150,140],"end":[780,140]},"key":"后柜范围","endpoints":["止于灶台右侧","延至餐桌后方"]}]
}
```

```sh
python3 -B "$V" prepare-sight "$CASE" "$PACKETS" "$SCOPE" "$OUT/sight"
# 两个独立任务各自完成 inspect/answers.json 和 verify/answers.json
python3 -B "$V" review "$CASE" "$PACKETS" "$SCOPE" "$OUT/review.json" "$OUT/sight" "$OUT/plan.json" "$OUT/spatial"
```

每人只查看自己的题包及效果图，逐题按顺序记录可直接看见的 cues 键名。没有把握时给空数组或只给看见的部分，不填判断结论。两个角色均须有相应证据。

```json
{"role":"inspect","packet_sha256":"本角色 packet.json 字节摘要","rows":[{"id":"D1P1R1","key":"入口墙段","seen":["frame","threshold"],"note":"只看到门套及门槛，墙角未入镜。"}]}
```

| 证据类型 | 判定要点 |
|---|---|
| entrance | 门框、近端墙角、门槛，区分门套与门洞所在墙 |
| depth | 两个落脚点及可比较的共同地面 |
| passage | 连续地面和目的空间连接处 |
| span | 两端及中间可辨范围。直接看见窗可以确认有窗，缺窗与延伸范围仍需全段 |
| identity | 设备本体和能辨认功能或数量的特征 |
| adjacency | 最近边界和直接邻接。已证实的落差或窗墙可以否定开放连接，不能凭树景推断紧邻空间 |
| divider | 地面或墙脚以及隔断交接处 |

输出保留 `without_views` 原判断及 `rooms[].checks` 可见证据判断。`shared` 关联多个视角，区分共同缩短、视角分歧、原图分歧和证据不足。`hold` 取原判断、新判断与共享风险中更保守的处置。conflict 维持拦截，review 待核，none 仅表示本轮没有结构预警。不得据此发起修图、扣费或覆盖历史回执。回退时保留已有证据与在途任务，后续本地批次可继续使用原命令及原始输入。
