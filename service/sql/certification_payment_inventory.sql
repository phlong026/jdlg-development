-- 对照商户侧交易和退款明细。旧库和新库均可只读执行，按订单 ID 分页。
-- 参数为上一页最大 ID，第一页设为 0。未匹配、在途、退款与重复付款须查渠道原单。
SELECT o.id, o.order_no, o.user_id, a.id AS application_id, a.status AS audit_status,
       a.aliyun_passed, o.pay_channel, o.status AS local_order_status, o.amount_fen,
       o.amount AS legacy_amount, o.created_at, o.completed_at
FROM user_orders o
LEFT JOIN certification_applications a
  ON o.user_id=a.user_id AND BINARY o.description=BINARY CONCAT('certification:',a.id)
WHERE o.type='certification' AND o.id>?
ORDER BY o.id LIMIT 500;
