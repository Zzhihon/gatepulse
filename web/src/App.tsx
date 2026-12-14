import { useEffect, useState } from 'react';
import { Activity, Lock } from 'lucide-react';
import { api } from './api/client';
import { ConsolePage } from './pages/ConsolePage';
import { PublicStatusPage } from './pages/PublicStatusPage';

export function App() {
  const isPublicRoute = window.location.pathname.startsWith('/status');
  if (isPublicRoute) {
    return <PublicStatusPage />;
  }
  return <AuthGate />;
}

function AuthGate() {
  const [checking, setChecking] = useState(true);
  const [authenticated, setAuthenticated] = useState(false);
  const [actor, setActor] = useState('');
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');

  const checkSession = async () => {
    try {
      const me = await api.me();
      setAuthenticated(me.authenticated);
      setActor(me.actor);
    } catch {
      setAuthenticated(false);
    } finally {
      setChecking(false);
    }
  };

  useEffect(() => {
    void checkSession();
  }, []);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    try {
      const res = await api.login(username, password);
      setAuthenticated(true);
      setActor(res.actor);
    } catch (err) {
      setError(err instanceof Error ? err.message : '登录失败');
    }
  };

  const logout = async () => {
    await api.logout();
    setAuthenticated(false);
    setActor('');
    setPassword('');
  };

  if (checking) {
    return <div className="login-shell"><div className="muted">正在检查会话...</div></div>;
  }

  if (!authenticated) {
    return (
      <div className="login-shell">
        <form className="login-card" onSubmit={(e) => void submit(e)}>
          <div className="brand-row" style={{ marginBottom: 16 }}>
            <Activity size={24} color="#38bdf8" />
            <div>
              <h1 style={{ fontSize: 20 }}>GatePulse</h1>
              <p className="muted small">AI 网关实时体验与订阅额度雷达</p>
            </div>
          </div>
          {error && <div className="alert-error">{error}</div>}
          <label>
            <span>管理员账号</span>
            <input value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" required />
          </label>
          <label>
            <span>密码</span>
            <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" required />
          </label>
          <button className="btn-primary" type="submit">
            <Lock size={14} /> 登录控制台
          </button>
          <div className="login-foot muted small">
            <a href="/status">查看免登录公开状态页 (/status)</a>
          </div>
        </form>
      </div>
    );
  }

  return <ConsolePage actor={actor} onLogout={() => void logout()} />;
}
