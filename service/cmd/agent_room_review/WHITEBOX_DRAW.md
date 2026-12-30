# 工作流二 · 白模驱动效果图与自动对照

本地工具继承[联合摄影回放](JOINT.md)的整层几何、主体和镜头。只选择指定的整间通过、无待核围护和新构造冲突的房间。每张可交付白模生成一个任务，保留同一构件在多个镜头中的身份。默认无生图调用。本地试验不写线上会话、客户余额或方案册，不改变现有线上出图逻辑。

## 冻结与预检

从 service 运行。使用私有新目录，留存回执和原图。JOINT 指向 joint.py 的输出，STYLE 为项目统一的材质和设计意图。ROOM_A 等只用于选择房间。SHOTS 为用户授权的实际图片总数，须与分镜合计相符。冻结不需要历史图。选取的镜头承接既有的 960 × 720 白模基准。

```sh
set -eu
umask 077
RUN="$(mktemp -d)"
HOST=cmd/agent_room_review/whitebox_draw.py
JOBS="$RUN/jobs"
go build -mod=readonly -o "$RUN/projection" ./cmd/agent_projection_check
go build -mod=readonly -o "$RUN/adapter" ./cmd/agent_whitebox_draw
DIGEST="$(python3 -B "$HOST" freeze "$JOINT" "$JOBS" --rooms "$ROOM_A" "$ROOM_B" --count "$SHOTS" --style "$STYLE")"
python3 -B "$HOST" precheck "$JOBS" "$DIGEST" "$RUN/adapter"
```

预检仅核对参考图、提示词、供应商请求和摘要。预检输出的模型、尺寸和估价属于项目适配器，不能当作 Codex 的实际用量。冻结后保存 DIGEST，任务目录不重建。镜头编号、主体、相机、取景来源和文件摘要记录在 batch.json。输入的白模是唯一图像参考，不传 PDF、原效果图或客户联系方式。房间名与风格会进入提示词，须提前剔除私人信息。

## 明确执行一镜

使用已有 ChatGPT 登录的本机 Codex CLI。执行前须获得对应张数的授权。SHOT 取 batch.json 的镜头 id。每个镜头只执行一次下列命令，失败需先核实状态。

```sh
python3 -B "$HOST" codex "$JOBS" "$DIGEST" --execute-shot "$SHOT"
```

本入口使用 Codex CLI 的内置 ImageGen，依赖当前 CLI 支持 exec、图片输入、JSON 事件和原生生图。使用临时目录、只读沙箱，禁用 shell 和子任务，跳过用户自定义提供方配置，沿用已有 Codex 登录。没有外部生图回退。每次启动前独占写入 claim，启动一个进程，要求工具只出一张。完成后按同一线程核对一次 image_generation 调用、一张 PNG 和结果摘要。调用次数是事后校验，无法从客户端硬性约束模型内部行为。PNG 仅从 Codex 默认输出目录按线程取回，忽略自由文本中的其他路径。

- 超时、进程异常、重复素材或数量异常均保留占用记录。排查该镜 events.jsonl、线程对应的生成目录及回执，不自动重试。复制目录或另建任务不提供跨批次幂等保证。
- 单独获准使用现有生图供应商时才可启用[项目适配器](../agent_whitebox_draw/README.md)的实发选项。同目录同编号共用占用记录。不会由 Codex 自动转调。
- 输出保留原始分辨率和画幅变化标志，不通过裁图补救。图面内容以实际结果为准，文字要求不保证三维空间正确。

## 离线自动对照

CASE 保存原方案的 input.pdf 和 receipt.json。OLD 为按原回执编号保存的 PNG 文件目录，须用交付原件。程序逐个检查房间身份、旧图摘要和源 PDF，使用 pdftoppm 复现所选楼层，要求与冻结的白模图纸逐字节一致。保留新旧图和白模的独立摘要。同房多镜允许复用一张旧图，不能复用同一新图。

```sh
# 全自动像素对照，无需视觉读数
python3 -B "$HOST" contours "$JOBS" "$DIGEST" "$CASE" "$OLD" "$JOINT" "$RUN/projection" "$RUN/contours.json"
# 加入双份独立视觉读图
python3 -B "$HOST" blind "$JOBS" "$DIGEST" "$CASE" "$OLD" "$JOINT" "$RUN/blind"
# 两个角色分别完成 answers.json 后运行
python3 -B "$HOST" score "$JOBS" "$DIGEST" "$CASE" "$OLD" "$JOINT" "$RUN/blind" "$RUN/projection" "$RUN/score.json"
```

1. [轮廓度量](../agent_projection_check/README.md)比较全幅归一化的长边及方向。按 samples 加权，同时看机会命中率、分辨率和画幅变化。该项支持 PNG / JPEG。无法解码、样本不足或图片异常则停止该批汇总。不可把阴影或纹理恰好命中推断为建筑构件正确。
2. [视觉对照](SHOT_AUDIT.md)只给两名独立读图者各自的匿名题包。自动评分分别记录主体可见性、位置、依附面、同镜顺序、门窗数与纵深。汇报共同可判数、覆盖率和未知项。多镜通过相同物理编号核对共同参照和粗粒度材质。不能把同色视为同款，也不能用一镜未入画认定现场缺失。
3. 新旧不同机位只评估对指定投影的遵循度。旧图可能原本正确。白模中的未定轮廓、开口外景、柜高和材质假定仍需单列。新旧图不是同模型、同条件随机对照时，不将改善全部归因于白模。

停用本工具不会影响线上工作流。单元测试在当前目录运行 `python3 -B -m unittest`，在 service 运行 `go test -mod=readonly ./cmd/agent_projection_check ./cmd/agent_whitebox_draw ./component`。
