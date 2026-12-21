import { useEffect, useRef, useState } from 'react';
import { Link } from 'react-router';
import { fileSize } from '../api/catalog';
import { ApiError } from '../api/client';
import { integerInRange, maxBytes, type Disk, type Disks } from '../api/settings';
import { useAdminData } from '../components/useAdminData';
import { useUnsavedChanges } from '../components/UnsavedChanges';
import { useSession } from '../context/Session';

type Draft = {
  id: string;
  name: string;
  capacity: string;
  threshold: string;
  enabled: boolean;
};

const percent = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 2 });

export function Storages() {
  const { data, setData, error, retry } = useAdminData<Disks>('/admin/storages');
  const { protectedRequest, notify } = useSession();
  const [draft, setDraft] = useState<Draft>();
  const [issue, setIssue] = useState('');
  const [busy, setBusy] = useState(false);
  const inFlight = useRef(false);
  const migrationInFlight = useRef(false);
  const [sendingMigration, setSendingMigration] = useState(false);
  const [migrationSent, setMigrationSent] = useState(false);
  const nameInput = useRef<HTMLInputElement>(null);
  const returnFocus = useRef<string | undefined>(undefined);
  const original = data?.items.find((disk) => disk.storage_id === draft?.id);
  const dirty = !!draft && !!original && (draft.name !== original.name || draft.capacity !== original.capacity_bytes ||
    draft.threshold !== String(original.fill_threshold_percent) || draft.enabled !== original.is_enabled);

  function close() {
    returnFocus.current = draft?.id;
    setDraft(undefined);
    setIssue('');
  }

  function edit(disk: Disk) {
    returnFocus.current = undefined;
    setIssue('');
    setDraft({ id: disk.storage_id, name: disk.name, capacity: disk.capacity_bytes,
      threshold: String(disk.fill_threshold_percent), enabled: disk.is_enabled });
  }

  useEffect(() => {
    const frame = requestAnimationFrame(() => {
      if (draft?.id) nameInput.current?.focus();
      else if (returnFocus.current && document.activeElement === document.body) {
        document.getElementById(`edit-storage-${returnFocus.current}`)?.focus();
      }
    });
    return () => cancelAnimationFrame(frame);
  }, [draft?.id]);

  async function save() {
    if (!draft || !original || !data || !dirty || inFlight.current) return false;
    const body: Record<string, string | number | boolean> = {};
    const name = draft.name.trim();
    if (!name || /\p{Cc}/u.test(name)) {
      setIssue('Укажите непустое имя хранилища без управляющих символов.');
      return false;
    }
    if (name !== original.name) body.name = name;
    if (draft.capacity !== original.capacity_bytes) {
      if (!integerInRange(draft.capacity, 1n, maxBytes)) {
        setIssue(`Введите ёмкость в байтах от 1 до ${maxBytes}.`);
        return false;
      }
      if (BigInt(draft.capacity) < BigInt(original.used_bytes)) {
        setIssue('Ёмкость не может быть меньше занятого объёма.');
        return false;
      }
      body.capacity_bytes = draft.capacity;
    }
    if (draft.threshold !== String(original.fill_threshold_percent)) {
      if (!integerInRange(draft.threshold, 1n, 100n)) {
        setIssue('Введите целый порог от 1 до 100 процентов.');
        return false;
      }
      body.fill_threshold_percent = Number(draft.threshold);
    }
    if (draft.enabled !== original.is_enabled) body.is_enabled = draft.enabled;
    if (new TextEncoder().encode(JSON.stringify(body)).length > 16 * 1024) {
      setIssue('Имя хранилища слишком длинное.');
      return false;
    }
    if (!Object.keys(body).length) {
      close();
      return true;
    }
    inFlight.current = true;
    setBusy(true);
    setIssue('');
    try {
      const updated = await protectedRequest<Disk>(`/admin/storages/${draft.id}`, { method: 'PATCH', body });
      setData({ ...data, items: data.items.map((disk) => disk.storage_id === updated.storage_id ? updated : disk) });
      close();
      notify('success', 'Настройки хранилища сохранены.');
      return true;
    } catch (error) {
      if (!(error instanceof ApiError && error.status === 401)) {
        notify('error', error instanceof Error ? error.message : 'Не удалось сохранить настройки хранилища.');
      }
      return false;
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }

  const { confirm, prompt } = useUnsavedChanges({ dirty, busy, save, discard: close });

  async function requestMigration() {
    if (migrationInFlight.current) return;
    migrationInFlight.current = true;
    setSendingMigration(true);
    setMigrationSent(false);
    try {
      await protectedRequest('/admin/migrations', { method: 'POST' });
      setMigrationSent(true);
      notify('success', 'Команда переноса отправлена.');
    } catch (error) {
      if (!(error instanceof ApiError && error.status === 401)) {
        notify('error', error instanceof Error ? error.message : 'Не удалось отправить команду переноса.');
      }
    } finally {
      migrationInFlight.current = false;
      setSendingMigration(false);
    }
  }

  return <section className="admin-storages" aria-labelledby="storages-title">
    <h1 id="storages-title">Хранилища</h1>
    <div className="catalog-feedback">
      <button type="button" className="primary" disabled={sendingMigration} onClick={requestMigration}>Запустить перенос</button>
      {sendingMigration && <span role="status">Отправляем команду…</span>}
      {migrationSent && <Link to="/admin/action-log">Посмотреть результат в журнале</Link>}
    </div>
    {!data && !error && <p role="status">Проверяем хранилища…</p>}
    {error && <div className="catalog-feedback">
      <p className="transfer-error" role="alert">{error}</p>
      <button type="button" onClick={retry}>Повторить</button>
    </div>}
    {data && !data.items.length && <p role="status">Хранилища не найдены.</p>}
    {data?.items.map((disk) => <section className="admin-disk" key={disk.storage_id} aria-labelledby={`disk-${disk.type}`}>
      <DiskUsage disk={disk} />
      {draft?.id !== disk.storage_id ? <button id={`edit-storage-${disk.storage_id}`} type="button" disabled={busy}
        aria-label={`Изменить настройки ${disk.type}`} onClick={() => confirm(() => edit(disk))}>Изменить настройки</button>
        : <form className="disk-form" noValidate aria-busy={busy} onSubmit={(event) => { event.preventDefault(); void save(); }}>
          <fieldset className="settings-fields" disabled={busy}>
            <legend>Настройки {disk.type}</legend>
            <label>Имя хранилища
              <input ref={nameInput} value={draft.name} maxLength={16384}
                onChange={(event) => { setIssue(''); setDraft({ ...draft, name: event.target.value }); }} />
            </label>
            <label>Ёмкость (байт)
              <input value={draft.capacity} inputMode="numeric"
                onChange={(event) => { setIssue(''); setDraft({ ...draft, capacity: event.target.value }); }} />
            </label>
            <label>Порог заполнения (%)
              <input value={draft.threshold} inputMode="numeric"
                onChange={(event) => { setIssue(''); setDraft({ ...draft, threshold: event.target.value }); }} />
            </label>
            <label className="disk-checkbox">
              <input type="checkbox" checked={draft.enabled} onChange={(event) => setDraft({ ...draft, enabled: event.target.checked })} />
              Разрешить запись
            </label>
          </fieldset>
          {issue && <p className="transfer-error" role="alert">{issue}</p>}
          <div className="form-actions">
            <button className="primary" type="submit" disabled={busy || !dirty}>Сохранить</button>
            <button type="button" disabled={busy} onClick={() => confirm(close)}>Закрыть</button>
          </div>
          {busy && <p role="status">Сохраняем настройки хранилища…</p>}
        </form>}
    </section>)}
    {prompt}
  </section>;
}

function DiskUsage({ disk }: { disk: Disk }) {
  const exceeded = 100n * BigInt(disk.used_bytes) > BigInt(disk.fill_threshold_percent) * BigInt(disk.capacity_bytes);
  const fill = Math.min(100, disk.fill_percent);
  const label = `${percent.format(disk.fill_percent)} %`;
  return <>
    <div className="disk-heading">
      <h2 id={`disk-${disk.type}`}>{disk.name}{disk.name !== disk.type && <> <span>({disk.type})</span></>}</h2>
      <p className={disk.available ? 'transfer-success' : 'transfer-error'}>
        {disk.available ? 'MinIO доступен' : 'MinIO недоступен'}
      </p>
      <p>{disk.is_enabled ? 'Запись включена' : 'Запись отключена'}</p>
    </div>
    <div className="disk-scale" role="meter" aria-label={`Заполнение ${disk.type}`} aria-valuemin={0}
      aria-valuemax={100} aria-valuenow={fill} aria-valuetext={`${label}, порог ${disk.fill_threshold_percent} %`}>
      <span className={exceeded ? 'disk-fill exceeded' : 'disk-fill'} style={{ width: `${fill}%` }} />
      <span className="disk-threshold" style={{ left: `${disk.fill_threshold_percent}%` }} />
    </div>
    <div className="disk-caption">
      <span>Заполнение {label}</span>
      <span>Порог {disk.fill_threshold_percent} %</span>
      {exceeded && <span className="transfer-error">Порог превышен</span>}
    </div>
    <dl className="disk-volumes">
      <div><dt>Ёмкость</dt><dd>{fileSize(disk.capacity_bytes)}</dd></div>
      <div><dt>Занято</dt><dd>{fileSize(disk.used_bytes)}</dd></div>
      <div><dt>Свободно</dt><dd>{fileSize(disk.free_bytes)}</dd></div>
    </dl>
  </>;
}
