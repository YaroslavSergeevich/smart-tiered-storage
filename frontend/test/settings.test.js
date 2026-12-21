import assert from 'node:assert/strict';
import { test } from 'node:test';
import { integerInRange, maxBytes, validateSettings } from '../src/api/settings.ts';

const values = {
  max_file_size_bytes: '1073741824', trash_retention_days: '30', orphan_object_grace_hours: '24',
  cleanup_interval_days: '1', action_log_retention_days: '0', migration_usage_period_days: '30',
  migration_interval_days: '7', migration_weight_recency: '0.1', migration_weight_priority: '0.2',
  migration_weight_size: '0.700000000000000000',
};

test('десятичные веса складываются точно без нормализации', () => {
  assert.deepEqual(validateSettings(values), { errors: {}, weightError: '' });
  assert.match(validateSettings({ ...values, migration_weight_size: '0.6999999999999999' }).weightError, /равна 1/);
  for (const input of ['0,7', '.7', '7e-1', '0.7\n', '-1', '1.1']) {
    assert.ok(validateSettings({ ...values, migration_weight_size: input }).errors.migration_weight_size);
  }
});

test('целые границы проверяются для байтов, процентов и длительностей', () => {
  assert.equal(integerInRange(String(maxBytes), 1n, maxBytes), true);
  assert.equal(integerInRange(String(maxBytes + 1n), 1n, maxBytes), false);
  for (const input of ['0', '+1', '1\n', '1.0', '101']) assert.equal(integerInRange(input, 1n, 100n), false);
  assert.equal(integerInRange('100', 1n, 100n), true);
  const invalid = validateSettings({ ...values, cleanup_interval_days: '0', orphan_object_grace_hours: '2562048',
    migration_usage_period_days: '1.5', trash_retention_days: '106752' });
  assert.deepEqual(Object.keys(invalid.errors), [
    'trash_retention_days', 'orphan_object_grace_hours', 'cleanup_interval_days', 'migration_usage_period_days',
  ]);
});
