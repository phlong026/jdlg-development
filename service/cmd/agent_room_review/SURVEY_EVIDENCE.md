# 从平面缺证到构造复验

宿主先用 `survey_source.register` 固定文档、选中页、测绘页和服务拆页，通过后再调用 `survey_evidence.analyze(sources, report, audit, extra, extra_sha)`。前三个参数分别是按文档编号索引的原始 PDF 路径、联合测绘读数和本轮预检。对照返回的 `documents` 和登记摘要，任何一份原件变化都要停止。补充资料、处理结果和历史确认记录分开保管。

## 可直接复核的线索

- `requests` 是以构件为单位的待补清单。相对的两个墙面共用一个申请编号。同一份详图必须解释两侧的完成厚度、交叠区和开口位置。
- `segments` 沿用测绘页左上角坐标，右为 X 正向，下为 Y 正向。每条轨迹按坐标和 CAD 图层归并，重复画线仅覆盖一次。距边界 35 毫米以内且覆盖率至少为 95% 的墙图层线记为 `wall_layer`。覆盖率表示平面线段的交叠程度。图层命名、附近数字和线数均不足以证明完成高度、窗台、承重、材质或可通行性。
- 本机已有 PyMuPDF 时，`method=pdf_vectors` 会提取矢量线和附近的数字。无该模块或无法保证裁框坐标对应时，仅保留 `page_only` 页级依据。扫描页或缺少图层时不会猜测墙体。宿主仍需核验选页与来源。
- `blocked_targets` 仅列射线实际受挡且未达标的目标。一起出现在分隔详图请求中的相邻隔断可能没有直接遮挡目标。
- `rooms` 保留了原预检尚未解决的其他问题。无构造类申请也可能需要补站位、绑定目标或缩减单组镜头规模。

## 补充详图

第一次调用不传最后两个参数，读取 `scope_sha256` 和待补编号。由有权核验的人员或受信宿主查读详图，把下述结构化摘录及 PDF 存在同一受控目录。将 JSON 文件本身的独立冻结摘要作为 `extra_sha`，将 JSON 路径作为 `extra`。不能由提交方同时自报内容和可信摘要。摘录负责解释图意，程序核验来源、页码、几何范围与冲突，无法凭摘要证明人工摘录无误。

以下为单侧实墙与无门扇净空的示例，使用时替换范围摘要、编号、文件摘要及实测值。可分批补充，每次传入本轮拟采用的完整摘录。详图允许引用同一 PDF 的其他页，已选中的原平面页不能自己证明缺失的构造。

```json
{
  "version": "survey-supplement-v1",
  "scope_sha256": "替换为本轮范围摘要",
  "items": [
    {
      "id": "待补编号",
      "source_file": "section.pdf",
      "source_sha256": "替换为详图文件摘要",
      "page": 1,
      "structure": {
        "kind": "wall",
        "material": "opaque",
        "height_mm": 2700,
        "thickness_mm": 150,
        "openings": [
          {"kind": "gap", "start_mm": 180, "width_mm": 800, "sill_mm": 0, "head_mm": 2100}
        ]
      }
    }
  ]
}
```

- 实墙用 `wall/opaque`，隔断用 `partition/opaque` 或 `partition/glass`，围栏用 `guard/rail` 或 `guard/glass`，窗用 `window/glass`。隔断申请只接受实墙或隔断。转角待核项另需填写 `corner_post_mm`，详图明确无柱时才可填 0。
- 开口类型可选 `door`、`window` 或 `gap`，按起点升序排列且不得重叠。将两面投影到同一条轴线上，从重合区的较小坐标端量起。单面从自身较小坐标端量起。窗类必须提供窗洞，门与通行缺口从地面起算。所有毫米值都使用整数。没有开口需明确提供空数组。
- 设备安装申请用独立的 `structure` 对象，例如 `{"kind":"installation","support":"slab","clearance_mm":80,"drain":[100,65],"access_mm":850}`。支承可选 `slab`、`wall`、`frame`。排水点用测绘页像素坐标，必须落在该房间内。设备证据不能代替围护证明。
- 有效摘录进入 `changes`，每条标为 `requires_recheck`。仍需经建模器核验支持的构造类型、重建受影响楼层、重算全部关联房间、镜头可达与遮挡，再通过正式工作流。超出建模能力的构造继续保留待核。`summary.pending` 只表示尚未录入证据的申请数，不能用于报价、签收或覆盖旧回执。

