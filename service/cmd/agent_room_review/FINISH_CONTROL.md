# 建筑构件语义控制、装修一致性与自动纠错

这是工作流二在冻结白模与联合镜头之后的可选出图门禁。它把“看起来像窗”与“物理上是外窗”分开，把同房间跨镜头的装修材料绑定到同一物理构件，并在成图后自动审查与最多一次定向纠错。实现与具体项目、坐标、房名无关；限制和实测结果随验收记录保存。

## 三维材质与可见面复核

使用同一整层网格、固定机位和世界坐标材质生成工程底图。先在 service 目录编译 `agent_whitebox_semantics`、`agent_material_render`、`agent_projection_check`、`agent_whitebox_capture` 四个同名命令，再从本目录运行下列离线流程。每个输出使用源目录之外的全新目录。

```sh
python3 -B -m finish_route "$SOURCE" "$ALL" "$SEMANTICS" "$MATERIAL"
python3 -B -m finish_control freeze "$SOURCE" "$PREPARED" --rooms "$ROOM_A" "$ROOM_B" \
  --count "$COUNT" --style "$STYLE" --semantic-tool "$SEMANTICS" --material-tool "$MATERIAL"
python3 -B -m finish_replay "$OLD" "$OLD_SHA" "$PREPARED" "$PREPARED_SHA" "$PROJECTION" "$REPLAY" \
  --capture-source "$SOURCE" --capture-tool "$CAPTURE"
```

- `finish_route` 保留全部存档机位，含失败的尝试。比较原主体投影与 OBJ 重投影的面积，容许 1 像素舍入差，不能让主体消失。逐像素比对可见构件掩膜与实例图。只有原联合摄影和上下文达标、没有未确认围护、原主体可辨且投影复现的房间才记为 `eligible`。图纸尺寸、构造含义与现场一致性需另验。
- `freeze` 输出 `finish-contract-v2`。可辨面记为 `identifiable`，近裁剪、单侧框边或缺少正面的面板记为 `fragment`，无投影主体记为 `unobservable`。只有实际相接的像素才算屏幕邻接。物理清单 `counts` 与可辨数量 `identifiable_counts` 分开。不可辨或未通过重投影的必需主体须重选机位。
- 指定 `--material-tool` 后，五个通道见 [材质工具](../agent_material_render/README.md)。额外的 `__detail.png` 只允许清单内可辨家具与指定设施的表面内部增强。保护轮廓、深度、材质及法线突变区域。两个入口对非必需构件采用相同的千分之一画面占比下限。墙、门窗和画面外始终无增强权限。
- `finish_replay` 用于带有冻结掩膜、审计及局部复核档案的历史批次。房间、顺序、风格、清单及相机须与新批次一致。两个 SHA 分别是原批次和新批次 `batch.json` 的摘要。复用旧视觉观察，重算轮廓、可见性和判定，按物理编号汇总多镜证据。可选的两个 `--capture-*` 参数须成对使用。优先列出其他镜头已有的可辨证据，仍缺证时才规划补充白模。三条命令均不调用视觉模型或生图服务，不签收，不覆盖原件。

核验时分开读取三个结果。`view_compatible` 表示主体与当前可见范围相容。`decision` 决定单镜是否放行，单侧门框即使模型报全数也须复核。`full_evidence` 还要求无片段、未知项或未核开口。其他镜头确认的构件可计入全屋清单，无法据此改变当前镜头判定。

只有另行确认生成时才运行下文的 `codex` 命令。材质批次各镜共用三维材质，附件固定为白模、材质底图和增强权限图，无需前一镜放行。保留原始候选，程序只从授权区内部取高频亮度，每个颜色通道最多改变 12 级。审计与局部核实只接受按冻结输入复算一致的 `-enhanced.png`。旧版整图纠错及局部重绘不能用于此模式，结构冲突应回到三维场景处理。省略 `--material-tool` 时沿用下文原有出图链路。已有批次和回执不迁移。

