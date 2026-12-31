# 工作流二的分镜交付、追问和成图复核

[联合镜头与结构控制](STRUCTURE.md)给出一间房的几何方案。下列流程按房间选范围、按镜头报价、按成图版本复核。离线命令不会发起绘图、计费或发布。

## 离线核对交付计划

在 service 目录使用当前版本构建。将已冻结的 strict.json 的 payload 数组原样放入请求，其他字段取自同一次可信的会话快照。下面的身份仅为本地演示，实际会话不能照搬。

```sh
set -eu
umask 077
STRICT="/path/to/strict.json"  # 替换为已冻结结果的路径
OUT="$(mktemp -d)"
go build -mod=readonly -o "$OUT/spatial" ./cmd/agent_room_review
python3 -B - "$STRICT" > "$OUT/42-8.json" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as f:
    batch = json.load(f)
json.dump(dict(user_id=42, conversation_id=8, design_version=102,
               sources=["att_" + "a"*32], payload=batch["payload"]),
          sys.stdout, ensure_ascii=False, separators=(",", ":"))
PY
"$OUT/spatial" --delivery < "$OUT/42-8.json" > "$OUT/plan.json"
```

输入为不超过 1 MiB 的一个 UTF-8 JSON 对象。附件 ID 按原顺序填写。无补证时省略 evidence。重复键、额外字段、缺少结构控制或失效的补证会使整批失败。程序重算每间房，输出按房间编号排序的数组。

| room.control.mode | targets 与业务处理 |
|---|---|
| single | 原房间编号，保留结构后按一镜报价 |
| joint | 房间编号加 V1、V2，必要时加 V3。按原序分别报价，整间单图预检仍保留原判断 |
| detail 或 hold | targets 为空，返回 question，暂缓这间房，其他房间可继续 |

## 补充资料

缺项随报价和房间进度发给用户。question 含 id、plan_id、page_sha256、plan_revision、token、kind、fields 和具体问题。token 关联当前会话、方案、原图、房间和此前补证。每次补证后重新读取当前问题，其他楼层的 token 不能混用。

受信宿主需检查补充文件的归属、原件和摘要，安排 detail、survey2 两个独立角色查看同一份新资料，分别保留原始答卷。将下列记录依次追加到输入 evidence 数组。示意中的尖括号需替换为真实值，所有 SHA-256 使用 64 位小写十六进制。

```json
{
  "id": "<本间 id>",
  "token": "<当前问题 token>",
  "document_sha256": "<补充原件摘要>",
  "detail": {
    "role": "detail", "token": "<同一个 token>",
    "document_sha256": "<同一补充原件摘要>",
    "observation_sha256": "<detail 原始答卷摘要>",
    "enclosure": "railing", "support": "floor"
  },
  "survey2": {
    "role": "survey2", "token": "<同一个 token>",
    "document_sha256": "<同一补充原件摘要>",
    "observation_sha256": "<survey2 原始答卷摘要>",
    "enclosure": "railing", "support": "floor"
  }
}
```

- 仅允许 detail 计划补充仍缺的 enclosure_type 和 installation_support。两方各填相同的字段集合，部分补证时双方都省略未核实字段。enclosure 取 railing、glazing 或 solid，support 取 floor 或 wall。无法辨认时保留问题。
- 两份答卷摘要需各自独立，禁止复用。分歧保留为待核或冲突，不能覆盖原图已有事实。当前护栏方案要求两方确认护栏与独立落地支承，台面、设备、顺序和其他几何约束仍需全部通过。改变围护、改图、冲突或其他构造问题需从原图重新预检。
- 使用原始 payload 和有序补证重放。进程内可调用 RoomPreflightGate.Clarifications、WithEvidence 和 Evidence。摘要只关联记录，宿主仍须核实材料和读图来源。聊天文字和普通附件不会直接解锁。

## 接入运行时

服务启动时在 [Agent 执行器](../../route/index.go) 开启 `RequireRoomWorkflow`。新建的 `design_document` 与 `room_render` 共用同一个空间入口。既有任务沿用创建时的标记，纯彩平不要求房间白模。已绑定镜头始终需要原快照。新任务缺少可核实的三维资料时暂停房间派发，列出补证项。不能通过省略目录绕过核对。

### 离线准备可信资料

新任务优先按[原始图纸与测绘补证](SURVEY_EVIDENCE.md)核实原件、选页和双读记录。已有联合摄影事实时可直接重建整层几何并编译绑定原始 PDF 的 v2 包。只有原始图纸时，先收集平面线索并提交两份独立测量。未经核验的线索不能用作报价依据。

以下为已有 v1 场景归档的复算路径。受信宿主先核实用户和资料归属，冻结原图及逐房读数、联合摄影归档和同版整层场景。上一节的交付请求用于提取原始构造事实，不携带过去的补证授权。新会话须在当前版本核对补充原件。宿主从独立归档记录取得 `SCENE_SHA`，不要从未验证的上传重新计算后直接信任。下列命令在 `service` 目录执行，环境变量 `DELIVERY`、`JOINT_DIR`、`SCENE_DIR` 和 `SCENE_SHA` 分别对应冻结请求的绝对路径、联合摄影目录、三维场景目录和 `scene.json` 已登记的 SHA-256。

