// The shell with several households: the account link, the "choose" banner,
// and the wall tablet (kiosk) staying as it was (docs/tui-design.md §11.10.2).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';

const a = vi.hoisted(() => ({ auth: {} as Record<string, unknown> }));

vi.mock('./auth/AuthContext', () => ({ useAuth: () => a.auth }));
vi.mock('./data/useMembers', () => ({ useMembers: () => ({ members: [], loading: false, offline: false }) }));
vi.mock('./data/useTasks', () => ({ useTasks: () => ({ tasks: [], loading: false, offline: false }) }));
vi.mock('./data/UpdatesContext', () => ({ useUpdates: () => ({ newTasks: [], markSeen: () => {} }) }));
vi.mock('./kiosk/KioskCycler', () => ({ KioskCycler: () => <p>kiosk cycler</p> }));

import { App } from './App';

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/" element={<App />}>
          <Route path="inbox" element={<p>inbox page</p>} />
          <Route path="account" element={<p>account page</p>} />
        </Route>
      </Routes>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  a.auth = {
    isAuthenticated: true,
    ready: true,
    isKiosk: false,
    needsHouseholdChoice: false,
    household: { id: 'h1', name: 'Home' },
  };
});
afterEach(cleanup);

describe('App shell', () => {
  it('links to the account page, and titles it', () => {
    renderAt('/account');
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('ACCOUNT');
    expect(screen.getByRole('link', { name: 'Account' }).getAttribute('href')).toBe('/account');
    expect(screen.getByRole('button', { name: /back/i })).toBeTruthy();
  });

  it('one household, nothing pending: no choose banner', () => {
    renderAt('/inbox');
    expect(screen.queryByText(/you are in several/i)).toBeNull();
  });

  it('several households and no saved choice: a banner names the one shown and links to the account page', () => {
    a.auth = { ...a.auth, needsHouseholdChoice: true };
    renderAt('/inbox');
    const banner = screen.getByText(/Showing Home — you are in several/);
    expect(banner.closest('a')?.getAttribute('href')).toBe('/account');
  });

  it('no banner on the account page itself (the switcher is right there)', () => {
    a.auth = { ...a.auth, needsHouseholdChoice: true };
    renderAt('/account');
    expect(screen.queryByText(/you are in several/i)).toBeNull();
  });

  it('kiosk: no account link and no banner, the cycler still runs', () => {
    a.auth = { ...a.auth, isKiosk: true, needsHouseholdChoice: true };
    renderAt('/inbox');
    expect(screen.queryByRole('link', { name: 'Account' })).toBeNull();
    expect(screen.queryByText(/you are in several/i)).toBeNull();
    expect(screen.getByText('kiosk cycler')).toBeTruthy();
    expect(screen.getByText('inbox page')).toBeTruthy();
  });
});
