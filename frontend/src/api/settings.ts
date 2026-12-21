import type { Page, Tier } from './transfers';

export type Disk = {
  storage_id: string;
  name: string;
  type: Tier;
  available: boolean;
  is_enabled: boolean;
  capacity_bytes: string;
  used_bytes: string;
  free_bytes: string;
  fill_threshold_percent: number;
  fill_percent: number;
};

export type Disks = Page<Disk>;

export const maxBytes = 9223372036854775807n;
const maxDays = maxBytes / 86400000000000n;
const maxHours = maxBytes / 3600000000000n;

export const settingFields = [
  { key: 'max_file_size_bytes', label: 'Максимальный размер файла', unit: 'байт', max: maxBytes },
  { key: 'trash_retention_days', label: 'Срок хранения в корзине', unit: 'сутки', max: maxDays },
  { key: 'orphan_object_grace_hours', label: 'Выдержка объектов без ссылок', unit: 'часы', max: maxHours },
  { key: 'cleanup_interval_days', label: 'Интервал очистки', unit: 'сутки', max: maxDays },
  { key: 'action_log_retention_days', label: 'Срок хранения журнала', unit: 'сутки, 0 — бессрочно', max: maxDays, zero: true },
  { key: 'migration_usage_period_days', label: 'Период учёта использования', unit: 'сутки', max: maxDays },
  { key: 'migration_interval_days', label: 'Интервал миграции', unit: 'сутки', max: maxDays },
  { key: 'migration_weight_recency', label: 'Вес давности использования' },
  { key: 'migration_weight_priority', label: 'Вес приоритета' },
  { key: 'migration_weight_size', label: 'Вес размера' },
] as const;

export type SettingKey = (typeof settingFields)[number]['key'];
export type SystemSettings = Record<SettingKey, string>;
export type SettingErrors = Partial<Record<SettingKey, string>>;

export function integerInRange(value: string, min: bigint, max: bigint) {
  if (!value || /[^0-9]/.test(value)) return false;
  const number = BigInt(value);
  return number >= min && number <= max;
}

export function validateSettings(values: SystemSettings) {
  const errors: SettingErrors = {};
  const weights: { digits: bigint; scale: number }[] = [];
  for (const field of settingFields) {
    const value = values[field.key];
    if ('max' in field) {
      const min = 'zero' in field ? 0n : 1n;
      if (!integerInRange(value, min, field.max)) {
        errors[field.key] = `Введите целое число от ${min} до ${field.max}.`;
      }
      continue;
    }
    if (!/^(0|1|[0-9]+\.[0-9]+)$/.test(value) || /[^0-9.]/.test(value)) {
      errors[field.key] = 'Введите число от 0 до 1, используя точку.';
      continue;
    }
    const [whole, fraction = ''] = value.split('.');
    const digits = BigInt(whole + fraction);
    if (digits > 10n ** BigInt(fraction.length)) {
      errors[field.key] = 'Вес должен быть от 0 до 1.';
      continue;
    }
    weights.push({ digits, scale: fraction.length });
  }
  const scale = Math.max(0, ...weights.map((weight) => weight.scale));
  const total = weights.reduce((sum, weight) => sum + weight.digits * 10n ** BigInt(scale - weight.scale), 0n);
  const weightError = weights.length === 3 && total !== 10n ** BigInt(scale) ? 'Сумма весов должна быть равна 1.' : '';
  return { errors, weightError };
}
