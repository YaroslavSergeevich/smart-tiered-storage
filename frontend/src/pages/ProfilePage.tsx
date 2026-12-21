import { useRef, useState } from 'react';
import { ApiError, type Profile } from '../api/client';
import { useUnsavedChanges } from '../components/UnsavedChanges';
import { useSession } from '../context/Session';

const registrationDate = new Intl.DateTimeFormat('ru-RU', {
  day: '2-digit', month: '2-digit', year: 'numeric', timeZone: 'UTC',
});

export function ProfilePage() {
  const { profile, setProfile, notify, protectedRequest } = useSession();
  const currentName = profile?.display_name ?? '';
  const [draft, setDraft] = useState<{ value: string; initial: string } | null>(null);
  const [pending, setPending] = useState<'save' | 'logout' | null>(null);
  const editButton = useRef<HTMLButtonElement>(null);
  const dirty = draft !== null && draft.value !== draft.initial;

  function closeEdit() {
    setDraft(null);
    requestAnimationFrame(() => editButton.current?.focus());
  }

  async function save() {
    if (pending || draft === null) return false;
    const name = draft.value.trim();
    if (!name) {
      notify('error', 'Укажите отображаемое имя.');
      return false;
    }
    if (name === currentName) {
      closeEdit();
      return true;
    }
    setPending('save');
    try {
      setProfile(await protectedRequest<Profile>('/profile', { method: 'PATCH', body: { display_name: name } }));
      closeEdit();
      notify('success', 'Отображаемое имя сохранено.');
      return true;
    } catch (error) {
      reportError(error);
      return false;
    } finally {
      setPending(null);
    }
  }

  async function logout() {
    if (pending) return;
    setPending('logout');
    try {
      await protectedRequest<void>('/auth/logout', { method: 'POST' });
      closeEdit();
      setProfile(null);
      notify('success', 'Вы вышли из хранилища.');
    } catch (error) {
      reportError(error);
    } finally {
      setPending(null);
    }
  }

  function reportError(error: unknown) {
    if (error instanceof ApiError && error.status === 401) return;
    notify('error', (error as Error).message);
  }

  const { confirm, prompt } = useUnsavedChanges({ dirty, busy: pending !== null, save, discard: closeEdit });
  if (!profile) return null;

  return (
    <section className="profile">
      <h1>Мой профиль</h1>
      <dl className="profile-details">
        <div><dt>Логин</dt><dd>{profile.login}</dd></div>
        <div><dt>Роль</dt><dd>{profile.role === 'admin' ? 'Администратор' : 'Пользователь'}</dd></div>
        <div><dt>Дата регистрации</dt><dd>
          <time dateTime={profile.registered_at}>{registrationDate.format(new Date(profile.registered_at))}</time>
        </dd></div>
        <div><dt>Отображаемое имя</dt><dd>{currentName || 'Не указано'}</dd></div>
      </dl>
      {draft === null ? (
        <button ref={editButton} type="button" disabled={pending !== null}
          onClick={() => setDraft({ value: currentName, initial: currentName })}>Изменить имя</button>
      ) : (
        <form className="edit-form" aria-busy={pending === 'save'} noValidate onSubmit={(event) => {
          event.preventDefault();
          void save();
        }}>
          <fieldset disabled={pending !== null}>
            <label>Новое отображаемое имя
              <input autoFocus autoComplete="name" value={draft.value} required
                onChange={(event) => setDraft({ ...draft, value: event.target.value })} />
            </label>
            <div className="form-actions">
              <button className="primary" type="submit" disabled={!dirty}>Сохранить</button>
              <button type="button" onClick={() => confirm(closeEdit)}>Закрыть</button>
            </div>
          </fieldset>
        </form>
      )}
      {pending === 'save' && <p role="status">Сохраняем изменения…</p>}
      <div className="logout">
        <button type="button" disabled={pending !== null} onClick={() => confirm(() => void logout())}>Выйти</button>
        {pending === 'logout' && <p role="status">Выполняем выход…</p>}
      </div>
      {prompt}
    </section>
  );
}
