import { Link } from "react-router";
import type { Invalid } from "../api/client";

/** Files that don't load, each with a way to fix it. */
export function InvalidFiles({ files }: { files: Invalid[] }) {
  return files.map((f) => (
    <div className="problems list-item" key={f.file}>
      <div>
        <strong>{f.file}</strong> doesn't load: {f.error}
      </div>
      <Link className="button" to={`/file?path=${encodeURIComponent(f.file ?? "")}`} aria-label={`Open ${f.file}`}>
        Open
      </Link>
    </div>
  ));
}
