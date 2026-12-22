import React, { useEffect, useState } from 'react';
import { AppHeader } from './components/AppHeader';
import { LicenseFooter } from './components/LicenseFooter';
import { Dashboard } from './pages/Dashboard';
import { Login } from './pages/Login';
import { ChangePassword } from './pages/ChangePassword';
import { Backup } from './pages/Backup';
import { Suite } from './pages/Suite';
import { Settings } from './pages/Settings';
import { Organization } from './pages/Organization';
import { Members } from './pages/Members';
import { Access } from './pages/Access';
import { Environment } from './pages/Environment';
import { EndpointPage } from './pages/EndpointPage';
import { ContainerPage, ContainerRunPage } from './pages/ContainerPage';
import { WorkloadPage, WorkloadRunPage } from './pages/WorkloadPage';
import { AuditList } from './components/AuditList';
import { Link } from './components/Link';
import './styles/theme.css';
import './ky-ui/tokens.css';
import './ky-ui/shell.css';
import './ky-ui/navigation.css';
import './ky-ui/appearance.css';
import './ky-ui/appearance-themes.css';
import { secureFetch } from './api';
import { movedPath, replace, useRoute, type Route } from './router';

export const App: React.FC = () => {
  const [user, setUser] = useState<any>(null);
  const [notice, setNotice] = useState('');
  const [loading, setLoading] = useState<boolean>(true);
  const [settings, setSettings] = useState<any>(null);
  const route = useRoute();

  // A failed session lookup (503, or no answer) is not a sign-out: the sign-in form is only
  // for a real "authenticated: false", and nothing stored in the browser is cleared.
  const [unavailable, setUnavailable] = useState(false);
  // The busy retry button is aria-disabled, not disabled, so keyboard focus stays on it.
  const [retrying, setRetrying] = useState(false);
  const checkAuth = async (retry = false) => {
    if (retry) setRetrying(true);
    let down = false;
    try {
      const [authResp, setResp] = await Promise.all([fetch('/api/auth/me'), fetch('/api/settings').catch(() => null)]);
      if (setResp?.ok) setSettings(await setResp.json());
      // The server answers 503 when it cannot reach its database; a proxy may answer 502/504
      // or 429. Anything else (a 401 or 404 from a proxy) is not an outage: sign in.
      if (authResp.status >= 500 || authResp.status === 429) {
        down = true;
        return;
      }
      const a = authResp.ok ? await authResp.json() : { authenticated: false };
      if (a.authenticated) setUser(a.user);
    } catch (err) {
      console.error('Initialization error:', err);
      down = true;
    } finally {
      setUnavailable(down);
      setRetrying(false);
      setLoading(false);
    }
  };

  useEffect(() => {
    void checkAuth();
  }, []);

  // /api/settings returns more fields once authenticated, so re-read it after login.
  const loadSettings = async () => {
    const resp = await fetch('/api/settings');
    if (resp.ok) {
      const s = await resp.json();
      setSettings(s);
    }
  };

  // Routes that moved into Settings are rewritten in place once signed in, so old links,
  // bookmarks and the SSO link's redirect land on their tab and Back skips them.
  const role = user && !user.must_change_password ? user.role : null;
  const moved = role === null ? null : movedPath(window.location.pathname, window.location.search, role);
  useEffect(() => {
    if (moved) replace(moved);
  }, [moved]);

  // Only a server answer ends the session: on a 503 or no answer the cookie is still set, so
  // say so instead of showing the sign-in page. A 403 means this browser lost its CSRF cookie:
  // /api/auth/me issues it again, so ask once and retry; if /me says signed out, it is done.
  const handleLogout = async () => {
    const logout = () => secureFetch('/api/auth/logout', { method: 'POST' }).catch(() => null);
    const me = () => fetch('/api/auth/me').then((r) => (r.ok ? r.json() : null)).catch(() => null);
    let response = await logout();
    let signedOut = response?.ok === true;
    if (response?.status === 403) {
      const state = await me();
      if (state?.authenticated === true) response = await logout();
      signedOut = state?.authenticated === false || response?.ok === true;
    }
    // A 401 may come from something in front of the app: signed out only if /me says so.
    if (response?.status === 401) signedOut = (await me())?.authenticated === false;
    if (!signedOut) {
      setNotice("You're not signed out yet. Try again.");
      return;
    }
    setNotice('');
    setUser(null);
  };

  if (loading) {
    return (
      <div style={{ minHeight: '100vh', display: 'flex', alignItems: 'center', justifyContent: 'center', background: 'var(--bg)', color: 'var(--ink)' }}>
        Loading {settings?.app_name || 'KyYard'}...
      </div>
    );
  }

  if (unavailable) {
    const name = settings?.app_name || 'KyYard';
    return (
      <main className="ky-auth">
        <div className="ky-auth-body">
          <div className="ky-auth-brand">
            <img className="ky-mark" src="/app-icon.png" width={56} height={56} alt="" />
            <h1>{name}</h1>
          </div>
          <div className="ky-auth-card" role="alert">
            <p>{name} is temporarily unavailable. You have not been signed out; try again in a moment.</p>
            <button type="button" className="ky-auth-submit" aria-disabled={retrying}
              onClick={() => { if (!retrying) void checkAuth(true); }}>
              {retrying ? 'Trying…' : 'Try again'}
            </button>
          </div>
        </div>
      </main>
    );
  }

  // The requested path is kept while signed out, so a deep link opens after sign-in.
  if (!user) {
    return (
      <>
      {notice && <p role="status" style={{ padding: 16 }}>{notice}</p>}
      <Login
        appName={settings?.app_name || 'KyYard'}
        providers={settings?.sso_providers ?? []}
        appURL={typeof settings?.app_url === 'string' ? settings.app_url : ''}
        onSuccess={(u) => {
          setNotice('');
          setUser(u);
          void loadSettings();
        }}
      />
      </>
    );
  }

  if (user.must_change_password) {
    return <>{notice && <p role="alert" className="form-error" style={{ padding: 16 }}>{notice}</p>}<ChangePassword onLogout={handleLogout} onComplete={() => {
      setUser(null);
      setNotice('Password changed. Sign in with your new password.');
    }} /></>;
  }

  const org = 'org' in route ? route.org : undefined;
  return (
    <div className="ky-app">
      <a className="ky-skip" href="#main-content">Skip to content</a>
      <AppHeader appName={settings?.app_name || 'KyYard'} version={typeof settings?.version === 'string' ? settings.version : undefined} route={route} user={user} onLogout={handleLogout} />
      {/* Keying on the organization discards every tenant screen's state when the context changes. */}
      <main id="main-content" className="ky-content" tabIndex={-1} key={org ?? ''}>
        {notice && <p role="alert" className="form-error" style={{ padding: 16 }}>{notice}</p>}
        {/* Nothing (not "Page not found") for the moment a moved route is rewritten. */}
        {!moved && <Screen route={route} settings={settings} user={user} />}
        <LicenseFooter appName={settings?.app_name || 'KyYard'} version={typeof settings?.version === 'string' ? settings.version : undefined} className="ky-content-foot" />
      </main>
    </div>
  );
};