## 没有历史模型时的初测

在 `service/cmd/agent_room_review` 下运行。明确列出每个文档和选页，文件摘要来自独立登记清单。以下变量名由操作人员替换为相应本机路径和已核验摘要。多文档重复提供 `--document`，多页重复提供 `--page`，不要把备选页作为同一层叠加。

```bash
python3 -B -m survey_intake "$NEW_FOLDER" \
  --document D1 "$PDF_SHA" "$PDF" --page D1P1 --page D1P2
```

仅提供图纸时，`intake.json` 记录各页的幅面、方向、数字片段和文字候选。可取得矢量图层时，同时列出带墙图层的轴向线段、门窗图层线和两侧平行墙线共同中断处。数字的 `run_center` 是所在文字块中心，未关联标注引线时不能自动换算长度。文字中可能有家具名和图名。线段和缺口可能重复，不能当作门窗数量。单靠扫描图片、未标注线条或不完整文字不能建立可靠模型，程序会列出所需的读数和图纸。此模式不生成图像、网格、报价或派单包。

已有原图识别记录和两份独立测量时，可直接组装第一版三维测绘草稿，无需历史联合摄影报告、场景文件或旧效果图。先按 `whitebox.py` 的 `prepare` 和 `freeze` 流程固定原始读数。材料包括房间范围、识别对象和相机目标的受信记录 `DELIVERY`、房名映射 `LABELS`、含 `trace` 和 `survey` 子目录的 `PAIRED`、两套答案和输入范围的清单 `BASELINE`，以及该清单预先登记的文件摘要。不要临时把同一份读数复制成两份。

```bash
python3 -B -m survey_intake "$NEW_DRAFT" \
  --document D1 "$PDF_SHA" "$PDF" --page D1P1 --page D1P2 \
  --paired "$DELIVERY" "$LABELS" "$PAIRED" "$BASELINE" "$BASELINE_SHA" \
  --worker-pages "$WORKER_PAGES" --worker-tool "$SOURCE_READER" \
  --review-tool "$ROOM_REVIEW" --geometry-tool "$VISIBILITY"
```

`SOURCE_READER` 是支持 `--source-page` 的受信服务拆页工具。`ROOM_REVIEW` 和 `VISIBILITY` 分别由 `agent_room_review` 与 `agent_visibility_check` 构建。仅当服务页本身来自 Poppler 离线回放时，改用 `--poppler-replay` 代替 `--worker-tool "$SOURCE_READER"`。该模式仍会按当前服务页逐字节核验来源。

原件绑定、选页、标尺或测量摘要出现冲突时停止。通过来源核验后，`draft-model.json` 保存各层拓扑、构件编号、示意层高、独立测点、初步遮挡记录和不一致项。每层的 OBJ 是以米为单位的几何网格，未绘制参考图。各层构件数量包含未知边界、虚拟分区和家具。初测仅使用两份平面读数，尚未应用额外的构造证据。需另做真实构造和多机位复验，不能凭初测结果签收。

在上面的双读命令追加 `--check-views`，可以不经历史联合摄影，直接按当前控制器输出的每个原始机位进行纯几何测量。程序校验主体与构件编号、站位可达性、射线遮挡和联合覆盖，将初测、追问和候选快照分开写入新目录。原始单镜失败后形成的合法联合方案仍要逐镜验证。仅当两份读数能逐段对应同一批未知边界，且相应详图均已入模，才解除该项不确定性。读数对通行开口有分歧时继续待核。草稿 OBJ 始终保留初测形态，复核结果查 `model.json` 和 `preflight.json`。

