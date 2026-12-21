import { useState } from 'react';
import { NavLink, Navigate, Outlet, useOutletContext } from 'react-router';
import { catalogDefaults, type CatalogSettings } from '../api/catalog';
import { useSession } from '../context/Session';

export function Workspace() {
  const { profile } = useSession();
  const [catalog, setCatalog] = useState(catalogDefaults);
  if (!profile) return <Navigate to="/login" replace />;

  return (
    <div className="workspace">
      <aside className="sidebar">
        <p className="brand">Файловое хранилище</p>
        <nav aria-label="Разделы">
          <NavLink to="/files" className="nav-link">Мои файлы</NavLink>
          <NavLink to="/trash" className="nav-link">Корзина</NavLink>
          <NavLink to="/statistics" className="nav-link">Моё хранилище</NavLink>
        </nav>
        {profile.role === 'admin' && <nav aria-label="Администрирование">
          <NavLink to="/admin/users" className="nav-link">Пользователи</NavLink>
          <NavLink to="/admin/storages" className="nav-link">Хранилища</NavLink>
          <NavLink to="/admin/settings" className="nav-link">Настройки системы</NavLink>
          <NavLink to="/admin/action-log" className="nav-link">Журнал действий</NavLink>
        </nav>}
        <nav className="account" aria-label="Учётная запись">
          <NavLink to="/profile" className="nav-link" aria-label="Мой профиль">
            <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor"
              strokeWidth="1.6" aria-hidden="true">
              <circle cx="12" cy="8" r="3.5" />
              <path d="M4.5 21v-2.5a4 4 0 0 1 4-4h7a4 4 0 0 1 4 4V21" />
            </svg>
            <span>Мой профиль</span>
          </NavLink>
        </nav>
      </aside>
      <main className="content">
        <Outlet context={{ catalog, setCatalog }} />
      </main>
    </div>
  );
}

export function useCatalogSettings() {
  return useOutletContext<{ catalog: CatalogSettings; setCatalog: (settings: CatalogSettings) => void }>();
}
