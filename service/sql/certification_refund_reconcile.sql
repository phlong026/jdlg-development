-- 仅安装存储过程。必须先查渠道原始凭据，核对付款人、归属、整单金额和退款成功状态。
-- 在停写窗口中用单独连接逐笔传入核对过的值。本过程不改原单、审批、名片可见性或其他资格。
DROP PROCEDURE IF EXISTS sp_reconcile_certification_refund;
DELIMITER $$
CREATE PROCEDURE sp_reconcile_certification_refund(
    IN p_user BIGINT UNSIGNED, IN p_app BIGINT UNSIGNED, IN p_number VARCHAR(64),
    IN p_fen BIGINT, IN p_cash BIGINT, IN p_coupon BIGINT, IN p_ref VARCHAR(128))
SQL SECURITY INVOKER
BEGIN
    DECLARE v_user, v_order BIGINT UNSIGNED DEFAULT NULL;
    DECLARE v_frozen TINYINT DEFAULT NULL;
    DECLARE v_tickets, v_all_tickets BIGINT DEFAULT 0;
    DECLARE EXIT HANDLER FOR SQLEXCEPTION
    BEGIN
        ROLLBACK;
        RESIGNAL;
    END;

    SET TRANSACTION ISOLATION LEVEL READ COMMITTED;
    START TRANSACTION;
    IF COALESCE(p_user,0)=0 OR COALESCE(p_app,0)=0 OR COALESCE(p_fen,0)<=0
      OR p_cash IS NULL OR p_cash<0 OR p_cash>p_fen
      OR p_coupon IS NULL OR p_coupon<0 OR p_coupon<>p_fen-p_cash
      OR COALESCE(TRIM(p_number),'')='' OR COALESCE(TRIM(p_ref),'')='' THEN
      SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Missing receipt evidence';
    END IF;
    SELECT id INTO v_user FROM users WHERE id=p_user FOR UPDATE;
    SELECT refund_review INTO v_frozen FROM certification_applications
        WHERE id=p_app AND user_id=p_user FOR UPDATE;
    SELECT id INTO v_order FROM user_orders
        WHERE user_id=p_user AND type='certification' AND status='refunded'
          AND order_no=p_number COLLATE utf8mb4_unicode_ci AND BINARY order_no=BINARY p_number
          AND BINARY description=BINARY CONCAT('certification:',p_app)
          AND COALESCE(NULLIF(amount_fen,0),amount*100)=p_fen
          AND (pay_channel='wechatpay' OR (pay_channel='virtualpay' AND p_cash>0 AND xpay_env IN (0,1)))
          AND (BINARY xpay_refund_id=BINARY p_ref OR BINARY xpay_refund_wx_id=BINARY p_ref)
        FOR UPDATE;
    IF v_user IS NULL OR v_frozen IS NULL OR v_order IS NULL THEN
      SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Receipt does not match order and application';
    END IF;
    IF EXISTS (SELECT 1 FROM user_orders
         WHERE user_id=p_user AND type='certification' AND description=CONCAT('certification:',p_app)
           AND id<>v_order AND status IN ('success','delivering','payment_review','refunded')) THEN
      SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Multiple payments require manual reconciliation';
    END IF;
    SELECT COUNT(*) INTO v_all_tickets FROM support_tickets
        WHERE source_type='external_refund' AND source_id=p_number COLLATE utf8mb4_unicode_ci
          AND type='certification' AND created_by IN ('system:external_refund','system:historical_refund');
    SELECT COUNT(*) INTO v_tickets FROM support_tickets
        WHERE user_id=p_user AND source_type='external_refund' AND BINARY source_id=BINARY p_number
          AND type='certification' AND created_by IN ('system:external_refund','system:historical_refund')
          AND JSON_UNQUOTE(JSON_EXTRACT(source_payload,'$.application_id'))=CAST(p_app AS CHAR)
          AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(source_payload,'$.order_fee_fen')),
                       JSON_UNQUOTE(JSON_EXTRACT(source_payload,'$.refund_fee_fen')))=CAST(p_fen AS CHAR)
          AND JSON_TYPE(JSON_EXTRACT(source_payload,'$.refund_fee_fen'))='INTEGER'
          AND JSON_EXTRACT(source_payload,'$.refund_fee_fen')=p_cash
          AND (JSON_EXTRACT(source_payload,'$.coupon_fee_fen') IS NULL OR JSON_TYPE(JSON_EXTRACT(source_payload,'$.coupon_fee_fen'))='INTEGER')
          AND COALESCE(JSON_EXTRACT(source_payload,'$.coupon_fee_fen'),0)=p_coupon;
    IF v_all_tickets<>v_tickets OR v_tickets>1 OR (v_tickets=1 AND v_frozen=0) THEN
      SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Conflicting refund review records';
    END IF;
    IF v_frozen=0 THEN
      UPDATE certification_applications SET refund_review=1,updated_at=NOW()
          WHERE id=p_app AND user_id=p_user AND refund_review=0;
      IF ROW_COUNT()<>1 THEN
        SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Certification changed during reconciliation';
      END IF;
    END IF;
    IF v_tickets=0 THEN
      INSERT INTO support_tickets(user_id,type,source_type,source_id,title,content,priority,status,created_by,source_payload)
      VALUES(p_user,'certification','external_refund',p_number,'历史认证费已退款，请复核资格',
             '原资格已冻结，原审批保留。请在认证管理核对原单并结案。','high','open','system:historical_refund',
             JSON_OBJECT('order_no',p_number,'application_id',p_app,'order_fee_fen',p_fen,
                         'refund_fee_fen',p_cash,'coupon_fee_fen',p_coupon,'operator',CURRENT_USER()));
    END IF;
    UPDATE users SET can_withdraw=EXISTS(
        SELECT 1 FROM certification_applications a WHERE a.user_id=p_user AND a.status='approved'
          AND a.aliyun_passed=1 AND a.refund_review=0
          AND NOT EXISTS(SELECT 1 FROM user_orders o WHERE o.user_id=a.user_id AND o.type='certification'
            AND o.status='refunded' AND o.description=CONCAT('certification:',a.id))
    ) WHERE id=p_user;
    COMMIT;
END$$
DELIMITER ;