## 同机位写实试生成与前后对照

可在冻结联合摄影之后先排查设备正面遮挡。传入该批 `report.json` 已留档的 SHA-256（也可使用材质批次的 `review_sha256`）。不指定投影工具时只计算平面重叠。

```sh
python3 -B -m finish_studio inspect "$SOURCE" "$REVIEW_SHA" --semantic-tool "$SEMANTICS"
```

命令检查整层中由二维遮挡线生成的隔断。对有明确背向的柜体、衣柜、冰箱和通用电器，按白模的 26 毫米半厚度检查轴对齐的隔断与正面重叠的长度占比。启用投影时每次仅在临时网格中移除一条疑似遮挡线的面，按原机位复算设备正面像素。顶面、侧边不计入。数值增加表明这条线挡住了设备，不能据此判定现场一定没有隔断。斜线、已有实体轮廓的隔墙及朝向不明的物体不在此检查范围内。

`prepare` 也会在标准错误输出所选楼层的重叠提醒，不改写冻结网格、相机、提示词或装修清单。存在疑问时应回查平面与立面依据。诊断模型不能用作已确认的原始几何。

要单独评估整图的装修表现，可沿用上面的材质批次和同一份联合摄影报告。先在本机生成独立的三维参考。目录 `STUDIO` 和 `COMPARISON` 必须是尚不存在的新目录，放在输入之外。

```sh
STUDIO_SHA=$(python3 -B -m finish_studio prepare "$SOURCE" "$PREPARED" "$PREPARED_SHA" "$MATERIAL" "$STUDIO")
```

`prepare` 核对原始楼层网格、相机、白模、构件清单及五张工程图摘要。用同机位细化家具并计算整层遮挡和窗光，要求必需主体仍有可见重叠，检查静态构件之间的替换和同一静态表面的深度变化。新增三张图及三维差异统计见[材质工具](../agent_material_render/README.md)。`studio.json` 将作业绑定到原批次与工具。上述步骤不调用模型。

### 可选的整层构造纠错、家具朝向与共享软装

以下两条命令分别用于完整档案诊断和已冻结镜头的候选准备。程序只读取本机数据并写入新目录。需要原始配准图纸 PNG、楼层 OBJ、联合摄影报告和清单。省略 `--scene-semantic-tool` 仍走上一节的原路径。

```sh
python3 -B -m finish_scene "$SOURCE" "$REVIEW_SHA" "$SEMANTICS" "$MATERIAL" "$ARCHIVE_OUT"
STUDIO_SHA=$(python3 -B -m finish_studio prepare "$SOURCE" "$PREPARED" "$PREPARED_SHA" "$MATERIAL" "$STUDIO" --scene-semantic-tool "$SEMANTICS")
```

1. **构造推断**。整层归档机位均参与反证，选择部分镜头不会改变楼层。只处理没有独立厚度的推断隔断。要求同一房间的柜体正面连续覆盖候选线，图纸有交叉标记和单线证据，且没有墙、窗、门或其他实体穿越。每个柜体原来均看不到正面，独立去线后至少一镜露出 100 像素。任一条件不满足则保留原状并提示复核。仅在派生网格中去掉冗余面的三角形，未确认的实际墙体仍要查立面或现场资料。
2. **家具朝向**。根据图纸中椅凳轮廓的四边墨迹测量轴向，用同室唯一的配套脚凳消除方向歧义。检查旋转后的平面轮廓、墙厚、门窗边及已有桌下重叠。碰撞时成对撤销并重算，方向证据不足时保留旧摆法并标明原因。平面预检不证明真实产品的三维安装净距。
3. **共享布置**。同一物品仅布置一次，跨镜头使用相同的楼层、编号、宿主和坐标。提示词只引用这一镜可见的投影。各类承托面与额外通道见[渲染器说明](../agent_material_render/README.md)。
4. **最终复测**。`scene.json` 逐镜记录原网格、家具细化转向后、加软装后的像素数量。最后一组以最终网格单独投影的轮廓为分母。每个主体可辨认、至少占画面 0.15%、入画比例至少 88%、无遮挡比例至少 60%，且至少一件主体占画面 2%。软装遮挡主体超过 20%、洞口明显损失、恢复的正面再次受遮挡、可见的姿态冲突或上游未决边界均转复核。柜体侧面和单边门框只能作为局部证据。

