-- +goose NO TRANSACTION

-- +goose Up
CREATE TABLE `deck` (
    `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `name` VARCHAR(255) NOT NULL,
    `source_text` LONGTEXT NOT NULL,
    `cover_oracle_id` CHAR(36) NULL,
    `commander_count` BIGINT UNSIGNED NOT NULL,
    `mainboard_count` BIGINT UNSIGNED NOT NULL,
    `sideboard_count` BIGINT UNSIGNED NOT NULL,
    `maybeboard_count` BIGINT UNSIGNED NOT NULL,
    `counted_total` BIGINT UNSIGNED NOT NULL,
    `color_w_count` BIGINT UNSIGNED NOT NULL,
    `color_u_count` BIGINT UNSIGNED NOT NULL,
    `color_b_count` BIGINT UNSIGNED NOT NULL,
    `color_r_count` BIGINT UNSIGNED NOT NULL,
    `color_g_count` BIGINT UNSIGNED NOT NULL,
    `color_c_count` BIGINT UNSIGNED NOT NULL,
    `created_at` DATETIME(6) NOT NULL,
    `updated_at` DATETIME(6) NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_deck_updated` (`updated_at`, `id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE `deck`;
