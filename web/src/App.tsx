import { useEffect, useState } from 'react';
import { Activity, Lock, Moon, Sun } from 'lucide-react';
import { api } from './api/client';
import { ConsolePage } from './pages/ConsolePage';

const THEME_KEY = 'gatepulse-theme';

function loadInitialTheme(): 'light' | 'dark' {
  try {
    const saved = window.localStorage.getItem(THEME_KEY);
    if (saved === 'dark' || saved === 'light') return saved;
  } catch {
    // ignore storage errors
  }
  return 'light';
}

export function App() {
  const [theme, setTheme] = useState<'light' | 'dark'>(loadInitialTheme);

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
    try {
      window.localStorage.setItem(THEME_KEY, theme);
    } catch {
      // ignore storage errors
    }
  }, [theme]);

  const toggleTheme = () => setTheme((cur) => (cur === 'light' ? 'dark' : 'light'));

  return <AuthGate theme={theme} onToggleTheme={toggleTheme} />;
}

function AuthGate({
  theme,
  onToggleTheme,
}: {
  theme: 'light' | 'dark';
  onToggleTheme: () => void;
}) {
  const [checking, setChecking] = useState(true);
  const [authenticated, setAuthenticated] = useState(false);
  const [actor, setActor] = useState('');
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    let active = true;
    api
      .me()
      .then((me) => {
        if (!active) return;
        setAuthenticated(me.authenticated);
        setActor(me.actor);
      })
      .catch(() => {
        if (!active) return;
        setAuthenticated(false);
      })
      .finally(() => {
        if (active) setChecking(false);
      });
    return () => {
      active = false;
    };
  }, []);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setSubmitting(true);
    try {
      const res = await api.login(username, password);
      setAuthenticated(true);
      setActor(res.actor);
    } catch (err) {
      setError(err instanceof Error ? err.message : '登录失败，请检查账号或密码');
    } finally {
      setSubmitting(false);
    }
  };

  const logout = async () => {
    try {
      await api.logout();
    } catch {
      // ignore network error on logout
    }
    setAuthenticated(false);
    setActor('');
    setPassword('');
  };

  if (checking) {
    return (
      <div className="login-shell">
        <div className="login-checking">正在验证登录会话…</div>
      </div>
    );
  }

  if (!authenticated) {
    return (
      <div className="login-shell">
        <button
          type="button"
          className="btn btn-sm login-theme-btn"
          onClick={onToggleTheme}
          title="切换浅色 / 深色主题"
        >
          {theme === 'dark' ? <Sun size={13} /> : <Moon size={13} />}
          <span>{theme === 'dark' ? '暖瓷浅色' : '炭墨深色'}</span>
        </button>

        <form className="login-card" onSubmit={(e) => void submit(e)}>
          <div className="login-brand">
            <span className="brand-mark brand-mark-lg" aria-hidden="true">
              <Activity size={20} strokeWidth={2.2} />
            </span>
            <div>
              <h1 className="login-title">GatePulse</h1>
              <p className="login-sub">AI 网关实时体验与经营体征雷达</p>
            </div>
          </div>

          {error && <div className="alert-error">{error}</div>}

          <label className="login-field">
            <span>管理员账号</span>
            <input
              className="login-input"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              autoComplete="username"
              required
            />
          </label>

          <label className="login-field">
            <span>密码</span>
            <input
              className="login-input"
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoComplete="current-password"
              required
            />
          </label>

          <button className="btn btn-primary login-submit" type="submit" disabled={submitting}>
            <Lock size={14} /> {submitting ? '正在登录…' : '登录控制台'}
          </button>
        </form>
      </div>
    );
  }

  return (
    <ConsolePage
      actor={actor}
      theme={theme}
      onToggleTheme={onToggleTheme}
      onLogout={() => void logout()}
    />
  );
}