供新任务使用时，先从受信宿主取得当前会话 `read_document` 保存的原页字节，以 `D1P1.png` 等页码命名，绝对目录记作 `WORKER_PAGES`。校验用户、附件、会话归属后，从这些原页开始[预检](PREFLIGHT.md)。重新拆 PDF、改分辨率或转码都可能改变摘要。编译器在几何复算前和输出前均核查页图。页图变化时，若能从同一份原始 PDF 精确复现测绘页和工作页，可走 v2 路径重新投影并复核。其余情况须以新页重新采集构造证据，不要改摘要或迁移旧确认。旧档案可以省略这个可选参数做独立复算，但这不能证明能挂到当前任务上。

```sh
set -eu
umask 077
WORK="$(mktemp -d)"
go build -mod=readonly -o "$WORK/review" ./cmd/agent_room_review
go build -mod=readonly -o "$WORK/sight" ./cmd/agent_visibility_check
cd cmd/agent_room_review
python3 -B -m room_workflow "$DELIVERY" "$JOINT_DIR" "$SCENE_DIR" "$WORK/checked" \
  --scene-sha "$SCENE_SHA" --worker-pages "$WORKER_PAGES" --geometry-tool "$WORK/sight" --review-tool "$WORK/review"
```

1. [统一命令](room_workflow.py) 复算原始分镜和冻结策略，交叉核对两次独立读数、楼层网格、页摘要和每个主体实例。[几何复验](scene_recheck.py) 只做可见性计算。检查站位可达性、取景范围和遮挡，必要时搜索独立机位或联合分镜。未知围护不会自动变成开口，无法绑定的主体也不能放行。
2. 输出 `preflight.json` 记录每间房的几何证据、受阻位置和追问，`plans.json` 记录可报价的镜头和待核项。`packets/rooms-<用户编号>-<页面映射摘要>.json` 为可读取的原始事实与机位快照，不包含历史授权或验收凭证。脚本拒绝覆盖已有输出目录。以上步骤不制作白模图、效果图或付费订单。
3. 运营人员核对通过后把 `packets/` 内文件原子放入所有执行器共享的受信只读目录，配置绝对路径 `AGENT_ROOM_DELIVERY_DIR`。不得向上传端开放目录。服务端按用户与原图页映射取包，并重新核对当前会话资料。目录不是电子签名，写入权限属于信任边界。服务端不会替操作者自行编译资料，也不会根据缺标注的 PDF 猜测建筑构造。
4. 显式注入的 `RunProcessor.RoomPreflight` 优先。同会话文件 `<用户编号>-<会话编号>.json` 必须是请求，不能放输出计划。同一设计版本、同一方案修订且含三维证据的会话文件优先使用。旧式或过期的合法会话文件不遮蔽新索引。错误身份、非法文件和损坏证据均阻断，不能回退到宽松路径。已派镜头绑定原版本，恢复时先对账已有子单。
5. 回退前暂停新任务，保留在途任务的冻结快照、原件和确认记录，完成子单对账后再切换执行器。没有数据库迁移。移除目录会中止新受控派发，不能用来解除已存任务的限制。

### 报价和交付

- 服务端核对会话、设计版本、校对版本、有序附件、房间名称、范围和原页摘要。要求保留结构、启用房间复核并提供读图能力和 review_space。初次绑定或更改镜头及补证后，需按新清单重新确认。历史单图授权不会自动增加付费任务。直接逐房有明确张数上限时，分镜超限须缩小范围并重新确认。用户只确认样图时保留机位版本，下一镜仍须单独取得授权。
- 进度 items 增加可选的 view_index、view_count、requires_structure_review 和 question。待补证项为 unavailable，排除在计价和派发范围外。进度接口 total 保留全部清单项，页面出图张数和进度条单独排除待补证房间。补齐前可以分批选择其余镜头，暂停整套自动出图。分镜各自有编号、回执、复核和章节。小程序可按镜头选择和查看。缺镜、次序错误和重复使用同一成图不可作为完整分镜交付。
- 出图张数和复核通过数分开统计。保留原流程的待核标识和人工处理路径。章节齐全或文档可下载不代表结构已通过。

### 逐图复核

新快照的评分、证据覆盖率、联合判定以及 review_key 用法见[通用视觉分级](VISUAL.md)。

受控成图回执到达后复用原有 review_space 的读图调用，在常规空间判断外要求返回本镜标识、实际朝向、隔断、逐个设施的可见性、相对墙位、画面方位和依据。原图点位和遮挡线供读图定位，预期方位由服务端计算。已补齐的护栏设备区还需核实围护和支承。检查与镜头、成图和修订版本绑定。沿用原检查点和调用次数，输出长度随点位数调整，真实模型用量需另测。

旧格式、错镜、漏项、证据不足或结构不符时转为待核，不能靠其他镜头或文字推断通过。仅原有流程允许的单个可定位问题可进入原修正路径。验收时分开记录原图差异、与新机位的差异和不可见项。历史图只用于诊断，不能充当新镜头交付。

```sh
go test -mod=readonly ./agent ./cmd/agent_room_review -run '^Test(JointViews|RoomDelivery|RoomClarification|RoomStructure|SpatialVision|RoomPreflight)'
```
