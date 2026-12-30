# 建筑构件语义控制、装修一致性与自动纠错

这是工作流二在冻结白模与联合镜头之后的可选出图门禁。它把“看起来像窗”与“物理上是外窗”分开，把同房间跨镜头的装修材料绑定到同一物理构件，并在成图后自动审查与最多一次定向纠错。实现与具体项目、坐标、房名无关；限制和实测结果随验收记录保存。

## 1. 冻结语义控制单

先由整层联合摄影报告和 `agent_whitebox_semantics` 得到每镜实际入镜构件，再冻结一个全新输出目录：

```sh
python3 -m finish_control freeze SOURCE OUT --rooms R1 R2 --count 6 \
  --style '整套住宅共用装修描述' --semantic-tool /path/to/agent_whitebox_semantics
```

`SOURCE` 必须包含与白模清单摘要一致的 `report.json` 和冻结镜头 PNG。控制单记录：

- `window` 是唯一允许表现外窗、窗框、窗台、窗帘和室外景物的构件类型。
- `virtual` / `open_boundary` 是室内开放空间或通口，明确禁止画成外窗或玻璃隔断。
- 每个构件的物理编号、类别、占屏比例、投影区域、是否必需以及固定 `finish_id`。
- 同房间跨镜头重复出现的构件编号和同类别物件的统一装修台账。
- 白模中未列入外窗的亮白区域按室内空间或中性表面处理。
- 投影包围框只是可能包含遮挡的投影范围，实体轮廓以白模实际入镜部分为准。

`batch.json`、每镜作业和控制单均按 SHA-256 绑定；`jobs()` 在后续读取时重新核对，摘要或文件被改动即拒绝继续。同一输入重复冻结应产生相同 `batch.json`。

## 2. 调用本机 Codex ImageGen

```sh
python3 -m finish_control codex FOLDER DIGEST --execute-shot SHOT
```

只调用本机 Codex CLI 的内置 `image_generation`，不接第三方接口、老张接口、客户余额或自动回退。每个镜头有独占占位，已有结果、占位或事件文件时不覆盖。同一房间的后续镜头在上一镜通过自动审计并生成 `-accepted.json` 后才把它作为装修一致性参考；白模始终是第一张附件和唯一几何基准，参考图不得复制机位、遮挡和画外内容。

## 3. 自动视觉审计

```sh
python3 -m finish_control audit FOLDER DIGEST --shot SHOT --projection /path/to/agent_projection_check
```

把白模与待审图同时交给本机视觉模型，并用冻结控制单核对开口数量、室内开放边界是否误画为外窗、必需与可见构件、装修台账和多镜共享构件。程序还会以独立轮廓工具检查画幅与主要轮廓吻合。

模型答复不能自证通过：程序会根据 `observed` 与 `expected` 重新计算门窗状态，根据 `appearance` 重新计算开放边界状态，遗漏项按 `unknown` 保留。阻断项决定 `correct`，只有非阻断差异或未知比例过高决定 `review`，没有阻断项且未知比例在界内才是 `pass`。`pass` 才写出接受回执。

自动审计是模型复核，不等同于真实建筑尺寸验收；遮挡、未入镜区域、画外空间和小软装差异仍可能未知。

## 4. 最多一次定向纠错

```sh
python3 -m finish_control correct FOLDER DIGEST --shot SHOT --projection /path/to/agent_projection_check
```

只有 `decision=correct` 的镜头才进入纠错。程序把白模、当前图和具体阻断问题作为附件，要求一次局部修正，保留原图、纠错目录、修正回执、源审计与修正后复审。修正后只复审一次，不自动循环、重试或再次修正。

## 5. 状态与验证

```sh
python3 -m finish_control status FOLDER DIGEST
cd service/cmd/agent_room_review
python3 -B -m unittest test_finish_control test_finish_followup test_finish_capture test_finish_audit test_codex_image
```

`status` 列出每镜初始审计、修正后审计、局部复核、已接受文件和后续补证任务摘要。自动审计的未知项、非阻断装修差异和任何未执行步骤应如实随交付报告列出。

