import { useEffect, useRef, useState, type FormEvent } from 'react';
import { actionActors, actionEvents, actionResults, type ActionLogPage } from '../api/actionLog';
import { useSession } from '../context/Session';

const date = new Intl.DateTimeFormat('ru-RU', { dateStyle: 'short', timeStyle: 'medium' });
const selects = [
  ['actor_type', 'Тип исполнителя', actionActors],
  ['event_type', 'Событие', actionEvents],
  ['result', 'Результат', actionResults],
  ['storage', 'Хранилище', { SSD: 'SSD', HDD: 'HDD' }],
] as const;

export function ActionLog() {
  const { protectedRequest } = useSession();
  const [filters, setFilters] = useState('');
  const [page, setPage] = useState(1);
  const [revision, setRevision] = useState(0);
  const [response, setResponse] = useState<{ path: string; revision: number; data?: ActionLogPage; error?: string }>();
  const userInput = useRef<HTMLInputElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const params = new URLSearchParams(filters);
  params.set('page', String(page));
  const path = `/admin/action-log?${params}` as const;
  const loaded = response?.path === path && response.revision === revision;
  const data = loaded ? response.data : undefined;
  const error = loaded ? response.error : undefined;

  useEffect(() => {
    const controller = new AbortController();
    protectedRequest<ActionLogPage>(path, { signal: controller.signal })
      .then((data) => { if (!controller.signal.aborted) setResponse({ path, revision, data }); })
      .catch((error: Error) => { if (!controller.signal.aborted) setResponse({ path, revision, error: error.message }); });
    return () => controller.abort();
  }, [path, revision]);

  function apply(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const params = new URLSearchParams();
    for (const [name, raw] of new FormData(event.currentTarget)) {
      const value = String(raw).trim();
      if (value) params.set(name, name === 'from' || name === 'to' ? new Date(value).toISOString() : value);
    }
    setFilters(params.toString());
    setPage(1);
    setRevision((value) => value + 1);
  }

  function changePage(next: number) {
    heading.current?.focus();
    setPage(next);
  }

  function chooseUser(id: string) {
    if (userInput.current) {
      userInput.current.value = id;
      userInput.current.focus();
    }
  }

  return <section className="catalog" aria-labelledby="action-log-title">
    <h1 id="action-log-title" ref={heading} tabIndex={-1}>Журнал действий</h1>
    <form className="catalog-toolbar catalog-filters action-log-filters" onSubmit={apply}
      onReset={() => { setFilters(''); setPage(1); setRevision((value) => value + 1); }}>
      <label>Файл или пользователь<input type="search" name="q" /></label>
      <label>С (включительно)<input type="datetime-local" name="from" /></label>
      <label>До (исключая)<input type="datetime-local" name="to" /></label>
      <label>Пользователь (UUID)<input name="user_id" ref={userInput} /></label>
      {selects.map(([name, label, options]) => <label key={name}>{label}
        <select name={name}>
          <option value="">Любое значение</option>
          {Object.entries(options).map(([value, text]) => <option key={value} value={value}>{text}</option>)}
        </select>
      </label>)}
      <button type="submit" className="primary" disabled={!loaded}>Применить</button>
      <button type="reset" disabled={!loaded}>Сбросить</button>
    </form>
    {!loaded && <p role="status">Загружаем журнал…</p>}
    {error && <div className="catalog-feedback">
      <p className="transfer-error" role="alert">{error}</p>
      <button type="button" onClick={() => { heading.current?.focus(); setRevision((value) => value + 1); }}>Повторить</button>
      <button type="button" onClick={() => { heading.current?.focus(); setResponse({ path, revision }); }}>Закрыть сообщение</button>
    </div>}
    {data && <>
      {!data.items.length ? <p className="catalog-empty" role="status">Записей нет</p> : <>
        <p className="catalog-total" role="status">Найдено записей: {data.total}</p>
        <div className="catalog-scroll" role="region" aria-label="Таблица журнала действий" tabIndex={0}>
          <table className="catalog-table action-log-table">
            <thead><tr>
              <th scope="col">Дата и время</th><th scope="col">Тип исполнителя</th><th scope="col">Пользователь</th>
              <th scope="col">Событие</th><th scope="col">Объект</th><th scope="col">Результат</th><th scope="col">Подробности</th>
            </tr></thead>
            <tbody>{data.items.map((entry) => {
              const details = entry.details ?? {};
              const value = (key: string) => typeof details[key] === 'string' ? details[key] : undefined;
              const names = Array.isArray(details.file_names)
                ? details.file_names.filter((name): name is string => typeof name === 'string') : [];
              const object = names.length ? names.join(', ') : value('file_name') ?? value('folder_name')
                ?? value('storage_name') ?? value('key') ?? value('target_login') ?? value('object_id') ?? entry.file_id;
              const personID = entry.user_id ?? entry.owner_id;
              const person = entry.user_id ? entry.display_name ?? entry.login : entry.owner_display_name ?? entry.owner_login;
              const result = value('result');
              return <tr key={entry.action_id}>
                <td><time dateTime={entry.occurred_at}>{date.format(new Date(entry.occurred_at))}</time></td>
                <td>{actionActors[entry.actor_type]}</td>
                <td>{personID ? <>
                  {entry.owner_id && <span>Владелец </span>}
                  <button type="button" className="action-log-person" title={personID}
                    aria-label={`Выбрать пользователя ${person ?? personID} для фильтра`}
                    onClick={() => chooseUser(personID)}>{person ?? personID}</button>
                </> : '—'}</td>
                <td>{actionEvents[entry.event_type] ?? entry.event_type}</td>
                <td>{object ?? '—'}{entry.source_storage && entry.target_storage &&
                  <div className="action-log-direction">{entry.source_storage} → {entry.target_storage}</div>}</td>
                <td>{result ? actionResults[result as keyof typeof actionResults] ?? result : '—'}</td>
                <td>{entry.details ? <details><summary>JSON</summary><pre>{JSON.stringify(entry.details, null, 2)}</pre></details> : '—'}</td>
              </tr>;
            })}</tbody>
          </table>
        </div>
      </>}
      {data.total > data.page_size && <nav className="catalog-pagination" aria-label="Страницы журнала">
        <button type="button" disabled={page === 1} onClick={() => changePage(page - 1)}>Назад</button>
        <span>Страница {page} из {Math.ceil(data.total / data.page_size)}</span>
        <button type="button" disabled={page * data.page_size >= data.total} onClick={() => changePage(page + 1)}>Вперёд</button>
      </nav>}
    </>}
  </section>;
}
