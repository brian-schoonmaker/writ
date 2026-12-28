import { NavLink, Navigate, Route, Routes } from "react-router";
import { useMutation } from "@tanstack/react-query";
import { api } from "./api/client";
import { useMe } from "./me";
import { ScenariosPage } from "./pages/Scenarios";
import { ScenarioEditor } from "./pages/ScenarioEditor";
import { SetupsPage } from "./pages/Setups";
import { SetupEditor } from "./pages/SetupEditor";
import { RunsPage } from "./pages/Runs";
import { RunPage } from "./pages/Run";
import { ComparePage } from "./pages/Compare";
import { TourPage } from "./pages/Tour";
import { FixFilePage } from "./pages/FixFile";
import { TryItPage } from "./pages/TryIt";

function Account() {
  const me = useMe();
  const signOut = useMutation({ mutationFn: api.signOut, onSuccess: () => window.location.assign("/") });
  if (me.mode === "local") {
    return (
      <span className="badge" title="Loopback only, no sign-in: everyone on this machine may do everything">
        local
      </span>
    );
  }
  if (!me.user) {
    return (
      <a className="button small" href={me.login ?? "/auth/login"}>
        Sign in
      </a>
    );
  }
  return (
    <span className="account">
      <span data-testid="signed-in-as">{me.user.email}</span>
      {!me.can.run && <span className="badge">viewer</span>}
      <button className="small" disabled={signOut.isPending} onClick={() => signOut.mutate()}>
        Sign out
      </button>
      {signOut.error && (
        <span className="bad-hint" role="alert">
          You're still signed in: {signOut.error.message}
        </span>
      )}
    </span>
  );
}

function OtherSites() {
  return (
    <nav className="sites" aria-label="Other sites">
      {(useMe().sites ?? []).map((s) => (
        <a key={s.name} href={s.url}>
          {s.name}
        </a>
      ))}
      <a href="/api/v1/openapi.yaml">API</a>
    </nav>
  );
}

export function App() {
  return (
    <div className="shell">
      <header className="topbar">
        <NavLink to="/" className="brand">
          <span className="brand-mark" aria-hidden="true">W</span> Writ lab
        </NavLink>
        <nav className="pages" aria-label="Main">
          <NavLink to="/tour">Tour</NavLink>
          <NavLink to="/try">Try it</NavLink>
          <NavLink to="/scenarios">Scenarios</NavLink>
          <NavLink to="/setups">Setups</NavLink>
          <NavLink to="/compare">Compare</NavLink>
          <NavLink to="/runs">Runs</NavLink>
        </nav>
        <OtherSites />
        <Account />
      </header>
      <main>
        <Routes>
          <Route path="/" element={<Navigate to="/scenarios" replace />} />
          <Route path="/scenarios" element={<ScenariosPage />} />
          <Route path="/scenarios/new" element={<ScenarioEditor />} />
          <Route path="/scenarios/:name" element={<ScenarioEditor />} />
          <Route path="/setups" element={<SetupsPage />} />
          <Route path="/setups/new" element={<SetupEditor />} />
          <Route path="/setups/:name" element={<SetupEditor />} />
          <Route path="/file" element={<FixFilePage />} />
          <Route path="/compare" element={<ComparePage />} />
          <Route path="/try" element={<TryItPage />} />
          <Route path="/tour" element={<TourPage />} />
          <Route path="/tour/:n" element={<TourPage />} />
          <Route path="/runs" element={<RunsPage />} />
          <Route path="/runs/:id" element={<RunPage />} />
          <Route path="*" element={<p className="empty">Nothing here. <NavLink to="/scenarios">Back to scenarios</NavLink></p>} />
        </Routes>
      </main>
    </div>
  );
}