## 6. 裁切或遮挡后的数量核实

主审计仍有未确认构件时，运行独立局部证据核实：

```sh
python3 -m finish_control resolve FOLDER DIGEST --shot SHOT \
  --projection /path/to/agent_projection_check --crop-tool /path/to/agent_evidence_crop
```

`resolve` 只读取已冻结白模、最终效果图和主审计，不调用 ImageGen、不改图。它按构件编号找出 `visible/status` 未同时为 `yes/matched` 的构件，也会对主审计已匹配、但投影面积过小且被画框裁切，或白模遮挡比例过高的构件做几何风险复验。随后使用 `agent_evidence_crop` 从白模与效果图截取同一归一化区域。若冻结目录的 `masks/` 中存在 `SHOT__COMPONENT.png`，裁剪工具会把白模实际入镜像素的精确掩膜按画幅叠加到两张局部图；没有掩膜时退回投影包围框。

局部复核只判断画内可见片段，不要求推断画外或被遮挡的完整形状。输出保留每个构件的 `confirmed / contradicted / unknown`、可见范围、证据区域和原始答复。程序只采信 `confirmed`，将 `contradicted` 设为冲突，`unknown` 继续保留未知，不改写为通过。随后按物理构件清单回算所有类别的 `expected / confirmed / contradicted / unknown`，其中门窗结果同步进入 `opening_counts`。

`agent_whitebox_semantics` 同时为实际入镜构件输出 `isolated_pixels`、`occluded_fraction` 和 `touches_frame`。新冻结批次会在 `masks/` 生成精确可见像素掩膜；旧冻结批次在掩膜缺失时仍可运行局部包围框核实。结果写入 `partial/SHOT/` 和 `SHOT-resolved-audit.json`，只有最终仍为 `pass` 才写 `SHOT-resolved-accepted.json`。

## 7. 证据不足后的主动补拍与重绘建议

`resolve` 完成后会自动为每个仍未确认的物理构件写 `SHOT-followup-plan.json`。已有 `resolve` 结果也可在不重新读图、不调用视觉模型的情况下补生成：

```sh
python3 -m finish_control followup FOLDER DIGEST --shot SHOT
```

补证计划按构件编号生成，不依赖项目或房名：

- `capture_request` 是主动补拍请求。目标触边时记录它所贴靠的画幅边，要求重规划时向该侧收拢视线并优先移入 10%–90% 安全区；该方向不表示直接平移相机。占比过小时给出达到至少 2% 入镜面积的规划目标，并要求目标可见比例达到 75% 以上。程序同时纳入附近可能造成混淆的同材质或同结构构件，要求补拍时保留可辨边界。该字段是给白模机位规划器的输入条件；`followup` 本身不渲染，随后由 `capture` 执行。
- `redraw_option` 是受控的局部重绘方案，记录原画幅区域、构件编号、固定饰面、相邻区分对象、精确掩膜及其 SHA-256、保留项和复验条件。局部结论为 `unknown` 时必须先补拍或核对源几何证据；只有几何确认且用户另行授权后，才可把该方案交给生图步骤。提示词禁止补造画外、遮挡后或没有证据的部分。
- 旧冻结批次没有精确掩膜时，重绘与复验范围明确退回白模投影区域，不声称拥有像素级掩膜。
- 没有可用投影框的构件生成源图、建筑资料或白模几何补查请求，不伪造局部重绘区域。
- 计划绑定 `SHOT-resolved-audit.json` 的 SHA-256，明确记录 `imagegen_calls=0`、`whitebox_render_calls=0` 和 `automatic_actions=0`。它不修改已接受图片，也不把待核构件升级为已确认。

补拍完成后应重新冻结镜头、运行轮廓预检和局部复核。只有新证据返回 `confirmed` 才计入数量。若选择重绘，仍须重新运行同一掩膜局部复核和构件数量回算，不能以重绘说明代替验收。