const Screen: React.FC<{ route: Route; settings: any; user: any }> = ({ route, settings, user }) => {
  switch (route.name) {
    case 'dashboard': return <Dashboard platformAdmin={user?.role === 'admin'} />;
    case 'endpoints': return <Dashboard mode="endpoints" platformAdmin={user?.role === 'admin'} />;
    case 'backup': return <Backup />;
    case 'suite': return <Suite totp={user?.totp_enabled === true} />;
    case 'settings': return <Settings section={route.section} settings={settings} role={user?.role} />;
    case 'organization': return <Organization org={route.org} />;
    case 'members': return <Members org={route.org} />;
    case 'access': return <Access org={route.org} />;
    case 'environment': return <Environment key={`${route.org}/${route.env}`} org={route.org} env={route.env} />;
    case 'endpoint': return <EndpointPage key={`${route.org}/${route.endpoint}`} org={route.org} endpoint={route.endpoint} />;
    case 'container-new': return <ContainerRunPage key={`${route.org}/${route.endpoint}/new`} org={route.org} endpoint={route.endpoint} />;
    case 'container': return <ContainerPage key={`${route.org}/${route.endpoint}/${route.container}`} org={route.org} endpoint={route.endpoint} container={route.container} />;
    case 'workload-new': return <WorkloadRunPage key={`${route.org}/${route.endpoint}/workloads/new`} org={route.org} endpoint={route.endpoint} />;
    case 'workload': return <WorkloadPage key={`${route.org}/${route.endpoint}/${route.namespace}/${route.kind}/${route.workload}`} org={route.org} endpoint={route.endpoint} namespace={route.namespace} kind={route.kind} workload={route.workload} />;
    case 'audit': return (
      <div className="ky-page">
        <h1 style={{ fontSize: 24 }}>Audit history</h1>
        <nav aria-label="Administration" className="ky-subnav"><Link to={`/organizations/${encodeURIComponent(route.org)}`}>Environments</Link></nav>
        <AuditList url={`/api/organizations/${encodeURIComponent(route.org)}/audit`} />
      </div>
    );
    default: return (
      <div className="ky-page" role="alert">
        <h1 style={{ fontSize: 24 }}>Page not found</h1>
        <p><Link to="/">Return to the overview</Link></p>
      </div>
    );
  }
};
