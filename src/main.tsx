import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { createBrowserRouter, RouterProvider, Navigate } from 'react-router-dom';

import { App } from './App';
import { AuthProvider, useAuth } from './auth/AuthContext';
import { LoginPage } from './auth/LoginPage';
import { DayView } from './views/DayView';
import { AllTasksView } from './views/AllTasksView';
import { InboxView } from './views/InboxView';
import { TaskPage } from './views/TaskPage';
import { NewTaskPage } from './views/NewTaskPage';
import { UpdatesView } from './views/UpdatesView';
import { LinkDevicePage } from './views/LinkDevicePage';
import { AccountPage } from './views/AccountPage';
import { DataProvider } from './data/DataContext';
import { ToastProvider } from './data/ToastContext';
import { WriteQueueProvider } from './data/WriteQueueContext';
import { UpdatesProvider } from './data/UpdatesContext';
import { useMembers } from './data/useMembers';
import { disableZoom } from './pwa/disableZoom';
import { registerServiceWorker } from './pwa/registerServiceWorker';
import './styles/index.css';

disableZoom();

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
      { path: 'day/:memberId/all', element: <AllTasksView /> },
      { path: 'inbox', element: <InboxView /> },
      { path: 'task/new', element: <NewTaskPage /> },
      { path: 'task/:taskId', element: <TaskPage /> },
      { path: 'updates', element: <UpdatesView /> },
      { path: 'link', element: <LinkDevicePage /> },
      { path: 'account', element: <AccountPage /> },
    ],
  },
], {
  future: { v7_startTransition: true },
});

registerServiceWorker();

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <AuthProvider>
      <ToastProvider>
        <DataProvider>
          <WriteQueueProvider>
            <UpdatesProvider>
              <RouterProvider router={router} />
            </UpdatesProvider>
          </WriteQueueProvider>
        </DataProvider>
      </ToastProvider>
    </AuthProvider>
  </StrictMode>,
);