## 8. 白模主动补拍机位与局部证据复核

需要执行一个 `additional_whitebox_shot` 请求时，先构建独立的白模补拍工具，再运行：

```sh
cd service
go build -mod=readonly -o /tmp/agent_whitebox_capture ./cmd/agent_whitebox_capture
cd cmd/agent_room_review
python3 -m finish_control capture FOLDER DIGEST --shot SHOT --component COMPONENT \
  --report /path/to/report.json --obj /path/to/FLOOR-floor.obj \
  --tool /tmp/agent_whitebox_capture
```

`capture` 读取已哈希的冻结控制单、补拍计划、整层报告、OBJ 和构件编号，不能使用修改后的证据。需要时可用重复的 `--standing-room` 增加同一楼层内的合法站位，原拍摄房间始终保留。工具只规划并渲染白模，不调用 ImageGen、供应商接口或客户余额，也不修改原相机和原效果图。

机位流程分三层：

1. 从冻结构件编号恢复目标与区分对象的真实三角网格，在白模场景副本中允许从指定站位房间观察相邻空间构件，原场景归属不变。
2. 先调用统一摄影机位搜索，再在合法站姿、眼高、视场、俯仰和水平转角内，对目标中心、联合中心及小幅偏转做局部细化。每个候选都通过真实全场景深度渲染复算，不直接信任预览结果。
3. 独立统计目标与每个区分对象的精确可见像素、占屏比例、无遮挡比例、外接框和贴边方向。补充镜头只有在目标达到规划占比、目标无遮挡比例至少 75%、区分对象可见且可辨、消除至少一项原始贴边、机位确实改变并满足站姿与镜头约束时，才返回 `geometry_evidence_ready`；否则返回 `needs_replan`。

如果规划原要求完整进入 10%–90% 安全区，但白模在房间、站姿和镜头约束内只能做到局部改善，结果必须保留 `safe_area_met=false` 和未解除的贴边，标记为 `directional_gain_and_visible_boundaries`。这类结果只提供受限几何证据，不声称完成了严格重构图。目标没有原始贴边问题时，按补证计划记录的最小线性放大倍数复核，不把已经足够大的目标误判为需要继续放大。

每次补拍写入一个全新目录：

- `capture-request.json`：绑定报告、OBJ、目标索引、区分对象、站位和原相机的请求。
- `capture.json`：候选、最终相机、精确测量、失败站位、工具与输入摘要。
- `whitebox.png`：补充白模镜头。
- `evidence.png`：目标与区分对象精确可见像素的边界叠加。
- `masks/*.png`：逐构件精确可见掩膜。
- `capture-review.json`：补拍后的局部证据复核、安全区限制、原效果图状态和执行计数。

复核成功只说明新白模视角已经具备足够的几何与构件边界证据。原效果图中的同一构件仍保持 `unchanged_unknown`，不会因为补充白模成功而被改写为 `confirmed`。后续若要生成或局部修正装修效果图，需要另行授权并重新执行原图复核和数量回算。

## 9. 补充白模驱动的受控局部修正

补充白模复核达到 `geometry_evidence_ready`、原效果图证据仍为 `unchanged_unknown` 后，先做原镜头可编辑性预检。程序从补充拍摄的 `selected.planner.original.targets` 读取目标原始规划值，核对像素数、面积占比、比例范围和冻结目标掩膜一致。面积占比直接用真实掩膜计算并要求不低于 `0.0015`，不能用规划值覆盖；入画比例不低于 `0.88`、未遮挡比例不低于 `0.60`，目标掩膜内至少有 16 个真实边界像素。掩膜向内收缩后还必须保留至少 16 个可用于梯度计算的中心点，与强边像素门槛一致，避免极窄目标表面通过面积门槛却无法执行构造检查。相邻区分构件的冻结掩膜也必须齐全。

