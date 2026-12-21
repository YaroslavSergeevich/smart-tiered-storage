import { useEffect, useState } from 'react';
import { diskLabels, fileSize, priorityLabels } from '../api/catalog';
import type { Statistics as Data } from '../api/users';
import { useSession } from '../context/Session';

export function Statistics() {
  const { protectedRequest } = useSession();
  const [attempt, setAttempt] = useState(0);
  const [data, setData] = useState<Data>();
  const [error, setError] = useState('');

  useEffect(() => {
    const controller = new AbortController();
    protectedRequest<Data>('/statistics', { signal: controller.signal }).then((data) => {
      if (!controller.signal.aborted) setData(data);
    }).catch((error: Error) => {
      if (!controller.signal.aborted) setError(error.message);
    });
    return () => controller.abort();
  }, [attempt]);

  return <section className="personal-statistics" aria-labelledby="statistics-title">
    <h1 id="statistics-title">Моё хранилище</h1>
    {!data && !error && <p role="status">Загружаем статистику…</p>}
    {error && <div className="catalog-feedback">
      <p className="transfer-error" role="alert">{error}</p>
      <button type="button" onClick={() => { setError(''); setAttempt(attempt + 1); }}>Повторить</button>
    </div>}
    {data && <>
      <dl className="storage-summary">
        <div><dt>Файлов, включая корзину</dt><dd>{data.file_count.toLocaleString('ru-RU')}</dd></div>
        <div><dt>Общий объём, включая корзину</dt><dd>{fileSize(data.total_bytes)}</dd></div>
        <div><dt>Занято уникальными объектами</dt><dd>{fileSize(data.used_bytes)}</dd></div>
      </dl>
      <div className="storage-breakdowns">
        <section aria-labelledby="storage-breakdown-title">
          <h2 id="storage-breakdown-title">Занято по дискам</h2>
          <dl>{(['SSD', 'HDD'] as const).map((tier) =>
            <div key={tier}><dt>{diskLabels[tier]}</dt><dd>{fileSize(data.by_storage[tier])}</dd></div>)}</dl>
        </section>
        <section aria-labelledby="priority-breakdown-title">
          <h2 id="priority-breakdown-title">Занято по приоритетам</h2>
          <dl>{(['high', 'medium', 'low'] as const).map((priority) =>
            <div key={priority}><dt>{priorityLabels[priority]}</dt><dd>{fileSize(data.by_priority[priority])}</dd></div>)}</dl>
        </section>
      </div>
    </>}
  </section>;
}
