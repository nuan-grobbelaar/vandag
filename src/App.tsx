import { Outlet } from 'react-router-dom';
import { AvatarSwitcher } from './views/AvatarSwitcher';

// Shell: avatar switcher + routed content (§3.3). Route definitions live in main.tsx.
export function App() {
  return (
    <div className="flex min-h-dvh flex-col bg-slate-950 text-slate-100">
      <AvatarSwitcher />
      <main className="flex-1">
        <Outlet />
      </main>
    </div>
  );
}
