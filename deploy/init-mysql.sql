-- ============================================================================
-- 序格项目排期 (PhaseGrid) · 阿里云 RDS MySQL 8.0 独立逻辑库与最小权限账号初始化脚本
-- 说明：在现有 Tokeny RDS MySQL 8.0 实例由高权限账号执行，与主库 `tokeny` 严格权限隔离。
-- ============================================================================

CREATE DATABASE IF NOT EXISTS `tokeny_phasegrid`
  CHARACTER SET utf8mb4
  COLLATE utf8mb4_unicode_ci;

-- 请将 <REPLACE_WITH_STRONG_DB_PASSWORD> 替换为 32 位以上高强度随机口令，
-- 并建议将 '%' 收敛为专属生态应用 ECS 所在 VPC 私网网段（例如 '172.16.%' 或 '10.%'）。
CREATE USER IF NOT EXISTS 'phasegrid_app'@'%'
  IDENTIFIED BY '<REPLACE_WITH_STRONG_DB_PASSWORD>';

-- 仅授予 tokeny_phasegrid 单库最小业务读写与自动建表迁移权限，严禁授予 tokeny 主库任何权限
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX, REFERENCES
  ON `tokeny_phasegrid`.* TO 'phasegrid_app'@'%';

FLUSH PRIVILEGES;