## 从原件和冻结测绘事实重新装配

在服务的 `service` 目录构建工具。原页拆分依赖服务实际使用的受限 Linux Ghostscript 和字体，离线复算测绘页用已有的 `pdftoppm`。在同一 Linux 环境中，`SOURCE_READER` 可直接指向 `ROOM_REVIEW`。分机运行时使用环境固定的本机包装程序，命令为 `--source-page N`，标准输入为 PDF，标准输出为完整 PNG。不要传入由附件指定的可执行文件。

```bash
set -eu
umask 077
WORK="$(mktemp -d)"
export ROOM_REVIEW="$WORK/review" VISIBILITY="$WORK/visibility"
go build -mod=readonly -o "$ROOM_REVIEW" ./cmd/agent_room_review
go build -mod=readonly -o "$VISIBILITY" ./cmd/agent_visibility_check
cd cmd/agent_room_review
SOURCE_READER="$ROOM_REVIEW"
python3 -B -m survey_workflow "$DELIVERY" "$JOINT_REPORT" "$WORKER_PAGES" "$NEW_OUTPUT" \
  --document D1 "$PDF_SHA" "$PDF" --survey-sha "$JOINT_SHA" \
  --common-dir "$COMMON" --worker-tool "$SOURCE_READER" \
  --review-tool "$ROOM_REVIEW" --geometry-tool "$VISIBILITY"
```

- `JOINT_REPORT` 是已登记的 `joint-v1` 报告，`JOINT_SHA` 取自独立登记记录。复用房间读数、构造判断、联合机位和目标。已有公共区资料的项目用 `COMMON` 提供相应的双读记录，其余省略 `--common-dir`。无需传入旧场景网格、白模透视图或成图。程序重建每层网格、构件和相邻关系，核对原有编号后复算每个视角，必要时在可达范围寻找替代机位。策略层高仅为示意值。
- `WORKER_PAGES` 是该次读取真正落盘的完整页，命名如 `D1P2.png`。测绘页和工作页可以不同，但必须用锁定的 PDF 逐页复现各自字节。裁框、旋转、单位、比例、重投后的相机目标和页摘要都须一致。不支持任意截图、裁片、重编码图或仅修改清单。缺少原始拆页环境时重新读图并复测。离线 Poppler 流程须显式使用 `--poppler-replay`。
- `pages.json` 记录原件与两种页图的对应，`model.json` 保存全层构件、量测和网格摘要，`evidence.json` 给出逐构件追问。复测时在同一条命令追加 `--extra "$DETAILS" --extra-sha "$DETAILS_SHA"`，另换一个新目录。补充资料的格式见上文。未入模的申请仍保留，不能用某个新机位的成功代替其他补证。
- 现阶段自动应用单侧轴向实墙及已定位的不透明隔断，开口限有净宽、净高的 `gap`。矩形隔断按有依据的长轴中心线定位。实墙与内部隔断类型相反、斜线、等边矩形、窗扇、护栏、玻璃、角柱、共墙双面、设备支承以及与现有通道或构件冲突的资料保留待核。录入的是详图事实，不能自动得到通行权限。即使量测显示缺口改善了可见度，若服务端发现目标视线仍穿越既有隔断线或与原开口不符，仍需先复核原始读数与机位。
- 只读核对 `preflight.json` 和 `plans.json`，以服务复核后的可选镜头和追问为准。审核后由受信宿主管理 `packets/` 目录。v2 包固定文档集合、原件摘要和逐页摘要，服务在真实会话再次校验。旧 v1 页级包仍有兼容路径。候选包不包含报价授权和成图签收，资料或机位改变后需重新核价确认。详细步骤见[离线准备可信资料](DELIVERY.md#离线准备可信资料)。
