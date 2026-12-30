# 三维材质工程预览

在 service 目录运行。输入文件使用同一层的白模 OBJ 和冻结相机。输出目录必须已存在且为空。

```sh
go build -mod=readonly -o /tmp/agent_material_render ./cmd/agent_material_render
mkdir -p /tmp/room-material
/tmp/agent_material_render -out-dir /tmp/room-material < request.json
```

请求沿用 `agent_whitebox_semantics` 的 JSON。字段 `obj` 是本机白模文件路径，`scale` 单位为米/图纸像素。每个 `components` 项提供 `index`、`kind` 和可选的 `finish_id`，后者对应 `agent_room_review/finish_control.py` 中的装修台账。零索引的虚拟边界不产生表面。程序按 OBJ 组号检查非零索引和类型。未指定材质的墙体默认象牙白，未知对象使用中性色。新增材质需要同步映射并回归，遇到未支持的材质会停止。

每个 `shots` 项提供 `id`、`camera` 和可选的 `floor_finish`。建议在整层请求中传入 `floor_regions` 数组。每项 `polygon` 是以图纸像素为单位的坐标对数组，`finish_id` 是地面材质。程序把命中的地面反投影至同一张图纸，优先使用首个命中的分区。分区之外优先使用楼板指定材质，再使用当镜地面材质。跨镜一致性依赖相同楼层使用同一组材质和分区。

每镜输出五张 960×720 PNG，文件名为镜号加下表后缀。标准输出按镜头顺序返回 JSON 数组，含尺寸、有效材质编号表 `materials`、背景像素数和通道约定。

| 后缀 | 编码与含义 |
|---|---|
| `__base.png` | RGB 材质工程预览，世界坐标纹理、定向漫反射和接触阴影 |
| `__depth.png` | 16 位灰度，相机前向深度，单位毫米 |
| `__normal.png` | RGB，朝向观察者的世界法线，按 `(n+1)×127.5` 四舍五入。X 向图纸右方，Y 向图纸下方，Z 向上 |
| `__instance.png` | 16 位灰度，OBJ 原始物理索引，同一构件跨镜一致 |
| `__material.png` | 16 位灰度，表面材质编号。混合材质构件允许多个编号 |

五张图共用同一条像素中心射线。背景在法线图为纯黑，在三个灰度通道为零。程序拒绝编号或可见深度超出 16 位范围的数据。批次出错时删除本次创建的文件，保留调用前已有的数据。

本工具使用白模已有三角面。窗玻璃以浅色表达，混合材质按既有白模构造分类，未建模的柜门、门扇、顶棚等不会增加几何。预览用于核对结构、材质范围及后续增强权限，无法证明真实尺寸、照度、装修效果或现场一致性。全程本机运行，无生图服务调用。
