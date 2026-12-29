-- 仅新增列，保留原审核记录。旧库先执行只读预检，再由运维单独执行。
-- 已由 InitTable 添加时跳过本脚本。禁止在回退时删除保存冻结状态的列。
ALTER TABLE certification_applications
  ADD COLUMN refund_review TINYINT(1) NOT NULL DEFAULT 0 COMMENT '退款待人工核对，保留原审核决定';
