import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { ClientResponseError } from 'pocketbase';

const a = vi.hoisted(() => ({
  auth: {} as Record<string, unknown>,
  switchHousehold: vi.fn(),
  createHousehold: vi.fn(),
  logout: vi.fn(),
  offline: false,
  members: [{ id: 'm1' }, { id: 'm2' }, { id: 'm3' }],
  notify: vi.fn(),
}));

vi.mock('../auth/AuthContext', () => ({ useAuth: () => a.auth }));
vi.mock('../data/useMembers', () => ({ useMembers: () => ({ members: a.members, loading: false, offline: a.offline }) }));
vi.mock('../data/ToastContext', () => ({ useToast: () => ({ notify: a.notify }) }));
vi.mock('../data/writeQueue', async () => (await import('../data/queueTestkit')).memoryQueue);

import { AccountPage } from './AccountPage';
import { memoryQueue, resetMemoryQueue } from '../data/queueTestkit';
import { setActiveHousehold } from '../data/queueScope';
import { list } from '../data/writeQueue';

const HOME = { id: 'hhhhhhhhhhhhhh1', name: 'Home', timezone: 'Europe/London' };
const WORK = { id: 'hhhhhhhhhhhhhh2', name: 'Work', timezone: 'UTC' };

function setAuth(over: Record<string, unknown> = {}) {
  a.auth = {
    isKiosk: false,
    email: 'alex@example.com',
    household: HOME,
    households: [HOME],
    needsHouseholdChoice: false,
    me: { id: 'm1', name: 'Alex' },
    switchHousehold: a.switchHousehold,
    createHousehold: a.createHousehold,
    logout: a.logout,
    ...over,
  };
}

function renderPage() {
  return render(
    <MemoryRouter initialEntries={['/account']}>
      <Routes>
        <Route path="/account" element={<AccountPage />} />
        <Route path="/" element={<p>home page</p>} />
      </Routes>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  vi.resetAllMocks();
  a.offline = false;
  resetMemoryQueue();
  setActiveHousehold(HOME.id);
  setAuth();
  a.switchHousehold.mockResolvedValue(undefined);
  a.createHousehold.mockResolvedValue(undefined);
});
afterEach(cleanup);

describe('AccountPage rows', () => {
  it('shows who is signed in, the household with its member count, the connection and pending writes', async () => {
    renderPage();
    expect(screen.getByText('alex@example.com')).toBeTruthy();
    expect(screen.getByText('Home · 3 members')).toBeTruthy();
    expect(screen.getByText('Live')).toBeTruthy();
    expect(screen.getByText('Pending writes').nextSibling?.textContent).toBe('0');
    expect(screen.getByRole('button', { name: 'Sign out' })).toBeTruthy();
  });

  it('says offline, and counts the active household’s pending writes (others noted apart)', async () => {
    a.offline = true;
    await memoryQueue.enqueue({ action: 'update', recordId: 'r1', data: {}, household: HOME.id });
    await memoryQueue.enqueue({ action: 'update', recordId: 'r2', data: {}, household: WORK.id });
    renderPage();
    expect(screen.getByText('Offline')).toBeTruthy();
    await screen.findByText('+1 in other households');
    expect(screen.getByText('Pending writes').nextSibling?.textContent).toContain('1');
  });

  it('a single household has no switcher', () => {
    renderPage();
    expect(screen.queryByText(/switch household/i)).toBeNull();
  });

  it('the kiosk has no account page', () => {
    setAuth({ isKiosk: true });
    renderPage();
    expect(screen.getByText('home page')).toBeTruthy();
  });
});

describe('AccountPage switcher', () => {
  beforeEach(() => setAuth({ households: [HOME, WORK] }));

  it('lists the households, marks the active one, and switches then goes home', async () => {
    const user = userEvent.setup();
    renderPage();
    expect(screen.getByRole('button', { name: 'Home' }).getAttribute('aria-pressed')).toBe('true');
    expect(screen.getByRole('button', { name: 'Work' }).getAttribute('aria-pressed')).toBe('false');
    await user.click(screen.getByRole('button', { name: 'Work' }));
    expect(a.switchHousehold).toHaveBeenCalledWith(WORK.id);
    await screen.findByText('home page');
  });

  it('with the choice still pending, nothing is marked and the page explains', async () => {
    setAuth({ households: [HOME, WORK], needsHouseholdChoice: true });
    const user = userEvent.setup();
    renderPage();
    expect(screen.getByRole('status').textContent).toContain('several households');
    expect(screen.getByRole('button', { name: 'Home' }).getAttribute('aria-pressed')).toBe('false');
    await user.click(screen.getByRole('button', { name: 'Home' })); // confirming the shown one settles it
    expect(a.switchHousehold).toHaveBeenCalledWith(HOME.id);
  });

  it('clicking the active household does nothing', async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole('button', { name: 'Home' }));
    expect(a.switchHousehold).not.toHaveBeenCalled();
  });
});

