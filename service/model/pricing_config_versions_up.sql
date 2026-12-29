CREATE TABLE IF NOT EXISTS pricing_config_versions (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  config_key VARCHAR(32) NOT NULL,
  old_value MEDIUMTEXT NULL COMMENT '修改前的配置，NULL 表示此前使用默认配置',
  new_value MEDIUMTEXT NOT NULL,
  operator VARCHAR(64) NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  KEY idx_config_revision (config_key,id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='充值档位与认证费修订记录';