新冻结的批次记录 `plan_pages` 图纸摘要。历史批次没有此字段时按当前清单核对并标记 `legacy_manifest`，建议另与原始留档图核对。整层诊断不会建立任何试生成或接受资格。选镜批次同时绑定源白模、派生白模、作业、台账和通道摘要。由于后续回执、对照按整批核验，只要一镜待复核就不启动该批生成。`ready` 只代表几何预检结果，不授予生成、交付或覆盖历史记录的权限。

### 家具细化后的遮挡复验

整层诊断把同一主体的独立投影与全场景逐像素比较。输出同时记录可见面积、入画比例、遮挡者编号与像素数。未命中网格的背景超过画面 30% 转复核。工程图与细化通道分开保留。

对已规划的同室机位，若主体入画至少 88% 但无遮挡比例低于 60%，`finish_scene` 尝试独立备选。冻结批次、跨室视点、涉及通道的镜头及原来就未通过规划的镜头均不自动改机位。原图、原记录及原统计保持不变。

1. 沿视线的前后左右平移 18、32、48 厘米，在中间距离加入四个斜向。保持朝向和俯仰，在原视角及加宽最多 10 度的范围内试算，视角上限 96 度，机高变化最多 15 厘米。移动途中的 24 厘米支撑方形须完整落在本室已知可站立区域内，扫过的范围不得碰撞既有构件。
2. 每镜最多 64 个候选，先检查所有主体、画幅和空白比例。在过线候选中优先保住原先不足主体的可见像素，再比较最弱主体的余量、位移与视角变化。原面积是否保住另记为 `preserves_target_pixels`。单纯缩小投影也能提高比例，须同时看两项。
3. 依次重验排名前三的候选，找到合格项即停。重新渲染、检查遮挡归因、验证原楼层投影，并重新检查隔断推断、门窗及软装。出现反证即排除。仅另存 `-alternative` 文件及原镜头下的 `reframe` 记录。尚有未验候选时报告 `review_budget_exhausted`。通过重验只代表找到备选机位，未决边界和上游待核状态仍保留，不进入生图队列。

### 整层选型与复验

使用前述 `SOURCE`、`PREPARED` 和匹配的工具路径。以下离线命令不会调用图像模型，输出目录必须尚不存在。

```sh
python3 -B -m finish_scene "$SOURCE" "$REVIEW_SHA" "$SEMANTICS" "$MATERIAL" "$ARCHIVE_OUT" --palette oak_mist
STUDIO_SHA=$(python3 -B -m finish_studio prepare "$SOURCE" "$PREPARED" "$PREPARED_SHA" "$MATERIAL" "$STUDIO" \
  --scene-semantic-tool "$SEMANTICS" --palette auto)
```

可用 `oak_mist`（白橡、米石、雾蓝）和 `walnut_sage`（胡桃、暖灰石、鼠尾草）。`auto` 需要冻结风格含一个明确的正向色板选择。无法识别、多种选择或识别出被排除的色板时拒绝准备。完整档案不带已冻结风格，请显式指定。色板模式下原文仅作选色依据，单件描述来自实际几何、色板和可见清单，避免把先前固定的圆桌或木色套到每个房间。其他自由文本意图尚须复查，不宜当作任意风格都能自动转换。省略色板沿用旧版。

