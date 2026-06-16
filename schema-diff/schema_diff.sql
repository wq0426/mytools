-- ============================================
-- 数据库结构同步变更文件
-- 生成时间: 2026-06-16 11:26:56
-- 源(最新结构): 本地 kaoshi 数据库
-- 目标(待同步): schema.sql (服务器)
-- 说明: 执行此文件可将服务器数据库结构同步到最新
-- ⚠️  执行前请先备份数据库
-- ============================================

-- 变更摘要: 新增表 3 个, 修改表 1 个

-- [新增表] admins 在 schema.sql(服务器) 中不存在
CREATE TABLE IF NOT EXISTS `admins` (
  `id` int NOT NULL AUTO_INCREMENT,
  `username` varchar(50) NOT NULL,
  `password` varchar(255) NOT NULL DEFAULT '',
  `nickname` varchar(50) NOT NULL DEFAULT '',
  `created_at` datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `username` (`username`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- [新增表] examinee_sessions 在 schema.sql(服务器) 中不存在
CREATE TABLE IF NOT EXISTS `examinee_sessions` (
  `id` int NOT NULL AUTO_INCREMENT,
  `zkzh` varchar(100) NOT NULL COMMENT '准考证号',
  `exam_id` int NOT NULL COMMENT '考试ID',
  `machine_number` int NOT NULL DEFAULT '0' COMMENT '机位号',
  `seat_number` int NOT NULL DEFAULT '0' COMMENT '座位号',
  `created_at` datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_exam` (`exam_id`),
  UNIQUE KEY `uk_zkzh_exam` (`zkzh`, `exam_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- [新增表] examinees 在 schema.sql(服务器) 中不存在
CREATE TABLE IF NOT EXISTS `examinees` (
  `id` int NOT NULL AUTO_INCREMENT,
  `zkzh` varchar(100) NOT NULL COMMENT '准考证号',
  `name` varchar(100) NOT NULL DEFAULT '' COMMENT '姓名',
  `id_card` varchar(100) NOT NULL DEFAULT '' COMMENT '证件号码',
  `created_at` datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_id_card` (`id_card`),
  KEY `idx_name` (`name`),
  UNIQUE KEY `uk_zkzh` (`zkzh`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- [变更表] questions
ALTER TABLE `questions`
  ADD COLUMN `reference_answer` mediumtext COMMENT '参考答案' AFTER `scoring_blocks`,
  ADD COLUMN `reference_blocks` mediumtext COMMENT '参考答案内容块JSON([{type:text/image,content/url}])' AFTER `reference_answer`,
  ADD COLUMN `scoring_blocks` mediumtext COMMENT '评分标准/参考答案内容块JSON([{type:text/image,content/url}])' AFTER `material_blocks`;

