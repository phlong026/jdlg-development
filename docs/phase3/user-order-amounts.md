# 小程序订单金额

`GET /api/v1/miniprogram/user/orders/summary` 继续返回原有订单数和金额字段，并增加 `total_stones`、`month_stones`。两项灵石汇总分别统计全部与本月可见订单金额的绝对值。

`POST /api/v1/miniprogram/user/orders` 与 `GET /api/v1/miniprogram/user/orders/:id` 增加 `amount_stones`。充值、消费和提现使用订单实际记录的灵石数量，保留方向。现金支付的认证费按配置的 `VIRTUAL_PAY_COIN_RATIO` 折算灵石等值，用于订单管理展示，计算优先使用原始分金额。旧认证订单没有分金额时使用历史订单元金额。

订单管理列表和详情使用灵石数，支付与对账仍使用各自原始金额字段。
