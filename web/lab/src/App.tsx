import { NavLink, Navigate, Route, Routes } from "react-router";
import { ScenariosPage } from "./pages/Scenarios";
import { ScenarioEditor } from "./pages/ScenarioEditor";
import { SetupsPage } from "./pages/Setups";
import { SetupEditor } from "./pages/SetupEditor";
import { RunsPage } from "./pages/Runs";
import { RunPage } from "./pages/Run";
import { ComparePage } from "./pages/Compare";

export function App() {
  return (
    <div className="shell">
      <header className="topbar">
        <NavLink to="/" className="brand">
          <span className="brand-mark" aria-hidden="true">W</span> Writ lab
        </NavLink>
        <nav aria-label="Main">
          <NavLink to="/scenarios">Scenarios</NavLink>
          <NavLink to="/setups">Setups</NavLink>
          <NavLink to="/compare">Compare</NavLink>
          <NavLink to="/runs">Runs</NavLink>
        </nav>
        <a className="api-link" href="/api/v1/openapi.yaml">API</a>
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
          <Route path="/compare" element={<ComparePage />} />
          <Route path="/runs" element={<RunsPage />} />
          <Route path="/runs/:id" element={<RunPage />} />
          <Route path="*" element={<p className="empty">Nothing here. <NavLink to="/scenarios">Back to scenarios</NavLink></p>} />
        </Routes>
      </main>
    </div>
  );
}
