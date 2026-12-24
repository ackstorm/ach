// App.test.tsx — smoke tests for the 5-state shell driver (Task 2.4).
//
// Strategy: drive the driver by setting the Zustand stores DIRECTLY via
// setState (no real fetch). The boot effect's loadSession/loadConfig are
// replaced with vi.fn() spies so mounting App does NOT hit the network and we
// can assert the error-retry calls loadSession. resolveState maps:
//
//   status null              -> loading  -> LoadingCard
//   401 & !hasLoaded         -> signin   -> Login (CTA -> /platform/console/session/login?next=%2Fconsole%2F)
//   0 / 5xx                  -> error    -> ErrorCard (retry calls loadSession; disabled when status===null)
//   200 & me                 -> authed   -> AppShell (brand + email + Log out button -> POST /platform/console/session/logout)
//   200 & me === null        -> authed   -> ErrorCard (C2 fall-through)
//
// Each test resets BOTH stores to a known state in beforeEach so they stay
// deterministic and isolated.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactElement } from 'react';
import { App } from './App';
import { useSessionStore, initialSessionState } from './stores/session';
import { useConfigStore, initialConfigState, DEFAULT_CONFIG } from './stores/config';
import type { SessionMe } from './lib/api-types';
import { setUnauthorizedHandler, notifyUnauthorized } from './lib/on-unauthorized';

// Reliability stands in for any page that throws while rendering.
vi.mock('@ee/routes/Reliability', () => ({
  Reliability: () => { throw new Error('boom'); },
}));

// The authed dashboard now mounts KeysTable + the dashboard's own useKeys()
// query, so App must render inside a QueryClientProvider. A fresh, retry-free
// client per render keeps the keys query from firing real retries in jsdom (it
// simply lands in its pending/error branch — these are shell-level smoke tests,
// they assert on the topbar/greeting, not on keys data).
function renderApp(): ReturnType<typeof render> {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const ui: ReactElement = (
    <QueryClientProvider client={queryClient}>
      <App />
    </QueryClientProvider>
  );
  return render(ui);
}

const ME: SessionMe = {
  email: 'alice@example.com',
  name: 'Alice Example',
  is_admin: false,
  enterprise: true,
  suspend_propagation_seconds: 60,
  keys_used: null,
  max_keys: null,
  endpoint: 'https://litellm.example.com',
  chat_url: '',
  apps: [],
  provider_name: 'ai-platform',
  default_model: '',
};

// Spies stand in for the store boot actions so mounting App never fetches.
let loadSessionSpy: ReturnType<typeof vi.fn<() => Promise<void>>>;
let markExpiredSpy: ReturnType<typeof vi.fn<() => void>>;

beforeEach(() => {
  loadSessionSpy = vi.fn<() => Promise<void>>();
  markExpiredSpy = vi.fn<() => void>();
  // Replace whole state, re-supplying the (spied) actions.
  useSessionStore.setState(
    { ...initialSessionState, loadSession: loadSessionSpy, markExpired: markExpiredSpy },
    true,
  );
  useConfigStore.setState({ ...initialConfigState }, true);
});

afterEach(() => {
  cleanup();
  setUnauthorizedHandler(null);
  // Reset the hash so hash-router tests stay isolated (a leftover #/garbage or
  // #/stats would leak into the next render).
  window.location.hash = '';
});

describe('App driver — boot', () => {
  it('calls loadSession once on mount', () => {
    renderApp();
    expect(loadSessionSpy).toHaveBeenCalledTimes(1);
  });
});

describe('App driver — loading', () => {
  it('status null -> LoadingCard with locked copy', () => {
    renderApp(); // initial status is null
    expect(screen.getByText('INITIALIZING')).toBeInTheDocument();
    expect(screen.getByText('Connecting to ACH...')).toBeInTheDocument();
  });
});

describe('App driver — signin', () => {
  it('cold-load 401 -> Login with CTA pointing at /platform/console/session/login?next=%2Fconsole%2F', () => {
    useSessionStore.setState({ status: 401, hasLoaded: false, me: null });
    renderApp();
    const cta = screen.getByRole('link', { name: 'Continue with SSO' });
    expect(cta).toHaveAttribute('href', '/platform/console/session/login?next=%2Fconsole%2F');
  });
});

describe('App driver — error', () => {
  it('network failure (status 0) -> ErrorCard, retry calls loadSession', () => {
    useSessionStore.setState({ status: 0, hasLoaded: false, me: null });
    renderApp();
    expect(screen.getByText('Service Unavailable')).toBeInTheDocument();

    const retry = screen.getByRole('button', { name: 'retry' });
    // status is 0 (not null) -> not retrying -> button enabled.
    expect(retry).not.toBeDisabled();

    loadSessionSpy.mockClear(); // ignore the boot-effect call
    fireEvent.click(retry);
    expect(loadSessionSpy).toHaveBeenCalledTimes(1);
  });

  it('5xx -> ErrorCard, retry enabled (status !== null)', () => {
    useSessionStore.setState({ status: 503, hasLoaded: false, me: null });
    renderApp();
    const retry = screen.getByRole('button', { name: 'retry' });
    expect(retry).not.toBeDisabled(); // status 503 !== null
  });
});

