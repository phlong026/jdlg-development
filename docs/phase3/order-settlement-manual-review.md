# 待资金核对充值单后台处理说明

`user_orders.settlement_version=4` 表示历史充值的结算证据不完整，必须由运营人工核对。该标记独立于订单 `status`；即使历史订单已是 `success`，也仍属于“待资金核对”。

后台处理路径：

1. 在订单中心打开“仅看异常单”，找到带“待资金核对”标记的充值单。
2. 查看订单详情中的订单状态、资金视图、微信实付证据和关联推送。
3. 点击“转资金核对工单”。同一订单已有未关闭工单时会返回原工单，不重复创建。
4. 在工单填写处理备注，记录核对依据和结论，然后按现有流程关闭工单。

关闭工单会保留处理备注、状态和关闭时间。若还需退款，先核对下方的主动退款条件，再由运营从订单中心发起。

## 代币充值的核对依据

打开订单详情查看对应商户订单号的微信推送。服务会保存通过验签与解密的 `xpay_coin_pay_notify`，按下单时冻结的微信用户、正式或沙箱环境和代币数量核对，再一次写入余额、流水、适用会员与订单终态。暂时写入失败时，微信重推、用户再次确认和后台补偿都可以使用同一份回执。若回执与订单记录的数量或环境存在冲突，可通过“待资金核对”处理并保留原始凭证。

尚未收到代币支付回执的订单会继续显示处理中。逐单核对需要原始支付凭证，用户的代币总余额不足以证明某一笔充值。现金订单可使用渠道查单作为补充。历史订单缺少下单环境时，混用正式与沙箱的环境需要人工核对。 [腾讯云开发虚拟支付指南](https://docs.cloudbase.net/en/integration/wechat-virtual-pay)

## 后台对已到账充值主动退款

在订单中心打开“退款”可以先看微信实付可退金额、将预扣的灵石和该笔充值授予的会员。当前支持整笔退回普通现金充值，且本地已核实到账流水（结算版本 1 或 2）。若支付来自 iOS，应由付款人在 App Store 申请。部分已退、缺原始支付环境、剩余可退金额与实付不一致的订单由运营核对原凭证。微信的代币消费冲正另有接口。[微信原单查询](https://developers.weixin.qq.com/miniprogram/dev/server/API/VirtualPayment/api_query_order.html) · [微信发起退款](https://developers.weixin.qq.com/miniprogram/dev/server/API/VirtualPayment/api_refund_order.html)

| 管理接口（相对 `/virtualpay`） | 行为 |
| --- | --- |
| `GET /orders/:id/refund-preview` | 实时核验原现金支付。返回 `amount_fen`（人民币分）、`stones_to_deduct`（灵石）、余额及会员影响。上一笔申请已明确失败时，还会返回 `previous_refund_id`。 |
| `POST /orders/:id/refund` | 使用 `reason` 并可带预览的 `expected_refund_fee_fen`。重新申请须带最新预览的 `previous_refund_id`。返回 `out_refund_no`、`refund_fee_fen`（人民币分）、`refund_amount`（预扣灵石）、`request_status`、订单状态和处理说明。重复点击返回同一笔申请。 |
| `POST /orders/:id/verify-refund` | 查询原支付单及本地退款记录，展示 `settled`、`message`、`out_refund_no`、`can_retry`。微信明确允许稍后重试时，运营确认后可向退款接口发送 `retry_original=true` 和 `expected_refund_id`，重发原参数。 |
| `POST /xpay-logs/:id/replay` | 恢复本地结算时使用已验签的原始退款回执。成功回执先锁定，再结算本单会员和退款状态。 |

微信受理后，订单保持“退款中”。网络超时时请按原退款号核对。收到金额、付款人和单号相符的成功回执后，本地结算完成才显示“已退款”。若已核实成功但本地暂时写入失败，可重放推送日志中的成功回执。确认失败或明确拒绝时，对应预扣只返还一次。 [微信退款推送字段](https://developers.weixin.qq.com/miniprogram/dev/platform-capabilities/business-capabilities/virtual-payment.html)
