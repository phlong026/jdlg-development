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

可向 RunProcessor.RoomPreflight 注入不可变的会话快照，或由服务端把 AGENT_ROOM_DELIVERY_DIR 指向受信运营人员维护的绝对路径。显式注入优先。目录内按 `<user_id>-<conversation_id>.json` 放置通过离线检查的**请求**，不要放输出计划或把目录开放给上传端。所有执行进程使用一致的文件版本，在目录内以临时文件原子替换。

每次领取设计任务时读取一次。未配置目录或有效目录内无该会话文件时，普通会话沿用原流程。无效目录、非常规文件、错误身份或解析失败会阻止新的受控房间派发。已绑定镜头缺失快照时也需重新核对。已有子任务按原回执对账。停用前先完成在途对账，保存原始请求与对应证据，有未完成受控项的会话保留其快照直至收尾。新会话可不加载目录。无数据库迁移。

### 报价和交付

- 服务端核对会话、设计版本、校对版本、有序附件、房间名称、范围和原页摘要。要求保留结构、启用房间复核并提供读图能力和 review_space。初次绑定或更改镜头及补证后，需按新清单重新确认。历史单图授权不会自动增加付费任务。
- 进度 items 增加可选的 view_index、view_count、requires_structure_review 和 question。待补证项为 unavailable，排除在计价和派发范围外。进度接口 total 保留全部清单项，页面出图张数和进度条单独排除待补证房间。补齐前可以分批选择其余镜头，暂停整套自动出图。分镜各自有编号、回执、复核和章节。小程序可按镜头选择和查看。缺镜、次序错误和重复使用同一成图不可作为完整分镜交付。
- 出图张数和复核通过数分开统计。保留原流程的待核标识和人工处理路径。章节齐全或文档可下载不代表结构已通过。

### 逐图复核

新快照的评分、证据覆盖率、联合判定以及 review_key 用法见[通用视觉分级](VISUAL.md)。

受控成图回执到达后复用原有 review_space 的读图调用，在常规空间判断外要求返回本镜标识、实际朝向、隔断、逐个设施的可见性、相对墙位、画面方位和依据。原图点位和遮挡线供读图定位，预期方位由服务端计算。已补齐的护栏设备区还需核实围护和支承。检查与镜头、成图和修订版本绑定。沿用原检查点和调用次数，输出长度随点位数调整，真实模型用量需另测。

旧格式、错镜、漏项、证据不足或结构不符时转为待核，不能靠其他镜头或文字推断通过。仅原有流程允许的单个可定位问题可进入原修正路径。验收时分开记录原图差异、与新机位的差异和不可见项。历史图只用于诊断，不能充当新镜头交付。

```sh
go test -mod=readonly ./agent ./cmd/agent_room_review -run '^Test(JointViews|RoomDelivery|RoomClarification|RoomStructure|SpatialVision|RoomPreflight)'
```
