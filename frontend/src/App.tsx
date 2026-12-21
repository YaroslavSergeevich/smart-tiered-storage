import { createBrowserRouter, Navigate, Outlet } from 'react-router';
import { SessionProvider, useSession } from './context/Session';
import { Workspace } from './layouts/Workspace';
import { AuthPage } from './pages/AuthPage';
import { FilesRootPage } from './pages/FilesRootPage';
import { ProfilePage } from './pages/ProfilePage';

function GuestOnly() {
  const { profile } = useSession();
  return profile ? <Navigate to="/files" replace /> : <Outlet />;
}

export const router = createBrowserRouter([{
  element: <SessionProvider />,
  children: [
    {
      element: <GuestOnly />,
      children: [
        { path: '/login', element: <AuthPage key="login" /> },
        { path: '/register', element: <AuthPage key="register" register /> },
      ],
    },
    {
      element: <Workspace />,
      children: [
        { index: true, element: <Navigate to="/files" replace /> },
        { path: '/files', element: <FilesRootPage /> },
        { path: '/profile', element: <ProfilePage /> },
        { path: '*', element: <h1>Страница недоступна</h1> },
      ],
    },
  ],
}]);
