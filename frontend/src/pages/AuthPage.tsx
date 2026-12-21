import { useState, type FormEvent } from 'react';
import { Link, useNavigate } from 'react-router';
import { request, type Profile } from '../api/client';
import { useSession } from '../context/Session';

export function AuthPage({ register = false }: { register?: boolean }) {
  const { notify, setProfile } = useSession();
  const navigate = useNavigate();
  const [pending, setPending] = useState(false);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    const fields = new FormData(event.currentTarget);
    const login = String(fields.get('login')).trim();
    const password = String(fields.get('password'));
    const displayName = String(fields.get('display_name') ?? '').trim();
    if (!login || (register && !displayName)) {
      notify('error', register ? 'Укажите логин и отображаемое имя.' : 'Укажите логин.');
      return;
    }
    if (register && [...password].length < 4) {
      notify('error', 'Пароль должен содержать не менее четырёх символов.');
      return;
    }
    if (!password) {
      notify('error', 'Укажите пароль.');
      return;
    }

    setPending(true);
    try {
      if (register) {
        await request<Profile>('/auth/register', {
          method: 'POST', body: { login, password, display_name: displayName },
        });
        notify('success', 'Учётная запись создана. Войдите в хранилище.');
        navigate('/login', { replace: true });
      } else {
        setProfile(await request<Profile>('/auth/login', { method: 'POST', body: { login, password } }));
        notify('success', 'Вход выполнен.');
      }
    } catch (error) {
      notify('error', (error as Error).message);
    } finally {
      setPending(false);
    }
  }

  return (
    <main className="guest">
      <div className="auth-panel">
        <p className="brand">Файловое хранилище</p>
        <h1>{register ? 'Регистрация' : 'Вход'}</h1>
        <form onSubmit={submit} aria-busy={pending} noValidate>
          <fieldset disabled={pending}>
            <label>Логин<input name="login" autoComplete="username" required /></label>
            {register && <label>Отображаемое имя<input name="display_name" autoComplete="name" required /></label>}
            <label>Пароль
              <input name="password" type="password" required
                autoComplete={register ? 'new-password' : 'current-password'}
                aria-describedby={register ? 'password-hint' : undefined} />
            </label>
            {register && <p className="hint" id="password-hint">Не менее четырёх символов</p>}
            <button className="primary" type="submit">{register ? 'Зарегистрироваться' : 'Войти'}</button>
          </fieldset>
        </form>
        <div className="auth-footer">
          {pending ? <p role="status">{register ? 'Создаём учётную запись…' : 'Выполняем вход…'}</p>
            : <Link to={register ? '/login' : '/register'}>
              {register ? 'Вернуться ко входу' : 'Создать учётную запись'}
            </Link>}
        </div>
      </div>
    </main>
  );
}
