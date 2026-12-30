# 工作流二 · 原图白模与透视基准

这是 [分镜交付](DELIVERY.md) 之后、供应商绘制之前的本地几何诊断。读取现有交付请求和两份独立的原图答卷，重新运行实际 Agent 的交付规划。仅生成本地三角网格、轴测图、机位透视图和对照报告。这里不读取历史装修效果图，不申请出图、支付、上传或发布。白模没有替换现有生产绘图输入。

## 首次准备

使用现有 Go 工具链和 Python 3.9 以上标准库。在 service 目录运行。REQUEST 为传给 --delivery 的请求，LABELS 是房间编号到显示名的 JSON 对象，显示名须与请求里的 label_sha256 匹配。PAGES 为原 PNG 页图目录，按交付方案的 plan_id 加 .png 命名。

```sh
set -eu
umask 077
RUN="$(mktemp -d)"
TOOL="$RUN/agent_room_review"
HOST=cmd/agent_room_review/whitebox.py
go build -mod=readonly -o "$TOOL" ./cmd/agent_room_review
python3 -B "$HOST" prepare "$REQUEST" "$LABELS" "$PAGES" "$TOOL" "$RUN/readers"
```

在任何答卷产生之前，prepare 绑定交付请求、完整规划和 [whitebox-v1 指标](whitebox-v1.json)。禁止用预期分数回填答卷。两个独立读图任务只看各自的 packet.json 和原页。仅向各自目录写 answers.json，使用原始页像素，左上为原点，向右向下为正。每行均附可见依据及疑点。

### 建模读图 trace

一个房间的示意格式如下。span 按原图水平标注两条引线的横坐标和总长毫米填写。同页所有房间共享同一比例。没有可靠比例时先补原图，不以家具估算。

```json
{
  "role":"trace",
  "packet_sha256":"本目录 packet.json 文件的 SHA-256 小写十六进制",
  "pages":[{"page":"D2P7.png","span":[25,1025,8000],"note":"上侧总尺寸及引线"}],
  "rows":[{"id":"D2P7R3","cuts":[["window",100,40,200,40],["door",60,220,60,320]],
    "furniture":[["bed",230,94,430,320,"b"]],"note":"床头靠右墙，上窗左门。"}]
}
```

- cuts 是种类和两个端点，必须严格落在同一条轮廓边上，跨转角拆段，禁止重叠。door 为门洞，window 为窗，open 为通道或不建墙的分区线，unknown 为缺证据留空。仅在未开洞的部分挤出墙体。贴边柜需说明是柜前线还是真实开敞，禁止用室内物件遮住的空隙推测实体墙。
- furniture 是种类、外接矩形左上和右下、背面方向。a/b/c/d 依次对应图上、右、下、左，m 为中置。当前支持的[设施和家具](../../agent/whitebox/fixtures.go)包括柜体、卫浴、厨房、桌椅、床、洗烘、健身设备、柱和隔断。实际占地决定长宽，垂直外形仅为示意。只有同占地上下叠放才把烘干机抬高。

### 独立复测 survey

使用另一份原图读数，不复制建模轮廓。房间定位框仅供找房。按题包 kinds 顺序逐一给出物件中心。门窗取洞口中心，花洒取喷头，未知填 null。一个房间有同类多个对象时记录取的是哪一个，尤其区分入口与套卫门。开口须列全，不能只记目标点。

```json
{
  "role":"survey",
  "packet_sha256":"本角色题包的文件摘要",
  "pages":[{"page":"D2P7.png","span":[25,1025,8000],"note":"顶部尺寸线为 8000"}],
  "rows":[{"id":"D2P7R3","polygon":[[60,40],[460,40],[460,430],[60,430]],
    "points":[[330,207],[150,40]],"openings":[["window",100,40,200,40],["door",60,220,60,320]],
    "note":"右墙床，左侧中段入口，短边中部开窗。"}]
}
```

## 固定基准及回归

```sh
python3 -B "$HOST" freeze "$REQUEST" "$LABELS" "$RUN/readers" "$TOOL" "$RUN/baseline.json"
python3 -B "$HOST" run "$REQUEST" "$LABELS" "$RUN/readers" "$TOOL" "$RUN/baseline.json" "$RUN/first"
# 复测沿用同一份基准，用新目录保存结果
python3 -B "$HOST" run "$REQUEST" "$LABELS" "$RUN/readers" "$TOOL" "$RUN/baseline.json" "$RUN/second"
python3 -B "$HOST" compare "$RUN/first" "$RUN/second" "$RUN/delta.json"
```

首次冻结后保留私有题包、原图、请求和基准。compare 报告各项改善和回退的房间编号。换页图、改机位、换独立答卷或改变规则均需独立建基准。摘要用于检测意外错配，不能证明读图质量或真实性。宿主要求输入来自可信本地路径。请勿在公共目录或仓库发放用户图纸。

- index.html 逐间显示原图、独立复测与建模轮廓、机位视角、轴测图、透视及审核记录。OBJ 采用米制，Z 向上，Y 指向纸面上方，无屋顶。相机回执保留图纸坐标系，换算 OBJ 时 Y 取反。同一页房间保持共同原点，开放边界外未自动接入邻室，不能当作全楼封闭模型。
- --whitebox 通过标准输入接收原 delivery 和按交付顺序的 rooms，单批上限 1 MiB。读取绑定的 review_key、比例、切口和设施。命令逐行返回 [RoomWhiteModel](../../agent/room_whitebox.go)，含 OBJ、轴测 PNG、各机位 PNG、可见像素和相机参数。宿主仅在整批成功后发布目录，失败时弃用整次输出。hold 无相机，detail 仅供局部诊断。
- 基准假设墙高 2.9 米、墙厚 0.12 米、窗台高 0.85 米、视点高 1.5 米，镜头平视，水平视场角和站位来自已冻结的交付计划。隔挡按不透明处理，未提供施工高程、材质及楼层竖向关系。
- 核对三角面导出面积与原轮廓，再与外部复测轮廓计算交并比。平面通过须比例相对偏差不超过 1.5%，轮廓交并比至少 90%，所有目标绑定到实物且与复测点距离不超过 0.25 米，门窗同类型逐一匹配，两端各不超过 0.20 米。门窗按房间观测计数。柜前线、open 和 unknown 单独标为边界复查项。距离容差为读图诊断初值，不能推导施工精度。
- 透视使用真实三角面投影和逐像素深度比较。保留每个实例可见像素数。原机位未落入实体，且每个计划内目标至少占 960 × 720 画面的 0.05%（346 像素）才记入镜。目标部分可见就可能达标，完整外形、邻室连续性和设计美感仍需另核。同一房间全镜通过并且平面通过才计入整间，不能将局部或补拍计入。
- 对占屏很小的已计划目标，固定站位、水平朝向和视场角，另试算下俯 15°、30°、45°。不丢失原有可见目标，优先增加可见项，其次改善最小可见像素数。没有新增项时至少翻倍才展示备选。原图和原成绩始终保留。

## 验证与停用

```sh
go test -mod=readonly ./agent/... ./cmd/agent_room_review -run '^Test(RoomWhitebox|Mesh|Render|Project)'
(cd cmd/agent_room_review && python3 -B -m unittest)
```

不调用该离线入口即停止生成白模。没有新增数据库、服务配置或第三方包。

按图纸页合并房间、核对共享门窗和虚拟分区时，使用[整层白模与构件复核](FLOORBOX.md)。该入口保留单间报告及固定基准。
