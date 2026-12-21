import { useEffect, useRef, useState } from 'react';
import { fileDate } from '../api/catalog';
import { ApiError } from '../api/client';
import type { Page } from '../api/transfers';
import type { RestoreConflict, Restored, TrashItem } from '../api/trash';
import { ConfirmDialog } from '../components/ConfirmDialog';
import { useUnsavedChanges } from '../components/UnsavedChanges';
import { useSession } from '../context/Session';

export function Trash() {
  const { protectedRequest, notify } = useSession();
  const [page, setPage] = useState(1);
  const [revision, setRevision] = useState(0);
  const [result, setResult] = useState<{ page: number; revision: number; data?: Page<TrashItem>; error?: string }>();
  const [emptying, setEmptying] = useState(false);
  const [restoring, setRestoring] = useState<TrashItem | null>(null);
  const [busy, setBusy] = useState(false);
  const [emptyError, setEmptyError] = useState('');
  const inFlight = useRef(false);
  const heading = useRef<HTMLHeadingElement>(null);
  const restoreFocus = useRef(false);
  const loading = result?.page !== page || result.revision !== revision;
  const data = !loading ? result?.data : undefined;
  const error = !loading ? result?.error : undefined;

  useEffect(() => {
    const controller = new AbortController();
    protectedRequest<Page<TrashItem>>(`/trash?page=${page}`, { signal: controller.signal }).then((data) => {
      if (controller.signal.aborted) return;
      const last = Math.max(1, Math.ceil(data.total / data.page_size));
      if (page > last) setPage(last);
      else setResult({ page, revision, data });
    }).catch((error: Error) => {
      if (!controller.signal.aborted) setResult({ page, revision, error: error.message });
    });
    return () => controller.abort();
  }, [page, revision]);

  function refresh() {
    restoreFocus.current = true;
    setRevision((value) => value + 1);
  }

  useEffect(() => {
    if (!loading && restoreFocus.current) {
      restoreFocus.current = false;
      if (document.activeElement === document.body) heading.current?.focus();
    }
  }, [loading]);

  async function empty() {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    setEmptyError('');
    try {
      await protectedRequest('/trash', { method: 'DELETE' });
      setEmptying(false);
      setPage(1);
      refresh();
      notify('success', 'Корзина очищена.');
    } catch (error) {
      if (!(error instanceof ApiError && error.status === 401)) {
        setEmptyError(error instanceof Error ? error.message : 'Не удалось очистить корзину.');
      }
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }

  return <section className="catalog" aria-labelledby="trash-title">
    <div className="catalog-heading">
      <h1 id="trash-title" ref={heading} tabIndex={-1}>Корзина</h1>
      <button type="button" disabled={loading || !data?.total} onClick={() => { setEmptyError(''); setEmptying(true); }}>
        Очистить корзину
      </button>
    </div>
    {loading && <p role="status">Загружаем корзину…</p>}
    {error && <div className="catalog-feedback">
      <p className="transfer-error" role="alert">{error}</p><button type="button" onClick={refresh}>Повторить</button>
    </div>}
    {data && (data.items.length ? <div className="catalog-scroll" role="region" aria-label="Содержимое корзины" tabIndex={0}>
      <table className="catalog-table trash-table">
        <thead><tr><th scope="col">Имя</th><th scope="col">Тип</th><th scope="col">Исходный путь</th>
          <th scope="col">Удалён</th><th scope="col" aria-label="Действия"></th></tr></thead>
        <tbody>{data.items.map((item) => <tr key={`${item.kind}-${item.id}`}>
          <th scope="row" className="catalog-path">{item.name}</th>
          <td>{item.kind === 'folder' ? 'Папка' : 'Файл'}</td>
          <td className="catalog-path">{item.path}</td>
          <td><time dateTime={item.deleted_at}>{fileDate(item.deleted_at, true)}</time></td>
          <td><button type="button" aria-label={`Восстановить «${item.name}»`} onClick={() => setRestoring(item)}>Восстановить</button></td>
        </tr>)}</tbody>
      </table>
    </div> : <p className="catalog-empty" role="status">Корзина пуста</p>)}
    {data && data.total > data.page_size && <nav className="catalog-pagination" aria-label="Страницы корзины">
      <button type="button" disabled={page === 1} onClick={() => setPage(page - 1)}>Назад</button>
      <span>Страница {page} из {Math.ceil(data.total / data.page_size)}</span>
      <button type="button" disabled={page * data.page_size >= data.total} onClick={() => setPage(page + 1)}>Вперёд</button>
    </nav>}
    {emptying && <ConfirmDialog title="Очистить корзину?" busy={busy} close={() => setEmptying(false)}>
      <p>Все файлы и папки из корзины будут удалены без возможности восстановления.</p>
      <div className="dialog-actions">
        <button type="button" autoFocus disabled={busy} onClick={() => setEmptying(false)}>Отмена</button>
        <button type="button" className="primary" disabled={busy} onClick={empty}>Очистить корзину</button>
      </div>
      {busy && <p role="status">Очищаем корзину…</p>}
      {emptyError && <TrashError message={emptyError} close={() => setEmptyError('')} />}
    </ConfirmDialog>}
    {restoring && <Restore item={restoring} close={() => setRestoring(null)} complete={(toRoot) => {
      setRestoring(null);
      refresh();
      notify('success', toRoot ? 'Исходная папка недоступна. Запись восстановлена в «Мои файлы».' : 'Восстановлено из корзины.');
    }} />}
  </section>;
}

function Restore({ item, close, complete }: { item: TrashItem; close: () => void; complete: (toRoot: boolean) => void }) {
  const { protectedRequest } = useSession();
  const [fields, setFields] = useState<RestoreConflict[]>([]);
  const [names, setNames] = useState<Record<string, string>>({});
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const pending = useRef(false);
  const firstConflict = useRef<HTMLInputElement>(null);
  const key = (row: RestoreConflict) => `${row.kind}-${row.id}`;
  const renames = fields.filter((row) => names[key(row)] !== undefined).map((row) => ({
    kind: row.kind, id: row.id, name: names[key(row)],
  }));
  const unsaved = useUnsavedChanges({
    dirty: renames.length > 0, busy,
    save: run, discard: () => setNames({}),
  });

  useEffect(() => {
    firstConflict.current?.focus();
  }, [fields]);

  async function run() {
    if (pending.current) return false;
    pending.current = true;
    setBusy(true);
    setError('');
    try {
      const result = await protectedRequest<Restored>(`/trash/${item.kind}s/${item.id}/restore`, {
        method: 'POST', body: renames.length ? { renames } : undefined,
      });
      complete(result.restored_to_root);
      return true;
    } catch (error) {
      if (error instanceof ApiError && error.code === 'NAME_CONFLICT' && Array.isArray(error.conflicts)) {
        const conflicts: RestoreConflict[] = error.conflicts;
        setFields((old) => [...conflicts, ...old.filter((row) => names[key(row)] !== undefined &&
          !conflicts.some((conflict) => key(conflict) === key(row)))]);
      }
      if (!(error instanceof ApiError && error.status === 401)) {
        setError(error instanceof Error ? error.message : 'Не удалось восстановить запись.');
      }
      return false;
    } finally {
      pending.current = false;
      setBusy(false);
    }
  }

  const cancel = () => unsaved.confirm(close);
  return <>
    <ConfirmDialog title="Восстановить из корзины?" busy={busy} close={cancel}>
      <p>«{item.name}»</p>
      <form onSubmit={(event) => { event.preventDefault(); void run(); }}>
        {error && <TrashError message={error} close={() => setError('')} />}
        {fields.map((row, index) => <label className="trash-conflict" key={key(row)}>
          Новое имя для {row.kind === 'folder' ? 'папки' : 'файла'} «{row.name}» в {row.path === '/' ? '«Мои файлы»' : row.path}
          <input ref={index === 0 ? firstConflict : undefined} required maxLength={510} disabled={busy}
            value={names[key(row)] ?? row.name} onChange={(event) => {
            const value = event.target.value;
            setNames((current) => ({ ...current, [key(row)]: value }));
          }} />
        </label>)}
        <div className="dialog-actions">
          <button type="button" autoFocus disabled={busy} onClick={cancel}>Отмена</button>
          <button type="submit" className="primary" disabled={busy}>{fields.length ? 'Повторить восстановление' : 'Восстановить'}</button>
        </div>
        {busy && <p role="status">Восстанавливаем…</p>}
      </form>
    </ConfirmDialog>
    {unsaved.prompt}
  </>;
}

function TrashError({ message, close }: { message: string; close: () => void }) {
  return <div className="catalog-feedback">
    <p className="transfer-error" role="alert">{message}</p>
    <button type="button" aria-label="Закрыть сообщение об ошибке" onClick={close}>Закрыть</button>
  </div>;
}
