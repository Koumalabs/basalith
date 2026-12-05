import { useState } from "react";
import type { FormEvent } from "react";
import { Navigate, useNavigate, useSearchParams } from "react-router";
import { ApiError } from "../api";
import { useSession } from "../session";
import { Button, Card, Field, Input, Tag } from "../ui";

function hasForbiddenChar(s: string): boolean {
  return [...s].some((c) => c.charCodeAt(0) <= 0x1f || c.charCodeAt(0) === 0x7f || c === "\\");
}

// Only accepts an internal, same-origin path.
export function safeNext(next: string | null): string {
  if (!next || !next.startsWith("/") || hasForbiddenChar(next)) return "/";
  try {
    const u = new URL(next, window.location.origin);
    if (u.origin !== window.location.origin || u.pathname.startsWith("//")) return "/";
    return u.pathname + u.search + u.hash;
  } catch {
    return "/";
  }
}

export default function Login() {
  const { email: sessionEmail, login } = useSession();
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  // Session already open: nothing to do here.
  if (sessionEmail !== null && !busy) {
    return <Navigate to={safeNext(params.get("next"))} replace />;
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError("");
    setBusy(true);
    try {
      await login(email, password);
    } catch (err) {
      // The server message already says when to retry (minutes or seconds).
      if (err instanceof ApiError) {
        setError(err.message);
      } else {
        setError("Unexpected error.");
      }
      setBusy(false);
      return;
    }
    setBusy(false);
    navigate(safeNext(params.get("next")), { replace: true });
  }

  return (
    <main className="flex min-h-full items-center justify-center bg-bg-alt bg-[radial-gradient(var(--color-line)_1px,transparent_1px)] bg-[size:16px_16px]">
      <Card className="w-[340px] max-w-[calc(100%-32px)] p-[26px]">
        <form onSubmit={submit} className="flex flex-col gap-3.5">
          <div className="mb-1 flex items-center gap-2.5">
            <img src={`${import.meta.env.BASE_URL}logo.svg`} alt="" width={28} height={20} />
            <b className="text-[16px] font-semibold">Basalith</b>
            <Tag className="ml-auto">console</Tag>
          </div>
          <Field label="Email" htmlFor="email">
            <Input
              type="email"
              size="lg"
              autoComplete="username"
              required
              value={email}
              onChange={(e) => setEmail(e.target.value)}
            />
          </Field>
          <Field label="Password" htmlFor="password">
            <Input
              type="password"
              size="lg"
              autoComplete="current-password"
              required
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
          </Field>
          <Button variant="primary" size="lg" full type="submit" disabled={busy} className="mt-0.5">
            Sign in
          </Button>
          <div className="min-h-[18px] text-center text-[12px] text-err-text" role="alert">{error}</div>
          <p className="m-0 -mt-2 text-center text-[12px] text-t3">Console reachable only through an SSH tunnel or Tailscale</p>
        </form>
      </Card>
    </main>
  );
}
