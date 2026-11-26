import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor, cleanup } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { ClientResponseError } from 'pocketbase';

const SECRET_TOKEN = 'SECRET.JWT.TOKEN';
const tokenReads = vi.fn();

vi.mock('../pb', () => ({
  pb: {
    send: vi.fn(),
    authStore: {
      get token() {
        tokenReads();
        return 'SECRET.JWT.TOKEN';
      },
    },
  },
}));

vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ me: { id: 'm1', name: 'Alex' } }),
}));

import { pb } from '../pb';
import { LinkDevicePage } from './LinkDevicePage';

const send = vi.mocked(pb.send);

const LOOKUP = { device_name: 'work-laptop', user_code: 'WDJB-MJHT', expires_at: '2030-01-01 00:00:00Z' };
const notFound = () => new ClientResponseError({ status: 404, response: {} });

function renderAt(url: string) {
  return render(
    <MemoryRouter initialEntries={[url]}>
      <LinkDevicePage />
    </MemoryRouter>,
  );
}

const codeInput = () => screen.getByPlaceholderText('XXXX-XXXX') as HTMLInputElement;

beforeEach(() => {
  cleanup();
  send.mockReset();
  tokenReads.mockClear();
});

describe('LinkDevicePage', () => {
  it('prefills the code from ?code= and normalises it', async () => {
    send.mockRejectedValue(notFound());
    renderAt('/link?code=wdjb%20mjht');
    expect(codeInput().value).toBe('WDJB-MJHT');
    await screen.findByText(/not found or expired/i);
  });

  it('normalises as you type (case, junk, vowels, dash, length)', async () => {
    const user = userEvent.setup();
    renderAt('/link');
    await user.type(codeInput(), 'wdjb mjht!!zz');
    expect(codeInput().value).toBe('WDJB-MJHT');
    await user.clear(codeInput());
    await user.type(codeInput(), 'aeiou-bc');
    expect(codeInput().value).toBe('BC');
  });

  it('looks up a prefilled code and shows device, user, code and warning', async () => {
    send.mockResolvedValueOnce(LOOKUP);
    renderAt('/link?code=WDJB-MJHT');
    await screen.findByText('work-laptop');
    expect(send).toHaveBeenCalledWith('/api/vandag/device/lookup', {
      method: 'GET',
      query: { code: 'WDJB-MJHT' },
    });
    expect(screen.getByText('Alex')).toBeTruthy();
    expect(screen.getByText('WDJB-MJHT')).toBeTruthy();
    expect(document.body.textContent).toMatch(/only approve if you started this on your own device/);
    expect(screen.getByRole('button', { name: 'Approve' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Deny' })).toBeTruthy();
  });

  it('shows "Code not found or expired" when lookup 404s', async () => {
    send.mockRejectedValueOnce(notFound());
    renderAt('/link?code=WDJB-MJHT');
    await screen.findByText('Code not found or expired.');
    expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull();
  });

  it('Approve sends user_code + approve:true and shows the done state', async () => {
    const user = userEvent.setup();
    send.mockResolvedValueOnce(LOOKUP).mockResolvedValueOnce({});
    renderAt('/link?code=WDJB-MJHT');
    await user.click(await screen.findByRole('button', { name: 'Approve' }));
    expect(send).toHaveBeenLastCalledWith('/api/vandag/device/approve', {
      method: 'POST',
      body: { user_code: 'WDJB-MJHT', approve: true },
    });
    await screen.findByText(/you can close this tab and return to the terminal/);
    expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull();
  });

  it('Deny sends approve:false and shows the denied state', async () => {
    const user = userEvent.setup();
    send.mockResolvedValueOnce(LOOKUP).mockResolvedValueOnce({});
    renderAt('/link?code=WDJB-MJHT');
    await user.click(await screen.findByRole('button', { name: 'Deny' }));
    expect(send).toHaveBeenLastCalledWith('/api/vandag/device/approve', {
      method: 'POST',
      body: { user_code: 'WDJB-MJHT', approve: false },
    });
    await screen.findByText('Denied.');
  });

  it('shows not-found if approve 404s (expired mid-flight)', async () => {
    const user = userEvent.setup();
    send.mockResolvedValueOnce(LOOKUP).mockRejectedValueOnce(notFound());
    renderAt('/link?code=WDJB-MJHT');
    await user.click(await screen.findByRole('button', { name: 'Approve' }));
    await screen.findByText('Code not found or expired.');
  });

  it('never sends anything for a hand-typed code until the user clicks, and never approves without a click', async () => {
    const user = userEvent.setup();
    send.mockResolvedValueOnce(LOOKUP);
    renderAt('/link');
    await user.type(codeInput(), 'WDJBMJHT');
    expect(codeInput().value).toBe('WDJB-MJHT');
    expect(send).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Continue' }));
    await screen.findByText('work-laptop');
    expect(send).toHaveBeenCalledTimes(1);
    expect(send.mock.calls[0][0]).toBe('/api/vandag/device/lookup');
  });

  it('a prefilled link only does the read-only lookup; approve is never called without a click', async () => {
    send.mockResolvedValueOnce(LOOKUP);
    renderAt('/link?code=WDJB-MJHT');
    await screen.findByText('work-laptop');
    await new Promise((r) => setTimeout(r, 20));
    expect(send.mock.calls.map((c) => c[0])).toEqual(['/api/vandag/device/lookup']);
  });

  it('does not look up an incomplete prefilled code', async () => {
    renderAt('/link?code=WDJB');
    await new Promise((r) => setTimeout(r, 20));
    expect(send).not.toHaveBeenCalled();
  });

  it('never reads or displays the auth token (§9.1)', async () => {
    const user = userEvent.setup();
    send.mockResolvedValueOnce(LOOKUP).mockResolvedValueOnce({});
    renderAt('/link?code=WDJB-MJHT');
    await user.click(await screen.findByRole('button', { name: 'Approve' }));
    await screen.findByText(/close this tab/);
    expect(tokenReads).not.toHaveBeenCalled();
    expect(document.body.innerHTML).not.toContain(SECRET_TOKEN);
    expect(JSON.stringify(send.mock.calls)).not.toContain(SECRET_TOKEN);
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2));
  });
});
