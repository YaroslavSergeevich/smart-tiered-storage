import { useEffect, useRef, useState } from 'react';
import { fileSize } from '../api/catalog';
import { ApiError } from '../api/client';
import { roles, userSorts, type User, type UserPage } from '../api/users';
import { ConfirmDialog } from '../components/ConfirmDialog';
import { useSession } from '../context/Session';

const date = new Intl.DateTimeFormat('ru-RU', { day: '2-digit', month: '2-digit', year: 'numeric', timeZone: 'UTC' });

export function Users() {
  const { profile } = useSession();
  return profile?.role === 'admin' ? <UserList viewer={profile.user_id} />
    : <section><h1>Доступ запрещён</h1></section>;
}

function UserList({ viewer }: { viewer: string }) {
  const { protectedRequest, notify } = useSession();
  const heading = useRef<HTMLHeadingElement>(null);
  const restoreFocus = useRef(false);
  const inFlight = useRef(false);
  const [search, setSearch] = useState('');
  const [query, setQuery] = useState('');
  const [role, setRole] = useState('');
  const [sort, setSort] = useState('registered_desc');
  const [page, setPage] = useState(1);
  const [revision, setRevision] = useState(0);
  const [result, setResult] = useState<{ path: string; revision: number; data?: UserPage; error?: string }>();
  const [target, setTarget] = useState<User | null>(null);
  const [changing, setChanging] = useState(false);
  const [changeError, setChangeError] = useState('');

  const params = new URLSearchParams({ page: String(page), sort });
  if (query) params.set('q', query);
  if (role) params.set('role', role);
  const path: `/${string}` = `/admin/users?${params}`;
  const loading = result?.path !== path || result.revision !== revision;
  const data = loading ? undefined : result?.data;
  const error = loading ? undefined : result?.error;
  const newRole = target?.role === 'admin' ? 'user' : 'admin';

  useEffect(() => {
    const controller = new AbortController();
    protectedRequest<UserPage>(path, { signal: controller.signal }).then((data) => {
      if (controller.signal.aborted) return;
      const lastPage = Math.max(1, Math.ceil(data.total / data.page_size));
      if (page > lastPage) setPage(lastPage);
      else setResult({ path, revision, data });
    }).catch((error: Error) => {
      if (!controller.signal.aborted) setResult({ path, revision, error: error.message });
    });
    return () => controller.abort();
  }, [path, revision, page]);

  useEffect(() => {
    if (!loading && restoreFocus.current) {
      restoreFocus.current = false;
      if (document.activeElement === document.body) heading.current?.focus();
    }
  }, [loading]);

  async function confirm() {
    if (!target || inFlight.current) return;
    inFlight.current = true;
    setChanging(true);
    setChangeError('');
    try {
      await protectedRequest<User>(`/admin/users/${target.user_id}/role`, { method: 'PATCH', body: { role: newRole } });
      setTarget(null);
      restoreFocus.current = true;
      setRevision((value) => value + 1);
      notify('success', 'Роль пользователя успешно изменена');
    } catch (error) {
      if (!(error instanceof ApiError && error.status === 401)) {
        setChangeError(error instanceof Error ? error.message : 'Не удалось изменить роль пользователя.');
      }
    } finally {
      inFlight.current = false;
      setChanging(false);
    }
  }

  return <section className="catalog" aria-labelledby="users-title">
    <h1 id="users-title" ref={heading} tabIndex={-1}>Пользователи</h1>
    <div className="catalog-toolbar">
      <form className="catalog-search" onSubmit={(event) => {
        event.preventDefault();
        setQuery(search.trim());
        setPage(1);
      }}>
        <label htmlFor="users-search">Поиск по имени или логину</label>
        <div className="catalog-search-controls">
          <input id="users-search" type="search" value={search} onChange={(event) => setSearch(event.target.value)} />
          <button type="submit" disabled={search.trim() === query && page === 1}>Найти</button>
        </div>
      </form>
      <div className="catalog-filters">
        <label htmlFor="users-role">Роль
          <select id="users-role" value={role} onChange={(event) => { setRole(event.target.value); setPage(1); }}>
            <option value="">Все роли</option>
            {Object.entries(roles).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
          </select>
        </label>
        <label htmlFor="users-sort">Сортировка
          <select id="users-sort" value={sort} onChange={(event) => { setSort(event.target.value); setPage(1); }}>
            {Object.entries(userSorts).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
          </select>
        </label>
      </div>
    </div>
    {loading && <p role="status">Загружаем пользователей…</p>}
    {error && <div className="catalog-feedback">
      <p className="transfer-error" role="alert">{error}</p>
      <button type="button" onClick={() => setRevision((value) => value + 1)}>Повторить</button>
    </div>}
    {data && <>
      <p className="catalog-total" role="status">Найдено {data.total} из {data.users_total}</p>
      {data.items.length ? <div className="catalog-scroll" role="region" aria-label="Таблица пользователей" tabIndex={0}>
        <table className="catalog-table users-table">
          <thead><tr>
            <th scope="col">Имя</th><th scope="col">Логин</th><th scope="col">Регистрация</th>
            <th scope="col" className="catalog-number">Занято</th><th scope="col">Роль</th>
            <th scope="col" aria-label="Действия"></th>
          </tr></thead>
          <tbody>{data.items.map((user) => <tr key={user.user_id}>
            <th scope="row">{user.display_name ?? 'Не указано'}{user.user_id === viewer && <span className="users-self">Вы</span>}</th>
            <td>{user.login}</td>
            <td><time dateTime={user.registered_at}>{date.format(new Date(user.registered_at))}</time></td>
            <td className="catalog-number">{fileSize(user.used_bytes)}</td>
            <td>{roles[user.role]}</td>
            <td>{user.user_id !== viewer && <button type="button" aria-label={`Изменить роль пользователя «${user.login}»`}
              onClick={() => { setTarget(user); setChangeError(''); }}>Изменить роль</button>}</td>
          </tr>)}</tbody>
        </table>
      </div> : <p className="catalog-empty" role="status">Пользователи не найдены. Измените поисковый запрос или фильтры</p>}
      {data.total > data.page_size && <nav className="catalog-pagination" aria-label="Страницы пользователей">
        <button type="button" disabled={page === 1} onClick={() => setPage(page - 1)}>Назад</button>
        <span>Страница {page} из {Math.ceil(data.total / data.page_size)}</span>
        <button type="button" disabled={page * data.page_size >= data.total} onClick={() => setPage(page + 1)}>Вперёд</button>
      </nav>}
    </>}
    {target && <ConfirmDialog title="Изменить роль пользователя?" busy={changing} close={() => setTarget(null)}>
      <p>Пользователю «{target.login}» будет назначена роль «{roles[newRole]}».</p>
      {newRole === 'admin' && <p>Пользователь получит доступ ко всем административным разделам.</p>}
      <div className="dialog-actions">
        <button type="button" autoFocus disabled={changing} onClick={() => setTarget(null)}>Отмена</button>
        <button type="button" className="primary" disabled={changing} onClick={confirm}>Изменить роль</button>
      </div>
      {changing && <p role="status">Изменяем роль…</p>}
      {changeError && <div className="catalog-feedback">
        <p className="transfer-error" role="alert">{changeError}</p>
        <button type="button" onClick={() => setChangeError('')}>Закрыть сообщение</button>
      </div>}
    </ConfirmDialog>}
  </section>;
}
