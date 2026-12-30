# 工作流二出图前空间预检

需要按候选机位计算视场或联查跨房间构件时，参见[镜头、共享构件和遮挡复核](VIEWS.md)。

第一次预检读取原始平面图和两份独立答卷。遇到同墙位置估读分歧，可以追加两份独立的局部读图记录。它不读取效果图或绘后结论，也没有模型、绘图、入队或扣费接口。已有图片另走[成图复核](README.md)。两项检查必须分别报告。

## 运行一批

在仓库的 `service` 下运行，工具要求同[成图复核](README.md)。目录 `CASE` 放在代码库外，输出文件须尚不存在。

```sh
set -eu
umask 077
OUT="$(mktemp -d)"
go build -mod=readonly -o "$OUT/spatial" ./cmd/agent_room_review
python3 -B cmd/agent_room_review/preflight.py "$CASE" "$OUT/spatial" "$OUT/result.json"
```

1. 由可信宿主事先选定房间、镜头朝向和必须入镜的设施。将原始分层图命名为 `inputs/D1P1.png` 等，每页仅一份 PNG 或 JPG。将有序清单写入 `inputs/rooms.json`，保留原件。每个 D 对应一份文档，每个 P 对应实际页号。房间框从左上角起算，百分数要除以 100。只用框来定位，禁止把它解释成墙线。
2. 按[项目复核流程](../../../.agents/skills/jdlg-room-review/SKILL.md)分开读取原图。两份答卷分别写到 `CASE/plan.answers.json` 和 `CASE/shot.answers.json`。绑定清单原始字节的 SHA-256。答卷必须逐间同序，无法确定要标明。
3. 宿主检查页图、清单、角色及覆盖范围，用房名摘要代替原文，剥离说明。仅将结构化数据传给禁止联网的 Codex 沙箱中的 `agent_room_review --preflight`。结果存有材料和工具摘要、两份证据、规范输入 `payload` 与逐间报告 `rooms`。不执行任务返回的代码。重复计算时使用相同输入和不同输出文件。
4. 需要修改镜头时另开一批，重新绑定清单和答卷。先冻结结论，再对照历史效果图。业务照片和答卷均不入库。

### 可选的同墙顺序复核

仅在原结果为待核且全部原因属于 `position_estimate` 或 `order_unknown` 时出题。初次核对若已发现墙体、数量、邻接或总尺寸异常，先处理原有问题。以下命令使用前面构建的二进制与新输出路径。

```sh
python3 -B cmd/agent_room_review/preflight.py "$CASE" "$OUT/spatial" "$OUT/base.json" --prepare-orders "$OUT/order"
# 两名读图者按下面的规则分别交回答卷
python3 -B cmd/agent_room_review/preflight.py "$CASE" "$OUT/spatial" "$OUT/checked.json" --orders "$OUT/order"
```

1. 备题命令保存普通结果，新建 `order/layout` 和 `order/verify`。两份题包通过 `sources` 绑定整份房间清单、镜头、校对版本及两份初读答卷的原始文件摘要。任何文件变动都要重新备题，旧题包不能沿用。读图内容只列出相关的房名、定位框、页图及摘要、墙面和待查物件。两次预检结果都要保存在题包目录以外。角色目录只允许有指定的页图、题包和答卷。每位读图者只读自己目录内的 `packet.json` 及其原图。两端独立执行，互不交换结论。没有问题时可直接使用普通结果。
2. 逐行按纸面顺时针读图。上墙从左到右，右墙从上到下，下墙从右到左，左墙从下到上。只有同一实际直墙上的顺序可以确认时才填 `ordered`。每件只出现一次。通常一个物件一组，洗衣机和烘干机明确共用一个机位时可合成 `["washer","dryer"]`，不能据此推断上下安装或尺寸。走道短墙与平行但内退的床头墙填 `offset`，证据不足填 `unknown`，二者的 `groups` 都填空数组。
3. 在各自目录提交 `answers.json`。下例为 layout，另一份使用 verify 及其自身题包的 SHA-256。每条证据为 4 至 256 个可打印字符。题包、图片、角色、摘要、顺序、字段和覆盖范围均须通过校验。不得把同一份答案复制给另一角色。

```json
{"role":"layout","packet_sha256":"本角色题包原始字节摘要","rows":[{"id":"D1P1R1","wall":"a","relation":"ordered","groups":[["window"],["cooktop"]],"evidence":"上墙窗线的右端紧邻灶台。"}]}
```

宿主重新计算原结果和题包，把两份原始依据写入 `evidence[].orders`，摘要写入 `manifest`。同类物件在多面墙出现时，可能同时复查多面墙。只要有一面被任一读图者标为错位或未知，整间维持原待核结果。所有候选墙都得到两份可排序证据后才以 `orders` 传给 Go。每面墙只传 `wall` 及 `layout`、`verify` 两个分组数组，文字证据不能进入指令。两人有分歧时保留待核。

几何核验要求实体分隔、同一面墙、每种物件只有一件、全墙覆盖且两次顺序相同。顺序还须与原图和镜头两套位置估读均相容。门位必须一致，缺件、换墙、未知位置、首尾对调、尺寸矛盾和邻接异常仍然阻断。原来分段有差异的物件仅输出沿墙相对顺序，存入房间概要的位置为 `unknown`。若有相冲突的旧概要仍阻断。补充证据不证明其他房间、墙外邻接、柜体延伸范围或成图符合要求。未提供选项时沿用原预检。