预检不通过时，确认命令只返回 `blocked_original_view_insufficient`、具体原因、权限和控制图摘要，`confirmation_id` 为 `null`，后续动作固定为 `requires_new_camera_shot_or_keep_unknown`。此时继续使用原镜头会放大被裁切、贴边或被遮挡的目标，不能靠一次局部重绘把它变成真实可见证据。生成入口会再次执行同一预检，即使绕过确认命令直接调用也不会调用 ImageGen。

预检通过后再为冻结范围生成独立确认码：

```sh
python3 -m finish_control local-confirm FOLDER DIGEST \
  --shot SHOT --component COMPONENT
```

命令只读并返回绑定镜头、构件、后续计划、局部复核、预检结果、像素权限和原镜头控制图的独立 `confirmation_id`，不调用 ImageGen。用户明确确认后，才把该确认码与授权备注一起传入：

```sh
python3 -m finish_control local-correct FOLDER DIGEST \
  --shot SHOT --component COMPONENT \
  --authorization '用户授权的原文或留档说明' \
  --confirm 'LC-返回的确认码'
```

授权备注只用于留档，单独传入不会触发或放行生成。程序只接受控制单、后续计划、局部复核和补充白模均已通过哈希核验的构件。它会把后续计划重新绑定到已冻结的 `resolved-audit`，并依据合同构件框和冻结掩膜重新计算，核对构件身份、区分对象、重绘区域、指令和掩膜摘要，防止通过改写计划扩大修改范围。源效果图和模型输出都必须是透明通道以外的 8 位 RGB PNG，避免转换时静默丢失透明度或高位深。

`redraw_option.region` 只是寻找上下文和核对覆盖范围的归一化外框，不授予整块矩形的修改权。真正权限来自原镜头冻结掩膜：

- 洋红色目标掩膜是必须补足的构件像素。
- 目标是边界时，程序在目标外沿生成默认 4 像素宽的绿色边界带，用于保留收口和抗锯齿，带宽和像素数写入确认摘要。
- `allowed_mask = target_mask + boundary_band`，只有这部分像素能够进入最终图。
- 相邻区分构件的精确掩膜去掉与边界带重叠的部分后成为 `protected_mask`；相邻构件主体不能在本次作业中改写。

控制图由原始冻结白模按原机位绘制：洋红表示目标，其他固定颜色逐一表示相邻区分构件，绿色表示边界带。一次 ImageGen 作业绑定三张参考附件，加上作为主输入的原白模：当前效果图、原镜头控制图、补充白模。补充白模的精确边界图仍保存在补正目录并校验哈希，但不再作为第四张参考发送，避免超过本机适配器的三张参考上限。控制图只说明权限，其颜色和描边不得被画进装修效果图；补充白模只用于理解构造，原白模仍是相机、透视、画幅和几何基准。每镜独占创建补正目录，已有输出或尝试目录时拒绝再次生成，不自动重试。

模型返回值不能直接成为交付图。程序先把生成图等比缩放到原效果图尺寸，再把冻结权限掩膜按最近邻映射到该尺寸，只允许 `allowed_mask` 内像素进入最终 PNG。硬权限不放宽、不羽化到边界带外；权限外像素在合成后和 PNG 编码回读后都逐像素核对，差异必须为 0。允许区至少有一个像素发生改变，否则记为无修改。

同时执行确定性构造检查，不以视觉模型的“确认”替代像素证据：

- 最终图在权限外差异必须为 0。
- 允许区必须有明显变化。
- 把目标掩膜向内收缩，避开目标自身轮廓和掩膜边界；在目标内部寻找相对源图新增、连续且达到阈值的 Sobel 强边。至少要有 16 个强边像素、12 个同一连通分量内的连续像素，新增连续分量本身也至少要有 12 个像素，不能用旧边承担连续性后只追加一个噪点。只改变亮度、纯色覆盖、低对比纹理或彼此孤立的散点不算新增构造边。
- 原始模型输出在权限外的改动数单独记录，用于追溯模型是否试图扩大修改，不以裁切后的零差异掩盖原始行为。

