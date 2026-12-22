import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { App } from './App';

afterEach(() => { cleanup(); vi.unstubAllGlobals(); localStorage.clear(); });

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

function stub(me: () => Response | Promise<Response>, routes: Record<string, () => Response | Promise<Response>> = {}) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url === '/api/auth/me') return me();
    if (url === '/api/settings') return json({ app_name: 'KyYard' });
    if (routes[url]) return routes[url]();
    return new Promise<Response>(() => {}); // page data and the sign-in CAPTCHA are not under test
  });
  vi.stubGlobal('fetch', fetchMock);
  return fetchMock;
}

for (const [name, me] of [
  ['a 503 from the server', () => json({ error: 'KyYard is temporarily unavailable; try again', code: 'unavailable' }, 503)],
  ['a 504 from the proxy', () => new Response('', { status: 504 })],
  ['no answer', () => Promise.reject(new TypeError('Failed to fetch'))],
] as const) {
  it(`keeps the user signed in on ${name} and retries`, async () => {
    localStorage.setItem('ky_theme', 'nord');
    let down = true;
    stub(() => (down ? me() : json({ authenticated: true, user: { id: 'u1', username: 'ada', role: 'admin', sso_provider: 'local' } })));
    render(<App />);
    expect((await screen.findByRole('alert')).textContent).toContain('You have not been signed out');
    expect(screen.queryByLabelText('Username')).toBeNull();
    expect(localStorage.getItem('ky_theme')).toBe('nord');
    down = false;
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect((await screen.findAllByRole('button', { name: 'Sign out' })).length).toBeGreaterThan(0);
    expect(screen.queryByText(/temporarily unavailable/)).toBeNull();
  });
}

it('shows the sign-in form only for a definite authenticated:false', async () => {
  stub(() => json({ authenticated: false }));
  render(<App />);
  expect(await screen.findByLabelText('Username')).toBeTruthy();
  expect(screen.queryByText(/temporarily unavailable/)).toBeNull();
});

it('stays signed in when sign-out does not reach the server, and signs out on a retry', async () => {
  let logout = json({ error: 'KyYard is temporarily unavailable; try again', code: 'unavailable' }, 503);
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url === '/api/auth/me') return json({ authenticated: true, user: { id: 'u1', username: 'ada', role: 'admin', sso_provider: 'local' } });
    if (url === '/api/settings') return json({ app_name: 'KyYard' });
    if (url === '/api/auth/logout') return logout;
    return new Promise<Response>(() => {});
  }));
  render(<App />);
  fireEvent.click((await screen.findAllByRole('button', { name: 'Sign out' }))[0]);
  expect((await screen.findByRole('alert')).textContent).toContain("You're not signed out yet");
  logout = json({ logged_out: true });
  fireEvent.click(screen.getAllByRole('button', { name: 'Sign out' })[0]);
  expect(await screen.findByLabelText('Username')).toBeTruthy();
});

const ada = { id: 'u1', username: 'ada', role: 'admin', sso_provider: 'local' };

for (const [name, meAfter, signedOut, logouts] of [
  ['/me restores the CSRF cookie', () => json({ authenticated: true, user: ada }), true, 2],
  ['/me says signed out', () => json({ authenticated: false }), true, 1],
  ['/me is unavailable', () => json({ error: 'KyYard is temporarily unavailable; try again', code: 'unavailable' }, 503), false, 1],
] as const) {
  it(`answers a sign-out refused for a lost CSRF cookie when ${name}`, async () => {
    let refused = false;
    const fetchMock = stub(() => (refused ? meAfter() : json({ authenticated: true, user: ada })), {
      '/api/auth/logout': () => {
        if (refused) return json({ logged_out: true });
        refused = true;
        return json({ error: 'Invalid CSRF token' }, 403);
      },
    });
    render(<App />);
    fireEvent.click((await screen.findAllByRole('button', { name: 'Sign out' }))[0]);
    if (signedOut) {
      expect(await screen.findByLabelText('Username')).toBeTruthy();
    } else {
      expect((await screen.findByRole('alert')).textContent).toContain("You're not signed out yet");
      expect(screen.queryByLabelText('Username')).toBeNull();
    }
    const calls = fetchMock.mock.calls.map(([input]) => String(input));
    expect(calls.filter((u) => u === '/api/auth/logout')).toHaveLength(logouts);
    expect(calls.filter((u) => u === '/api/auth/me')).toHaveLength(2);
  });
}

// A 401 from sign-out may come from something in front of the app: it signs out only when
// /me then says authenticated:false.
for (const [name, logouts, mes, signedOut] of [
  ['401, then /me says signed out', [401], [false], true],
  ['401 while /me still says signed in', [401], [true], false],
  ['403, retry, 401, then /me says signed out', [403, 401], [true, false], true],
  ['403, retry, 401 while /me still says signed in', [403, 401], [true, true], false],
] as const) {
  it(`answers a sign-out that gets ${name}`, async () => {
    let logoutCalls = 0;
    let meCalls = 0;
    const fetchMock = stub(() => {
      meCalls += 1;
      if (meCalls === 1) return json({ authenticated: true, user: ada });
      const authenticated = mes[Math.min(meCalls - 2, mes.length - 1)];
      return json(authenticated ? { authenticated, user: ada } : { authenticated });
    }, {
      '/api/auth/logout': () => json({ error: 'refused' }, logouts[Math.min(logoutCalls++, logouts.length - 1)]),
    });
    render(<App />);
    fireEvent.click((await screen.findAllByRole('button', { name: 'Sign out' }))[0]);
    if (signedOut) {
      expect(await screen.findByLabelText('Username')).toBeTruthy();
    } else {
      expect((await screen.findByRole('alert')).textContent).toContain("You're not signed out yet");
      expect(screen.queryByLabelText('Username')).toBeNull();
    }
    const calls = fetchMock.mock.calls.map(([input]) => String(input));
    expect(calls.filter((u) => u === '/api/auth/logout')).toHaveLength(logouts.length);
    expect(calls.filter((u) => u === '/api/auth/me')).toHaveLength(1 + mes.length);
  });
}