选型按楼层和物理编号完成。`scene.json` 的 `floors[].collection` 记录资产、来源和色板。冻结镜头先测原主体，额外补测家具和柜体，单镜总计最多 64 个独立投影。入画不到 88%、可见不足 60%、柜门正面不足已见面积 10%、缺少独立投影或发生近裁剪时，提示词只保留局部表面。仅 `visible_assets` 内的程序造型可描述具体细节。

两条命令都支持追加 `--catalog "$PRODUCTS" --catalog-sha "$PRODUCTS_SHA"`。外部目录替代内置参考表。一个最小的本地目录可采用以下形式，摘要需换成实际文件的 SHA-256。

```json
[
  {"brand":"示例厂商","sku":"sample-1","profile":"dining_chair","dimensions_mm":[520,590,880],
   "source_url":"urn:studio:sample-1","mesh":"chair.obj","sha256":"<mesh sha256>","rights":"local-use"}
]
```

1. 目录最多 1 MiB、256 个条目，品牌与货号组合唯一。款式支持 `dining_chair`、`lounge_chair`、`ottoman`、`round_table`、`rectangular_table`、`desk`、`fridge`、`sofa`、`bench`、`bed`。无网格条目同时省略后三个字段。内置商品只有公开尺寸和来源链接，宽深偏差各不超过 10% 时提供占地参考。程序造型标记为 `procedural`，不能用作采购确认。
2. 网格限目录下单个普通文件，最大 2 MiB。支持[归一化 JSON 三角面](../agent_material_render/README.md)或三角化 OBJ。OBJ 以毫米存储，宽 X、深 Y、高 Z，背面在 Y 最小端。使用正索引和 `usemtl` 材质标识，在建模软件中先把每个面指定到对应角色。忽略纹理、法线引用和外部材质库，绝不加载外部文件。三维尺寸相符的实物网格优先。没有相符网格时保留程序资产，核实台账后决定是否继续。
3. 导入件为 `declared_mesh`，只记录操作者的授权声明。需先核对真实许可。`local-use` 仅供本地渲染，整批禁止派发。`imagegen-reference` 表示有权提交渲染参考，仍需单镜生成授权。不把货号、目录文件、原网格或来源网址附到生图请求。

完成单镜授权、生成和原件核验后，在原本机执行离线复核。没有旧批次时省略全部可选参数。旧批次必须匹配同一冻结镜头。第三套独立校准白模配合旧批次使用。

```sh
python3 -B -m finish_delivery "$SOURCE" "$PREPARED" "$PREPARED_SHA" "$STUDIO" "$STUDIO_SHA" \
  "$PROJECTION" "$DELIVERY_OUT" --before "$OLD_STUDIO" --before-sha "$OLD_STUDIO_SHA" \
  --prior-scene "$PRIOR_SCENE" --prior-scene-sha "$PRIOR_SCENE_SHA"
```

输出 `report.json` 的 `native_review` 提醒原生图整幅走势、下降主体及不可测主体。可选的 `comparison/report.json` 保留原始对照。纠偏另取冻结主体、同编号原掩膜、完整入画且独立可见的家具交集。只允许试调单件家具内部构造线，具体阈值见[实例内纠偏](../agent_projection_check/README.md)。无明确证据保留原图。新候选还须在原工程图与所有必需掩膜上逐一不降。通过时只新增 `-aligned.png` 和复核记录，保留原生回执，不覆盖审批。未发生局部改动也可能存在明显偏差，所有候选均需独立目视复核。

### 单镜授权与核验

仅对获得生成授权的单个镜号执行下行命令。输入为该镜白模、同机位三维光照图和从可见构件与装修台账派生的提示词。使用本机 Codex 内置 ImageGen，需要可用的 Codex 登录环境。每镜只允许发起一次。超时或中断保留原始尝试，先核对事件与本机原件，不自动重发或切换供应商。

```sh
python3 -B -m finish_studio codex "$STUDIO" "$STUDIO_SHA" --execute-shot "$SHOT"
```