构造检查失败时仍保留原始模型输出、最终裁切图和完整数值，便于追查，但清单写入 `structural_check.pass=false`，状态为 `insufficient_structural_evidence`。`audit` 和 `resolve` 会重新读取冻结权限、控制图和图像并重算，不信任清单里的布尔值；同时核对计划、resolved audit、合同、补拍白模、补拍证据、补拍复核、作业、回执和原始输出的摘要，以及作业里的提示词、三张参考、权限绑定和回执与原始输出的对应关系，并把最终图重算为同一权限掩膜裁切结果。失败会把目标强制降为 `visible=unknown`、`status=unknown`，整体不能签发接受回执，即使视觉局部复核回复 `confirmed` 也一样。旧的 `local-supplemental-correction-v1` 清单没有新确定性门禁，仍保留原文件不改写，但重新进入审计或签发流程时按未通过处理。

输出写入独立文件：

- `SHOT-local-corrected.png`：最终受控合成图，不覆盖原 `SHOT-result.png`。
- `SHOT-local-correction.json`：`local-supplemental-correction-v2`，记录原图、合同、后续计划、预检结果、权限与控制图摘要、确定性构造检查、授权、模型原始输出和最终合成图的 SHA-256。
- `local-corrections/SHOT/`：保存原始 ImageGen 输出、当前图、原镜头控制图、补充白模及边界图、四张权限掩膜、作业、事件和回执，用于追溯模型是否企图改动权限外内容。

随后在原目录用独立的 `local-corrected` 标签复审，不需要移动原审计：

```sh
python3 -m finish_control audit FOLDER DIGEST --shot SHOT \
  --projection /path/to/agent_projection_check \
  --image FOLDER/SHOT-local-corrected.png --label local-corrected
python3 -m finish_control resolve FOLDER DIGEST --shot SHOT \
  --projection /path/to/agent_projection_check \
  --crop-tool /path/to/agent_evidence_crop
```

上述步骤写入 `SHOT-local-corrected-audit.json`、`SHOT-local-corrected-resolved-audit.json` 和 `partial/SHOT-local-corrected/`，不会占用原来的 `SHOT-audit.json`、`SHOT-resolved-audit.json` 或原确认记录。局部修正图只能使用 `local-corrected` 标签审计，错误标成 `corrected` 或 `initial` 会在视觉复核前被拒绝。`resolve` 核对局部修正清单后显式选择新图审计，不假定文件名一定是原图或自动纠错图。局部修正主审只记录阶段结果，不签发最终接受回执；`resolve` 对本轮局部修正目标强制再做独立局部复核，即使主审已经写为 `matched`，也不会跳过。只有整体门禁通过、本次目标构件最终为 `visible=yes` 且 `status=matched`，并且本次局部复核回复明确为 `present=confirmed` 时，才写 `SHOT-local-corrected-resolved-accepted.json`；目标仍是 `unknown` 或 `contradicted` 时不签发接受回执。其他镜头的原图、审计和确认记录不改写。

纯离线复验使用现有冻结图、掩膜和原始 ImageGen 输出，不调用模型、不写效果图，并在前后对保护目录做文件哈希快照：

```sh
python3 -m finish_local_offline FOLDER NEW_REPORT_DIR \
  --shot SHOT1 --shot SHOT2 \
  --case SHOT1:COMPONENT1 --protect FROZEN_TREE
```

报告逐镜区分 `blocked_original_view_insufficient`、可编辑目标与 `not_applicable_no_local_edit_case`。对存在旧原始 ImageGen 输出的目标，程序同时记录当前后续计划源图与历史清单源图的名称、摘要和是否一致，以历史清单实际使用的源图为基准，在内存中按新权限裁切并运行构造检查，再单独统计旧交付图超出新权限的像素数；诊断合成图只记录哈希，不落盘。输出目录在创建前按文件系统真实目录身份检查，落入保护目录的大小写路径别名也会被拒绝。命令返回 `imagegen_calls=0`、`vision_model_calls=0`、`effect_images_written=0` 和 `original_trees_unchanged=true` 后才可用于本轮验收。
