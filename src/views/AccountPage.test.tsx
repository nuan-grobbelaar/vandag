import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { ClientResponseError } from 'pocketbase';

const a = vi.hoisted(() => ({
  auth: {} as Record<string, unknown>,
  switchSpace: vi.fn(),
  createSpace: vi.fn(),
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
import { setActiveSpace } from '../data/queueScope';
import { list } from '../data/writeQueue';

const HOME = { id: 'hhhhhhhhhhhhhh1', name: 'Home', timezone: 'Europe/London' };
const WORK = { id: 'hhhhhhhhhhhhhh2', name: 'Work', timezone: 'UTC' };

function setAuth(over: Record<string, unknown> = {}) {
  a.auth = {
    isKiosk: false,
    email: 'alex@example.com',
    space: HOME,
    spaces: [HOME],
    needsSpaceChoice: false,
    me: { id: 'm1', name: 'Alex' },
    switchSpace: a.switchSpace,
    createSpace: a.createSpace,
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
  setActiveSpace(HOME.id);
  setAuth();
  a.switchSpace.mockResolvedValue(undefined);
  a.createSpace.mockResolvedValue(undefined);
});
afterEach(cleanup);

describe('AccountPage rows', () => {
  it('shows who is signed in, the space with its member count, the connection and pending writes', async () => {
    renderPage();
    expect(screen.getByText('alex@example.com')).toBeTruthy();
    expect(screen.getByText('Home · 3 members')).toBeTruthy();
    expect(screen.getByText('Live')).toBeTruthy();
    expect(screen.getByText('Pending writes').nextSibling?.textContent).toBe('0');
    expect(screen.getByRole('button', { name: 'Sign out' })).toBeTruthy();
  });

  it('says offline, and counts the active space’s pending writes (others noted apart)', async () => {
    a.offline = true;
    await memoryQueue.enqueue({ action: 'update', recordId: 'r1', data: {}, household: HOME.id });
    await memoryQueue.enqueue({ action: 'update', recordId: 'r2', data: {}, household: WORK.id });
    renderPage();
    expect(screen.getByText('Offline')).toBeTruthy();
    await screen.findByText('+1 in other spaces');
    expect(screen.getByText('Pending writes').nextSibling?.textContent).toContain('1');
  });

  it('a single space has no switcher', () => {
    renderPage();
    expect(screen.queryByText(/switch space/i)).toBeNull();
  });

  it('the kiosk has no account page', () => {
    setAuth({ isKiosk: true });
    renderPage();
    expect(screen.getByText('home page')).toBeTruthy();
  });
});

describe('AccountPage switcher', () => {
  beforeEach(() => setAuth({ spaces: [HOME, WORK] }));

  it('lists the spaces, marks the active one, and switches then goes home', async () => {
    const user = userEvent.setup();
    renderPage();
    expect(screen.getByRole('button', { name: 'Home' }).getAttribute('aria-pressed')).toBe('true');
    expect(screen.getByRole('button', { name: 'Work' }).getAttribute('aria-pressed')).toBe('false');
    await user.click(screen.getByRole('button', { name: 'Work' }));
    expect(a.switchSpace).toHaveBeenCalledWith(WORK.id);
    await screen.findByText('home page');
  });

  it('with the choice still pending, nothing is marked and the page explains', async () => {
    setAuth({ spaces: [HOME, WORK], needsSpaceChoice: true });
    const user = userEvent.setup();
    renderPage();
    expect(screen.getByRole('status').textContent).toContain('several spaces');
    expect(screen.getByRole('button', { name: 'Home' }).getAttribute('aria-pressed')).toBe('false');
    await user.click(screen.getByRole('button', { name: 'Home' })); // confirming the shown one settles it
    expect(a.switchSpace).toHaveBeenCalledWith(HOME.id);
  });

  it('clicking the active space does nothing', async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole('button', { name: 'Home' }));
    expect(a.switchSpace).not.toHaveBeenCalled();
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
    await screen.findByText('+1 in other spaces');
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

describe('AccountPage create space', () => {
  async function openForm() {
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole('button', { name: '+ Create space' }));
    return user;
  }
  const field = (label: string) => screen.getByLabelText(label) as HTMLInputElement;

  it('the form starts with your name and this device’s time zone', async () => {
    await openForm();
    expect(field('Your name there').value).toBe('Alex');
    expect(field('Time zone').value).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC');
    expect(field('Space name').value).toBe('');
  });

  it('creates, tells you, and goes home', async () => {
    const user = await openForm();
    await user.type(field('Space name'), '  Cabin ');
    await user.clear(field('Time zone'));
    await user.type(field('Time zone'), 'Europe/Paris');
    await user.click(screen.getByRole('button', { name: 'Create space' }));
    expect(a.createSpace).toHaveBeenCalledWith({ name: 'Cabin', member_name: 'Alex', timezone: 'Europe/Paris' });
    await screen.findByText('home page');
    expect(a.notify).toHaveBeenCalledWith('Created “Cabin”');
  });

  it.each([
    ['an empty space name', '', 'Alex', 'Europe/Paris', 'Enter a space name.'],
    ['an empty member name', 'Cabin', '  ', 'Europe/Paris', 'Enter your name.'],
    ['a name that is too long', 'x'.repeat(65), 'Alex', 'Europe/Paris', 'at most 64 characters'],
    ['a control character', 'Ca\u0007bin', 'Alex', 'Europe/Paris', 'not allowed'],
    ['a made-up time zone', 'Cabin', 'Alex', 'Mars/Olympus', 'time zone'],
    ['a time zone of the wrong shape', 'Cabin', 'Alex', 'local', 'time zone'],
  ])('refuses %s without calling the server', async (_what, name, member, zone, message) => {
    const user = await openForm();
    // set the values directly: the inputs' maxLength would cut typing short at 64
    fireEvent.change(field('Space name'), { target: { value: name } });
    fireEvent.change(field('Your name there'), { target: { value: member } });
    fireEvent.change(field('Time zone'), { target: { value: zone } });
    await user.click(screen.getByRole('button', { name: 'Create space' }));
    expect(screen.getByRole('alert').textContent).toContain(message);
    expect(a.createSpace).not.toHaveBeenCalled();
  });

  it('shows the server’s refusal and stays on the form', async () => {
    a.createSpace.mockRejectedValue(
      new ClientResponseError({ status: 400, response: { error: 'too_many_spaces', message: 'You can be in at most 10 spaces.' } }),
    );
    const user = await openForm();
    await user.type(field('Space name'), 'Cabin');
    await user.click(screen.getByRole('button', { name: 'Create space' }));
    expect((await screen.findByRole('alert')).textContent).toBe('You can be in at most 10 spaces.');
    expect(screen.queryByText('home page')).toBeNull();
    expect((screen.getByRole('button', { name: 'Create space' }) as HTMLButtonElement).disabled).toBe(false);
  });

  it('says so when the server cannot be reached, and for any other failure', async () => {
    a.createSpace.mockRejectedValueOnce(new ClientResponseError({ status: 0, response: {} }));
    const user = await openForm();
    await user.type(field('Space name'), 'Cabin');
    await user.click(screen.getByRole('button', { name: 'Create space' }));
    expect((await screen.findByRole('alert')).textContent).toContain('Could not reach the server');
    a.createSpace.mockRejectedValueOnce(new Error('boom'));
    await user.click(screen.getByRole('button', { name: 'Create space' }));
    await waitFor(() => expect(screen.getByRole('alert').textContent).toBe('Could not create the space.'));
  });

  it('Cancel closes the form', async () => {
    const user = await openForm();
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.getByRole('button', { name: '+ Create space' })).toBeTruthy();
  });
});