describe('App driver — authed', () => {
  it('200 + me -> AppShell shows brand, name and the user-menu Log out button', async () => {
    useSessionStore.setState({ status: 200, hasLoaded: true, me: ME });
    renderApp();
    // DEFAULT_CONFIG brand "ACH" with no accent segment -> one span.
    expect(screen.getByText('ACH')).toBeInTheDocument();
    // The user-menu label renders the name.
    expect(screen.getAllByText(ME.name).length).toBeGreaterThan(0);
    // Logout now lives inside the user menu — open it (Radix opens on Enter),
    // then assert the only item is a Log out BUTTON (logout is a POST — D-28
    // CSRF: a same-origin fetch, never a GET link).
    fireEvent.keyDown(screen.getByRole('button', { name: 'User menu' }), {
      key: 'Enter',
    });
    const logout = await screen.findByRole('menuitem', { name: 'Log out' });
    expect(logout.tagName).toBe('BUTTON');
    expect(logout).not.toHaveAttribute('href');
    // The Overview is the index route now (Keys moved to #/keys).
    expect(screen.getByRole('link', { name: 'Overview' })).toHaveAttribute('aria-current', 'page');
  });

  it('C2: 200 but me === null -> ErrorCard (never renders the shell)', () => {
    useSessionStore.setState({ status: 200, hasLoaded: true, me: null });
    renderApp();
    expect(screen.getByText('Service Unavailable')).toBeInTheDocument();
    // The shell must NOT have mounted (no user menu).
    expect(screen.queryByRole('button', { name: 'User menu' })).toBeNull();
  });

  it('unknown hash (#/garbage) redirects to the index Overview', async () => {
    // Regression for the `*` route: an unknown hash must Navigate to "/" so the
    // index route renders, not an empty <Outlet/> with a blank main region.
    window.location.hash = '#/garbage';
    useSessionStore.setState({ status: 200, hasLoaded: true, me: ME });
    renderApp();
    // The Navigate redirect is a client-side navigation; wait for the index
    // Overview to be the active route.
    await waitFor(() =>
      expect(screen.getByRole('link', { name: 'Overview' })).toHaveAttribute('aria-current', 'page'),
    );
  });
});

describe('App driver — retired #/stats', () => {
  it('redirects old #/stats bookmarks to Cost', async () => {
    window.location.hash = '#/stats';
    useSessionStore.setState({ status: 200, hasLoaded: true, me: ME });
    renderApp();
    await waitFor(() => expect(window.location.hash).toBe('#/analytics/cost'));
  });
});

describe('App driver — page error', () => {
  it('a page that throws renders inside the shell, not instead of it', async () => {
    window.location.hash = '#/analytics/reliability';
    useSessionStore.setState({ status: 200, hasLoaded: true, me: ME });
    const spy = vi.spyOn(console, 'error').mockImplementation(() => {});
    renderApp();
    expect(await screen.findByText('This page could not be displayed.', { exact: false })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Overview' })).toBeInTheDocument();
    spy.mockRestore();
  });
});

describe('App driver — active nav (aria-current)', () => {
  it('Keys NavLink has aria-current="page" at /keys, not at /', () => {
    // At the index route (Overview) the Keys link is NOT current.
    useSessionStore.setState({ status: 200, hasLoaded: true, me: ME });
    const { unmount } = renderApp();
    expect(screen.getByRole('link', { name: 'Keys' })).not.toHaveAttribute(
      'aria-current',
    );
    expect(screen.getByRole('link', { name: 'Overview' })).toHaveAttribute('aria-current', 'page');
    unmount();
    cleanup();

    // At #/keys react-router v7 sets aria-current="page" on the active NavLink.
    window.location.hash = '#/keys';
    useSessionStore.setState({ status: 200, hasLoaded: true, me: ME });
    renderApp();
    expect(screen.getByRole('link', { name: 'Keys' })).toHaveAttribute(
      'aria-current',
      'page',
    );
  });
});

describe('App driver — brand lockup (empty accent_segment)', () => {
  it('empty accent_segment renders the whole brand with no accent span', () => {
    useSessionStore.setState({ status: 200, hasLoaded: true, me: ME });
    useConfigStore.setState({
      config: { ...DEFAULT_CONFIG, brand: 'ACKStorm', accent_segment: '' },
    });
    renderApp();
    // Whole brand renders as one string; no "-auth" accent span.
    expect(screen.getByText('ACKStorm')).toBeInTheDocument();
    expect(screen.queryByText('-auth')).toBeNull();
  });
});

describe('App driver — mid-session 401 wiring', () => {
  it('registers a handler so notifyUnauthorized() calls markExpired', () => {
    // Authed shell so App mounts normally and the boot effect runs.
    useSessionStore.setState({ status: 200, hasLoaded: true, me: ME });
    renderApp();

    notifyUnauthorized();

    expect(markExpiredSpy).toHaveBeenCalledTimes(1);
  });
});

describe('App driver — ach-cli guide', () => {
  it('#/howto/ach-cli renders the guide and marks only its link current', async () => {
    window.location.hash = '#/howto/ach-cli';
    useSessionStore.setState({ status: 200, hasLoaded: true, me: ME });
    renderApp();
    expect(await screen.findByRole('heading', { level: 1, name: 'ach-cli' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'ach-cli' })).toHaveAttribute('aria-current', 'page');
    expect(screen.getByRole('link', { name: 'How-to' })).not.toHaveAttribute('aria-current');
  });
});
