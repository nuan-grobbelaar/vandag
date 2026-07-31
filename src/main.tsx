import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { createBrowserRouter, RouterProvider, Navigate } from 'react-router-dom';
import { registerSW } from 'virtual:pwa-register';

import { App } from './App';
import { AuthProvider } from './auth/AuthContext';
import { LoginPage } from './auth/LoginPage';
import { DayView } from './views/DayView';
import { InboxView } from './views/InboxView';
import './styles/index.css';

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
      { index: true, element: <Navigate to="/inbox" replace /> },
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
      <RouterProvider router={router} />
    </AuthProvider>
  </StrictMode>,
);
