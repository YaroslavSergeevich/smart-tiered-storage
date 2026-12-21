import { createBrowserRouter, Navigate, Outlet } from 'react-router';
import { SessionProvider, useSession } from './context/Session';
import { Workspace } from './layouts/Workspace';
import { AuthPage } from './pages/AuthPage';
import { Files } from './pages/Files';
import { ProfilePage } from './pages/ProfilePage';
import { Statistics } from './pages/Statistics';
import { Trash } from './pages/Trash';
import { Users } from './pages/Users';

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
        { path: '/files/:folderId?', element: <Files /> },
        { path: '/profile', element: <ProfilePage /> },
        { path: '/trash', element: <Trash /> },
        { path: '/statistics', element: <Statistics /> },
        { path: '/admin/users', element: <Users /> },
        { path: '*', element: <h1>Страница недоступна</h1> },
      ],
    },
  ],
}]);