### 最小示例

以下是一个模拟房间，摘要占位符要替换为实际值。尺寸链、邻室、必看设施、人工校对版本在没有数据时省略。人工校对过的任务必须保留其正整数 `plan_revision`，同批一致。

```json
[{"id":"D1P1R1","plan_id":"D1P1","label":"一层·卧室","page_sha256":"页图摘要","box":{"x":0.12,"y":0.2,"width":0.3,"height":0.4},"facing":"b","must_show":["bed"]}]
```

```json
{"role":"plan","packet_sha256":"清单摘要","rooms":[{"id":"D1P1R1","walls":["solid","solid","solid","solid"],"anchors":[{"kind":"window","wall":"a","count":1},{"kind":"bed","wall":"b","count":1},{"kind":"door","wall":"c","count":1}],"note":"床头靠图右，上墙开窗，下墙开门。"}]}
```

```json
{"role":"shot","packet_sha256":"清单摘要","rooms":[{"id":"D1P1R1","walls":["solid","solid","solid","solid"],"anchors":[{"kind":"window","wall":"left","count":1},{"kind":"bed","wall":"front","count":1},{"kind":"door","wall":"right","count":1}],"note":"面对床头，左侧开窗，门在右手边。"}]}
```

### 坐标和判定

- 相机在室内，`facing` 与图纸方向按上右下左用 `a b c d`。镜头按前右后左用 `front right back left`。背后的物品仍应记录，禁止搬到画面内。独立陈设用 `center`。无法确定用 `unknown`。仅做直角旋转。可选 `must_show` 限 8 个种类，若所有主要设施均在镜后，也不能通过。
- 四边 `walls` 按各自坐标顺时针，明确区分实体分隔（含门窗）`solid`、开放连通 `open`、室内挑空 `void`、室外护栏 `railing` 和 `unknown`。曲墙、凹折、同侧混合边界无法表示时用 `unknown`。
- 门窗和设施沿用 [roomBriefObject](../../agent/room_brief.go) 的种类。同种同面合并 `count`。两份答卷使用相同的取物范围。门窗最多 12 组，每组 8 件，设施最多 16 组，每组 16 件。床按床头，淋浴按花洒安装墙，整组连窗算一组。一个墙面有多类物体时必须记录物件中心沿该墙顺时针三等分的位置 `position`，取 `start middle end unknown`。前墙起点在左，右墙起点在前，背墙起点在右，左墙起点在后。相邻区段估读差异、两个不同设施落入同一区段或缺失位置均需复核，明确首尾对调为冲突。当前不判叠放和同组内的精确间距。
- 两个入选房间通过同一扇门或开放边界直接相通时，在两侧各写 `neighbors`，例如 `[{"wall":"a","id":"D1P1R2"}]`，镜头答卷改用镜头坐标。只核对同页被声明的连接，检查反向关系、边界及可用门数。经过走廊不算直连。不能从四个方位恢复错层、共墙长度和门洞的绝对坐标。
- 底部水平尺寸链清晰时，两份答卷在该页第一间都填 `chain`，如 `{"total_mm":9000,"parts_mm":[3000,6000]}`。只抄明示数值。读数不同全页待核，分段加和不等于总长时全页冲突。无尺寸时只核对相对关系。程序不从像素推算毫米，也不保证施工净距、真实透视、遮挡或识别完整性。
- `ready` 表示本次所查的相对几何一致，才输出镜头指引。`review` 表示信息不足，`conflict` 表示有矛盾。后两种均不放行。视觉任务可能一致地读错同一处。结果既不代表成图质量，也不授予出图权限。超限、重复键、身份错配及部分答卷拒绝整批，无部分通过结果。

## 受控运行时

由受信服务端装载。默认 `RunProcessor.RoomPreflight == nil`。用可信快照的用户、会话、设计版本、有序附件 ID 和结果中的 `payload` 数组原始 JSON 调用 `agent.NewRoomPreflightGate(ctx, userID, conversationID, designVersion, sources, payload)`，构造错误必须中止。构造器重新计算判定，不接受外部传入的状态、指引或模型参数。摘要仅用于防错配，不能认证来源。

绑定同一会话的工作流二新房间。严格模式先核对获批批次，再在首次申领前核对当前房间。房名、原图、房间框、人工校对版本或既有可信约束变动需重新预检。失败沿用 `room_plan_unclear`。保留第一阶段的授权、已提交子任务对账和绘后检查。回执丢失时不能补造遗失的证据。

支持单会话内存注入，带 control 的批次也可按[分镜交付与成图复核](DELIVERY.md)配置服务端目录。目录默认关闭，需由宿主维护跨进程一致性。所有处理该会话的工作进程都需加载同一可信快照，禁止运行中替换指针。停用时先完成在途任务对账，再用未注入的执行器接收新任务。无数据库迁移。

```sh
go test -mod=readonly ./agent ./cmd/agent_room_review -run '^TestRoomPreflight'
(cd cmd/agent_room_review && python3 -B -m unittest -v test_harness test_preflight test_order_review)
```
