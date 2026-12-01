# 装修预算公开快照 API

装修预算沿用建房预算的主动公开机制：只有已登录且未被封禁的账号可以创建固定快照；快照公开读取，有效期 30 天，可由创建者撤销，并与建房快照共用每分钟创建限额和有效快照上限。

## 创建装修快照

`POST /api/v1/miniprogram/ai/renovation-cost/shares`

- 使用现有小程序签名、Token 登录认证和封禁拦截。
- 请求体在认证前限制为 64 KiB；未知字段、第二段 JSON、非法数值和不平衡金额返回 `400`，超限返回 `413`。
- 返回 `{ report_id, expires_at }`。`report_id` 是 32 位随机公开标识。
- 原建房接口 `POST /api/v1/miniprogram/ai/cost/shares` 保持 v4 和 16 KiB 限制不变。

请求体为 v5 固定快照：

```json
{
  "version": 5,
  "quoteType": "renovation",
  "estimatedTotalCost": "8.59万元",
  "estimatedUnitCost": "954.22元/㎡",
  "totalLabel": "装修参考总价",
  "unitLabel": "参考单价",
  "basicInfo": [],
  "costBreakdown": [],
  "dynamicNotes": [],
  "renovation": {
    "pricingVersion": "renovation-final-v3",
    "quantityBasis": "estimated",
    "totalAmount": 85880,
    "spaces": []
  }
}
```

`basicInfo` 顺序固定为：所在地区、装修面积、房屋状态、楼层数、层高、面宽、进深、户型、室内风格、装修标准。只有所在地区携带 `fullWidth: true`。

`pricingVersion` 接受 `renovation-reference-v1`（历史参考量）、`renovation-dynamic-v2`（历史动态算量）及 `renovation-final-v3`（整单结算）和 `renovation-itemized-v3`（别墅分项定额）。创建时保留实际版本，读取旧快照时沿用当时的金额。除 v1 外的版本 都必须携带 `quantityBasis`，可选值为 `estimated`（按参数估算）、`measured`（按空间尺寸计算）和 `mixed`（空间尺寸中仍含柜体等估算项）。v1 省略该字段。逐间尺寸和门窗扣减原始数据只保存在账户报告中。

存在楼层/空间层高覆盖时，基础信息“层高”显示实际统一高度；高度不一致时显示“分层/空间设置”，不把全屋默认高度误作所有房间实测高度。

`costBreakdown` 顺序固定为：主材费、辅材费、人工费、管理费、设计费、税费。前三项合计等于空间工程基准；后三项分别只能为零或工程基准的 10%、4%、3.4% 四舍五入金额。v1 和 v2 的六项合计等于 `renovation.totalAmount`。v3 保留空间工程分项和费用的整元计价基数，服务端逐项核验后将六项计价基数合计一次乘以 0.95，结果精确到分。`renovation.totalAmount` 接受该结果，`estimatedTotalCost` 与 `estimatedUnitCost` 按该结果校验。

空间固定为 `bedroom`、`living`、`kitchen`、`bathroom`、`balcony`、`common`，依次展示卧室、客餐厅、厨房、卫生间、阳台、全屋公共。分组 ID/名称也使用服务端固定白名单。项目单位仅允许 `㎡`、`m`、`项`、`套`、`个`、`位`、`块`、`根`。最多 128 个项目；所有 ID 在同层级不可重复。排除项目保留工程量和单价，但必须为 `included: false` 且 `amount: 0`。

V3 继续使用同样的六个部位、六类费用及逐项取整规则。全屋公共增加 `stair`（楼梯工程）、`base`（基层工程）、`openings`（外窗工程），阳台增加 `door`（门窗）。单位「步」「扇」「樘」仅在 V3 开放。`dynamicNotes` 可携带界面内置的待确认项目、定额来源和水电承包方式提示。定额来源可为「定额：泉州自建别墅」或「定额：参照泉州自建别墅」，在原有报告摘要显示。用于后续复算的定额 ID 随私有输入保存在本地报告中。供货商整包总价如果计入报价，会体现在外窗分项金额。发布须先部署支持新说明的快照服务。

## 读取与撤销

- `GET /api/v1/miniprogram/ai/cost/shares/:report_id`：匿名读取 v4 或 v5 固定快照，不重新计价；响应不包含创建者信息。
- `DELETE /api/v1/miniprogram/ai/cost/shares/:report_id`：沿用原登录签名接口，仅创建者可撤销 v4 或 v5 快照。

公开追踪仍只使用 `costsnapshot:<report_id>` 和服务端快照版本。地区、户型、面积、价格及完整快照不会写入追踪元数据。
