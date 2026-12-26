import { useState } from "react";
import { useMutation } from "@tanstack/react-query";

/** Asks for a new name in place, then renames. */
export function RenameButton({ name, disabled, onRename }: { name: string; disabled: boolean; onRename: (to: string) => Promise<void> }) {
  const [to, setTo] = useState<string | null>(null);
  const rename = useMutation({ mutationFn: onRename });
  if (to === null) {
    return (
      <button onClick={() => setTo(name)} disabled={disabled} title={disabled ? "Save your changes first" : undefined}>
        Rename…
      </button>
    );
  }
  const problems = rename.error && "problems" in rename.error ? (rename.error.problems as string[]) : [];
  const close = () => {
    setTo(null);
    rename.reset();
  };
  return (
    <form
      className="row rename"
      onSubmit={(e) => {
        e.preventDefault();
        rename.mutate(to.trim());
      }}
      onKeyDown={(e) => e.key === "Escape" && close()}
    >
      <input aria-label="New name" autoFocus value={to} onChange={(e) => setTo(e.target.value)} />
      <button type="submit" disabled={rename.isPending || to.trim() === "" || to.trim() === name}>
        Rename
      </button>
      <button type="button" onClick={close}>
        Cancel
      </button>
      {rename.error && (
        <span className="bad-hint" role="alert">
          {problems.join("; ") || rename.error.message}
        </span>
      )}
    </form>
  );
}