全部镜头完成后，在保留原生输出的同一环境中核验。最后一行同时需要上文 `finish_replay` 的历史报告、其对应的原批次及投影工具。以下命令不调用模型。

```sh
python3 -B -m finish_studio verify "$STUDIO" "$STUDIO_SHA"
python3 -B -m finish_comparison "$PREPARED" "$PREPARED_SHA" "$REPLAY/report.json" "$OLD" "$STUDIO" "$PROJECTION" "$COMPARISON" --studio-sha "$STUDIO_SHA"
```

- `verify` 回查原生生成事件、附件、独立会话、回执、原文件和 PNG 解码。清理本机 Codex 原件后无法重新证明来源。对照时以历史复核实际使用的版本为准，包括已选择的纠错图。存在 `studio.json` 时必须传入其摘要。普通目录的同名图只能作文件级诊断。
- `comparison/report.json`（目录名由 `COMPARISON` 决定）同时记录逐镜、可见构件和必需主体的数据。新旧图均以同一冻结白模或同一可见掩膜作参照，按参照锚点加权。全幅归一化，不裁切、不配准。画幅误差超过 1% 的镜头从 `same_aspect` 排除。缺少轮廓的条目单独列出，不按零分或通过计算。
- `before` 和 `after` 是邻域方向轮廓命中比例，`chance` 表示随机位置同方向命中的背景覆盖率，`lift` 是两者之差。变化以百分点报告。匹配可能来自相邻边缘，无法独立证明构件身份、门洞数、尺度或实际机位。
- 写实批次另存每镜 `studio_projection` 和汇总 `summary.studio_reference`。使用同一张新版三维参考分别测量旧图和新图。这张图参与了本轮生成，只能判断对参考的跟随程度。主结果 `summary.all` 始终沿用冻结白模，两种基准不混算。
- 整图 `-result.png` 仅为试生成候选。原工程批次的增强权限、签收条件和旧回执保持原样。整图试验不写接受回执，不进入自动交付。

### 两次原生试生成的同机位离线对照

两次试生成均源自同一个冻结批次时，可直接核对两套原生回执与原件。以下命令需要新的报告目录。可选的最后两个参数须成对使用，指定先前已存档的校准白模及其 `studio.json` 摘要。

```sh
python3 -B -m finish_studio_pair "$PREPARED" "$PREPARED_SHA" \
  "$BEFORE" "$BEFORE_SHA" "$AFTER" "$AFTER_SHA" "$PROJECTION" "$PAIR_OUT" \
  --prior-scene "$EARLIER" --prior-scene-sha "$EARLIER_SHA"
```

- 核对镜头、来源、合同、实体掩膜及各自摄像机。拒绝重复成图、必查主体缺失、校准白模整批重复及未通过场景预检的输入。每镜两张图使用相同全幅坐标与分母，方法与限制见[方向轮廓对照](../agent_projection_check/README.md)。
- `summary.all`、`components`、`required` 沿用原工程白模及冻结掩膜。`earlier_clay` 将两套图与同一套先前校准白模对照。`current_clay` 使用新一轮生图输入，只反映模型跟随程度。三个口径分列报告。
- 使用校准白模时要求冻结材质通道。由原构件掩膜逐像素核对原 16 位实例编号，再读取同编号在先前校准场景的可见部分，按原构件清单计算 `earlier_components`、`earlier_required`、`earlier_by_kind`。同一构件跨镜重复入镜按多次观察记录。新露出且原清单中没有的构件须另外核对。无可用轮廓不计分，需同时报告可测次数和总数。结果仅作诊断，不自动签收。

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

程序根据实际观察数量与清单重新计算门窗状态，按 `appearance` 核对开放边界，遗漏项保留为 `unknown`。阻断冲突优先判 `correct`。必需主体无法确认、开口只见片段、数量未知、有非阻断差异或未知比例超限时判 `review`。仅 `pass` 可以写接受回执。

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
