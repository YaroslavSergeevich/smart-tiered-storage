-- $1 и $2 — ёмкости SSD и HDD в байтах из конфигурации.
WITH default_settings AS (
    INSERT INTO settings (key, value) VALUES
        ('max_file_size_bytes', '1073741824'),
        ('trash_retention_days', '30'),
        ('orphan_object_grace_hours', '24'),
        ('cleanup_interval_days', '1'),
        ('action_log_retention_days', '0'),
        ('migration_usage_period_days', '30'),
        ('migration_weight_recency', '0.5'),
        ('migration_weight_priority', '0.3'),
        ('migration_weight_size', '0.2'),
        ('migration_interval_days', '7')
    ON CONFLICT (key) DO NOTHING
)
INSERT INTO storages (storage_id, name, type, capacity_bytes) VALUES
    ('00000000-0000-4000-8000-000000000001', 'SSD', 'SSD', $1::bigint),
    ('00000000-0000-4000-8000-000000000002', 'HDD', 'HDD', $2::bigint)
ON CONFLICT (storage_id) DO NOTHING;
