import { useRef, useState } from 'react';
import { ApiError } from '../api/client';
import { settingFields, validateSettings, type SettingErrors, type SettingKey, type SystemSettings } from '../api/settings';
import { useAdminData } from '../components/useAdminData';
import { useUnsavedChanges } from '../components/UnsavedChanges';
import { useSession } from '../context/Session';

export function Settings() {
  const { data, setData, error, retry } = useAdminData<SystemSettings>('/admin/settings');
  const { protectedRequest, notify } = useSession();
  const [draft, setDraft] = useState<SystemSettings>();
  const [errors, setErrors] = useState<SettingErrors>({});
  const [weightError, setWeightError] = useState('');
  const [busy, setBusy] = useState(false);
  const inFlight = useRef(false);
  const values = draft ?? data;
  const dirty = !!draft && settingFields.some(({ key }) => draft[key] !== data?.[key]);

  function discard() {
    setDraft(undefined);
    setErrors({});
    setWeightError('');
  }

  function change(key: SettingKey, value: string) {
    if (!values) return;
    setDraft({ ...values, [key]: value });
    setErrors((current) => ({ ...current, [key]: undefined }));
    setWeightError('');
  }

  async function save() {
    if (!values || !dirty || inFlight.current) return false;
    const validation = validateSettings(values);
    setErrors(validation.errors);
    setWeightError(validation.weightError);
    if (Object.keys(validation.errors).length || validation.weightError) return false;
    if (JSON.stringify(values).length > 16 * 1024) {
      notify('error', 'Набор настроек слишком велик. Сократите десятичные записи.');
      return false;
    }
    inFlight.current = true;
    setBusy(true);
    try {
      setData(await protectedRequest<SystemSettings>('/admin/settings', { method: 'PUT', body: values }));
      discard();
      notify('success', 'Настройки системы сохранены.');
      return true;
    } catch (error) {
      if (!(error instanceof ApiError && error.status === 401)) {
        notify('error', error instanceof Error ? error.message : 'Не удалось сохранить настройки системы.');
      }
      return false;
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }

  const { prompt } = useUnsavedChanges({ dirty, busy, save, discard });

  function renderField(field: (typeof settingFields)[number]) {
    const { key, label } = field;
    const unit = 'unit' in field ? field.unit : '';
    const issue = errors[key];
    return <label key={key} className="setting-field">
      <span>{label}{unit && <span className="setting-unit"> ({unit})</span>}</span>
      <input value={values?.[key] ?? ''} type="text" inputMode={unit ? 'numeric' : 'decimal'}
        maxLength={16384} autoComplete="off" aria-invalid={!!issue}
        aria-describedby={issue ? `error-${key}` : unit ? undefined : 'migration-weights-hint'}
        onChange={(event) => change(key, event.target.value)} />
      {issue && <span id={`error-${key}`} className="transfer-error" role="alert">{issue}</span>}
    </label>;
  }

  return <section className="system-settings" aria-labelledby="settings-title">
    <h1 id="settings-title">Настройки системы</h1>
    {!data && !error && <p role="status">Загружаем настройки…</p>}
    {error && <div className="catalog-feedback">
      <p className="transfer-error" role="alert">{error}</p>
      <button type="button" onClick={retry}>Повторить</button>
    </div>}
    {values && <form noValidate aria-busy={busy} onSubmit={(event) => { event.preventDefault(); void save(); }}>
      <fieldset className="settings-fields" disabled={busy}>
        <legend>Ограничения и сроки</legend>
        {settingFields.filter((field) => 'unit' in field).map(renderField)}
      </fieldset>
      <fieldset className="settings-fields" disabled={busy}>
        <legend>Веса миграции</legend>
        <p id="migration-weights-hint" className="settings-hint">Введите доли от 0 до 1 через точку. Их сумма должна быть равна 1.</p>
        {settingFields.filter((field) => !('unit' in field)).map(renderField)}
        {weightError && <p className="transfer-error settings-hint" role="alert">{weightError}</p>}
      </fieldset>
      <button className="primary" type="submit" disabled={busy || !dirty}>Сохранить</button>
      {busy && <p role="status">Сохраняем настройки…</p>}
    </form>}
    {prompt}
  </section>;
}
