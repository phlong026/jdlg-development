-- 仅在支付证据列、认证冻结列均已就绪的副本执行。参数为上一页最后一个订单 ID，首传 0。
-- 不返回原始回调、付款身份或渠道单号。异常须逐笔人工查证，不能根据旧 processed 推断退款结果。
SELECT o.id,
       o.pay_channel='virtualpay' AND (o.xpay_env IS NULL OR o.xpay_env NOT IN (0,1)) AS missing_env,
       o.status='refunded' AND COALESCE(o.xpay_refund_id,'')='' AND COALESCE(o.xpay_refund_wx_id,'')='' AS missing_receipt,
       EXISTS(SELECT 1 FROM xpay_message_logs l
              WHERE l.out_trade_no=o.order_no AND l.event='xpay_refund_notify'
                AND l.processed=1 AND l.pinned_success=0) AS unpinned_notice,
       o.status='refunded' AND NOT EXISTS(
           SELECT 1 FROM certification_applications a
           WHERE a.user_id=o.user_id AND BINARY o.description=BINARY CONCAT('certification:',a.id)
             AND a.refund_review=1) AS unreviewed_refund
FROM user_orders o
WHERE o.type='certification' AND o.id>?
HAVING missing_env OR missing_receipt OR unpinned_notice OR unreviewed_refund
ORDER BY o.id LIMIT 500;
