-- 只读。可在增加冻结列前执行。仅供受控对账，输出不得进入应用日志或交付附件。
-- 未匹配、归属不一致、金额冲突、缺少渠道凭据的行，均需单独调查。
SELECT o.id AS order_id, o.order_no, o.user_id, a.id AS application_id, a.status AS review_status,
       o.pay_channel, o.amount_fen, o.amount AS legacy_amount, o.xpay_refund_id, o.xpay_refund_wx_id,
       CASE WHEN a.id IS NULL THEN 'unmatched'
            WHEN COALESCE(o.xpay_refund_id,'')='' AND COALESCE(o.xpay_refund_wx_id,'')='' THEN 'missing_receipt'
            WHEN COALESCE(NULLIF(o.amount_fen,0),o.amount*100,0)<=0 THEN 'invalid_amount'
            ELSE 'check_provider_evidence' END AS action
FROM user_orders o
LEFT JOIN certification_applications a
  ON a.user_id=o.user_id AND BINARY o.description=BINARY CONCAT('certification:',a.id)
WHERE o.type='certification' AND o.status='refunded'
ORDER BY o.id;
