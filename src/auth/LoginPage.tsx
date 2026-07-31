import { useState, type FormEvent } from 'react';
import { Navigate, useLocation } from 'react-router-dom';
import { useAuth } from './AuthContext';

export function LoginPage() {
  const { isAuthenticated, login } = useAuth();
  const location = useLocation();
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  if (isAuthenticated) {
    const from = (location.state as { from?: string } | null)?.from ?? '/';
    return <Navigate to={from} replace />;
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setSubmitting(true);
    setError(null);
    try {
      await login(email, password);
    } catch {
      setError('Wrong email or password.');
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div className="flex min-h-dvh justify-center bg-canvas sm:py-10">
      <div className="flex w-full max-w-md flex-col gap-6 bg-paper px-6 py-16 sm:border-[3px] sm:border-ink sm:shadow-hard">
        <h1 className="text-center text-2xl font-extrabold uppercase tracking-tight text-ink">
          Vandag
        </h1>

        <form onSubmit={handleSubmit} className="flex flex-col gap-4">
          <label className="flex flex-col gap-1">
            <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
              Email
            </span>
            <input
              type="email"
              required
              autoComplete="email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              className="border-2 border-ink bg-paper px-3 py-2 text-[15px] font-bold text-ink outline-none"
            />
          </label>

          <label className="flex flex-col gap-1">
            <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
              Password
            </span>
            <input
              type="password"
              required
              autoComplete="current-password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="border-2 border-ink bg-paper px-3 py-2 text-[15px] font-bold text-ink outline-none"
            />
          </label>

          {error && <p className="text-[13px] font-bold text-danger">{error}</p>}

          <button
            type="submit"
            disabled={submitting}
            className="mt-2 border-2 border-ink bg-ink py-3 text-[15px] font-extrabold uppercase tracking-wide text-accent disabled:opacity-50"
          >
            {submitting ? 'Signing in…' : 'Sign in'}
          </button>
        </form>
      </div>
    </div>
  );
}
