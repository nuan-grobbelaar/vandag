import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { createBrowserRouter, RouterProvider, Navigate } from 'react-router-dom';
import { registerSW } from 'virtual:pwa-register';

import { App } from './App';
import { AuthProvider, useAuth } from './auth/AuthContext';
import { LoginPage } from './auth/LoginPage';
import { DayView } from './views/DayView';
import { InboxView } from './views/InboxView';
import { DataProvider } from './data/DataContext';
import { useMembers } from './data/useMembers';
import './styles/index.css';

// "/" lands on "my" day if we know who's logged in, else the first member's
// day (kiosk), else the inbox. Real per-person default, not just a fixed tab.
function IndexRedirect() {
  const { me } = useAuth();
  const { members, loading } = useMembers();

  if (me) return <Navigate to={`/day/${me.id}`} replace />;
  if (!loading && members.length > 0) return <Navigate to={`/day/${members[0].id}`} replace />;
  if (!loading) return <Navigate to="/inbox" replace />;
  return null;
}

// Routes per §3.2/§3.3: /day/:memberId, /inbox, /login.
const router = createBrowserRouter([
  {
    path: '/login',
    element: <LoginPage />,
  },
  {
    path: '/',
    element: <App />,
    children: [
      { index: true, element: <IndexRedirect /> },
      { path: 'day/:memberId', element: <DayView /> },
      { path: 'inbox', element: <InboxView /> },
    ],
  },
], {
  future: { v7_startTransition: true },
});

registerSW({ immediate: true });

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <AuthProvider>
      <DataProvider>
        <RouterProvider router={router} />
      </DataProvider>
    </AuthProvider>
  </StrictMode>,
);
