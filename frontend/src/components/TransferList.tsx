import type { Disk, Priority, Tier, UploadMetadata, UploadOptions } from '../api/transfers';

const status = {
  waiting: 'В очереди', hash: 'Вычисляем SHA-256', check: 'Проверяем совпадение',
  options: 'Выберите параметры', ready: 'Ожидает отправки', upload: 'Загружаем',
  done: 'Завершено', error: 'Ошибка', canceled: 'Отменено',
  verify: 'Сверяем каталог', unverified: 'Нужна сверка', reconciled: 'Каталог проверен',
};

const diskLabels: Record<Tier, string> = {
  SSD: 'Быстрое хранилище (SSD)', HDD: 'Медленное хранилище (HDD)',
};
const priorityLabels = { low: 'Низкий', medium: 'Средний', high: 'Высокий' };

export type Transfer = {
  id: number; file: File; phase: keyof typeof status; percent: number; message?: string;
  metadata?: UploadMetadata; options?: UploadOptions; disk: Tier; priority: Priority;
  retryable?: boolean; uncertainty?: string;
};

export function diskIssue(disk: Disk | undefined, size: number) {
  if (!disk || !disk.is_enabled) return 'Хранилище отключено';
  if (!disk.available) return 'Хранилище недоступно';
  if (BigInt(disk.free_bytes) < BigInt(size)) return 'Недостаточно свободного места';
  return '';
}

export function TransferList({ rows, started, update, cancel, retry, send, reconcile }: {
  rows: Transfer[]; started: boolean; update: (id: number, patch: Partial<Transfer>) => void;
  cancel: (id: number) => void; retry: (id: number) => void; send: (id: number) => void;
  reconcile: (id: number) => void;
}) {
  return (
    <ul className="transfer-list" aria-label="Файлы партии">
      {rows.map((row) => {
        const { id, file, phase, percent, message, options, disk, priority } = row;
        const selectOptions = options && (phase === 'options' || phase === 'error');
        const issue = selectOptions ? diskIssue(options.storages.find((storage) => storage.type === disk), file.size) : '';
        return (
          <li key={id} className="transfer-row">
            <div className="transfer-row-head">
              <strong id={`transfer-file-${id}`}>{file.name}</strong>
              <span className="transfer-percent">{percent}%</span>
            </div>
            <progress max={100} value={percent} aria-labelledby={`transfer-file-${id}`} />
            <p className={phase === 'done' ? 'transfer-success' : phase === 'error' || phase === 'unverified' ? 'transfer-error' : ''}
              role="status">{status[phase]}{message && ` · ${message}`}{row.uncertainty && ` ${row.uncertainty}`}</p>
            {selectOptions && <div className="transfer-options">
              <label>Хранилище
                <select value={disk} onChange={(event) => update(id, { disk: event.target.value as Tier })}>
                  {(['HDD', 'SSD'] as const).map((type) => {
                    const reason = diskIssue(options.storages.find((item) => item.type === type), file.size);
                    return <option key={type} value={type} disabled={!!reason}>{diskLabels[type]}{reason && ` — ${reason}`}</option>;
                  })}
                </select>
              </label>
              <label>Приоритет
                <select value={priority} onChange={(event) => update(id, { priority: event.target.value as Priority })}>
                  {options.priorities.map((value) => <option key={value} value={value}>{priorityLabels[value]}</option>)}
                </select>
              </label>
              {issue && <p className="transfer-error">{issue}. Выберите доступное хранилище.</p>}
            </div>}
            <div className="dialog-actions">
              {selectOptions && <button type="button" className="primary" disabled={!!issue}
                aria-label={`Загрузить ${file.name}`} onClick={() => send(id)}>Загрузить</button>}
              {(phase === 'error' || phase === 'options' && !!issue || phase === 'reconciled' && row.retryable ||
                phase === 'canceled' && started) &&
                <button type="button" aria-label={`Повторить ${file.name}`} onClick={() => retry(id)}>Повторить</button>}
              {phase === 'unverified' && <button type="button" aria-label={`Сверить каталог для файла ${file.name}`}
                onClick={() => reconcile(id)}>Сверить каталог</button>}
              {['waiting', 'hash', 'check', 'options', 'ready', 'upload'].includes(phase) &&
                <button type="button" aria-label={`Отменить ${file.name}`} onClick={() => cancel(id)}>Отменить</button>}
            </div>
          </li>
        );
      })}
    </ul>
  );
}