describe('AccountPage sign out', () => {
  it('signs out straight away with nothing pending', async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole('button', { name: 'Sign out' }));
    expect(a.logout).toHaveBeenCalledTimes(1);
  });

  it('with pending writes it asks first, naming the count, and Cancel keeps everything', async () => {
    await memoryQueue.enqueue({ action: 'update', recordId: 'r1', data: {}, household: HOME.id });
    await memoryQueue.enqueue({ action: 'update', recordId: 'r2', data: {}, household: WORK.id });
    const user = userEvent.setup();
    renderPage();
    await screen.findByText('+1 in other households');
    await user.click(screen.getByRole('button', { name: 'Sign out' }));
    expect(screen.getByRole('alert').textContent).toBe('2 unsent changes will be lost.');
    expect(a.logout).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(a.logout).not.toHaveBeenCalled();
    expect(await list()).toHaveLength(2);
  });

  it('confirming discards the queue and signs out', async () => {
    await memoryQueue.enqueue({ action: 'update', recordId: 'r1', data: {}, household: HOME.id });
    const user = userEvent.setup();
    renderPage();
    await waitFor(() => expect(screen.getByText('Pending writes').nextSibling?.textContent).toBe('1'));
    await user.click(screen.getByRole('button', { name: 'Sign out' }));
    expect(screen.getByRole('alert').textContent).toBe('1 unsent change will be lost.');
    await user.click(screen.getByRole('button', { name: 'Sign out anyway' }));
    await waitFor(() => expect(a.logout).toHaveBeenCalledTimes(1));
    expect(await list()).toEqual([]);
  });
});

describe('AccountPage sign out failure', () => {
  it('stays signed in and says so when the queue cannot be discarded', async () => {
    await memoryQueue.enqueue({ action: 'update', recordId: 'r1', data: {}, household: HOME.id });
    const spy = vi.spyOn(memoryQueue, 'clearQueue').mockRejectedValue(new Error('idb'));
    const user = userEvent.setup();
    renderPage();
    await waitFor(() => expect(screen.getByText('Pending writes').nextSibling?.textContent).toBe('1'));
    await user.click(screen.getByRole('button', { name: 'Sign out' }));
    await user.click(screen.getByRole('button', { name: 'Sign out anyway' }));
    await waitFor(() => expect(screen.getByText(/still signed in/i)).toBeTruthy());
    expect(a.logout).not.toHaveBeenCalled();
    expect(await list()).toHaveLength(1);
    spy.mockRestore();
  });
});

describe('AccountPage create household', () => {
  async function openForm() {
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole('button', { name: '+ Create household' }));
    return user;
  }
  const field = (label: string) => screen.getByLabelText(label) as HTMLInputElement;

  it('the form starts with your name and this device’s time zone', async () => {
    await openForm();
    expect(field('Your name there').value).toBe('Alex');
    expect(field('Time zone').value).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC');
    expect(field('Household name').value).toBe('');
  });

  it('creates, tells you, and goes home', async () => {
    const user = await openForm();
    await user.type(field('Household name'), '  Cabin ');
    await user.clear(field('Time zone'));
    await user.type(field('Time zone'), 'Europe/Paris');
    await user.click(screen.getByRole('button', { name: 'Create household' }));
    expect(a.createHousehold).toHaveBeenCalledWith({ name: 'Cabin', member_name: 'Alex', timezone: 'Europe/Paris' });
    await screen.findByText('home page');
    expect(a.notify).toHaveBeenCalledWith('Created “Cabin”');
  });

  it.each([
    ['an empty household name', '', 'Alex', 'Europe/Paris', 'Enter a household name.'],
    ['an empty member name', 'Cabin', '  ', 'Europe/Paris', 'Enter your name.'],
    ['a name that is too long', 'x'.repeat(65), 'Alex', 'Europe/Paris', 'at most 64 characters'],
    ['a control character', 'Ca\u0007bin', 'Alex', 'Europe/Paris', 'not allowed'],
    ['a made-up time zone', 'Cabin', 'Alex', 'Mars/Olympus', 'time zone'],
    ['a time zone of the wrong shape', 'Cabin', 'Alex', 'local', 'time zone'],
  ])('refuses %s without calling the server', async (_what, name, member, zone, message) => {
    const user = await openForm();
    // set the values directly: the inputs' maxLength would cut typing short at 64
    fireEvent.change(field('Household name'), { target: { value: name } });
    fireEvent.change(field('Your name there'), { target: { value: member } });
    fireEvent.change(field('Time zone'), { target: { value: zone } });
    await user.click(screen.getByRole('button', { name: 'Create household' }));
    expect(screen.getByRole('alert').textContent).toContain(message);
    expect(a.createHousehold).not.toHaveBeenCalled();
  });

  it('shows the server’s refusal and stays on the form', async () => {
    a.createHousehold.mockRejectedValue(
      new ClientResponseError({ status: 400, response: { error: 'too_many_households', message: 'You can be in at most 10 households.' } }),
    );
    const user = await openForm();
    await user.type(field('Household name'), 'Cabin');
    await user.click(screen.getByRole('button', { name: 'Create household' }));
    expect((await screen.findByRole('alert')).textContent).toBe('You can be in at most 10 households.');
    expect(screen.queryByText('home page')).toBeNull();
    expect((screen.getByRole('button', { name: 'Create household' }) as HTMLButtonElement).disabled).toBe(false);
  });

  it('says so when the server cannot be reached, and for any other failure', async () => {
    a.createHousehold.mockRejectedValueOnce(new ClientResponseError({ status: 0, response: {} }));
    const user = await openForm();
    await user.type(field('Household name'), 'Cabin');
    await user.click(screen.getByRole('button', { name: 'Create household' }));
    expect((await screen.findByRole('alert')).textContent).toContain('Could not reach the server');
    a.createHousehold.mockRejectedValueOnce(new Error('boom'));
    await user.click(screen.getByRole('button', { name: 'Create household' }));
    await waitFor(() => expect(screen.getByRole('alert').textContent).toBe('Could not create the household.'));
  });

  it('Cancel closes the form', async () => {
    const user = await openForm();
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.getByRole('button', { name: '+ Create household' })).toBeTruthy();
  });
});
