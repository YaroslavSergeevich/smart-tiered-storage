import { createContext, useContext, useEffect, useState } from 'react';
import { Outlet } from 'react-router';
import { ApiError, request, type Profile, type RequestOptions } from '../api/client';

type Notice = { kind: 'success' | 'error'; text: string };
type Session = {
  profile: Profile | null;
  setProfile: (profile: Profile | null) => void;
  notify: (kind: Notice['kind'], text: string) => void;
  protectedRequest: <T>(path: `/${string}`, options?: RequestOptions) => Promise<T>;
  protectedAction: <T>(action: () => Promise<T>, signal?: AbortSignal) => Promise<T>;
};

const SessionContext = createContext<Session | null>(null);

export function useSession() {
  const session = useContext(SessionContext);
  if (!session) throw new Error('Контекст сессии недоступен.');
  return session;
}

export function SessionProvider() {
  const [profile, setProfile] = useState<Profile | null>(null);
  const [check, setCheck] = useState<'loading' | 'ready' | 'failed'>('loading');
  const [attempt, setAttempt] = useState(0);
  const [notice, setNotice] = useState<Notice | null>(null);

  function notify(kind: Notice['kind'], text: string) {
    setNotice({ kind, text });
  }

  function clearSession(error: ApiError, initial = false) {
    setProfile(null);
    if (error.code === 'SESSION_EXPIRED') {
      notify('error', 'Срок действия сессии истёк. Войдите снова');
    } else if (!initial) {
      notify('error', 'Требуется вход в систему.');
    }
  }

  useEffect(() => {
    const controller = new AbortController();
    request<Profile>('/profile', { signal: controller.signal })
      .then((profile) => {
        if (controller.signal.aborted) return;
        setProfile(profile);
        setCheck('ready');
      })
      .catch((error) => {
        if (controller.signal.aborted) return;
        if (error instanceof ApiError && error.status === 401) {
          clearSession(error, true);
          setCheck('ready');
        } else {
          setCheck('failed');
          notify('error', error.message);
        }
      });
    return () => controller.abort();
  }, [attempt]);

  useEffect(() => {
    if (notice?.kind !== 'success') return;
    const timeout = window.setTimeout(() => setNotice(null), 4000);
    return () => window.clearTimeout(timeout);
  }, [notice]);

  function protectedRequest<T>(path: `/${string}`, options?: RequestOptions): Promise<T> {
    return protectedAction(() => request<T>(path, options), options?.signal);
  }

  async function protectedAction<T>(action: () => Promise<T>, signal?: AbortSignal): Promise<T> {
    try {
      return await action();
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) clearSession(error);
      if (error instanceof ApiError && error.status === 403) {
        try {
          setProfile(await request<Profile>('/profile', { signal }));
        } catch (refreshError) {
          if (refreshError instanceof ApiError && refreshError.status === 401) {
            clearSession(refreshError);
            throw refreshError;
          }
          throw refreshError;
        }
      }
      throw error;
    }
  }

  return (
    <SessionContext.Provider value={{ profile, setProfile, notify, protectedRequest, protectedAction }}>
      <div className="notices">
        <div role="status">{notice?.kind === 'success' && <p className="notice success">{notice.text}</p>}</div>
        <div role="alert">{notice?.kind === 'error' && <p className="notice error">{notice.text}</p>}</div>
        {notice?.kind === 'error' &&
          <button type="button" className="notice-dismiss" aria-label="Закрыть уведомление"
            onClick={() => setNotice(null)}>×</button>}
      </div>
      {check === 'loading' && <main className="guest"><p role="status">Проверяем сессию…</p></main>}
      {check === 'failed' && (
        <main className="guest">
          <h1>Не удалось проверить сессию</h1>
          <button type="button" onClick={() => {
            setNotice(null);
            setCheck('loading');
            setAttempt(attempt + 1);
          }}>Повторить</button>
        </main>
      )}
      {check === 'ready' && <Outlet />}
    </SessionContext.Provider>
  );
}
