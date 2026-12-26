import { useEffect, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMe } from "../me";
import { api, type Validation } from "../api/client";
import { YamlField } from "../components/YamlEditor";
import { DraftNotes, Loading, Problems } from "../components/ui";
import { useTitle } from "../lib/text";
import { useLeaveGuard } from "../lib/useLeaveGuard";

/** A file's text, for one that doesn't load and so has no form. */
export function FixFilePage() {
  const path = useSearchParams()[0].get("path") ?? "";
  return <Editor key={path} path={path} />;
}

function Editor({ path }: { path: string }) {
  const me = useMe();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const file = useQuery({ queryKey: ["file", path], queryFn: () => api.file(path), gcTime: 0 });
  const [edited, setEdited] = useState<string | null>(null);
  const [answer, setAnswer] = useState<{ text: string; result: Validation } | null>(null);
  const text = edited ?? file.data?.yaml;
  const letLeave = useLeaveGuard(edited !== null);
  useTitle(path);

  useEffect(() => {
    if (text === undefined) return;
    let current = true;
    const t = setTimeout(() => {
      api.validateYaml(text).then(
        (result) => current && setAnswer({ text, result }),
        () => current && setAnswer(null),
      );
    }, 400);
    return () => {
      current = false;
      clearTimeout(t);
    };
  }, [text]);

  const list = path.startsWith("setups/") ? "setups" : "scenarios";
  const save = useMutation({
    mutationFn: () => api.saveFile(path, text!),
    onSuccess: async (f) => {
      await qc.invalidateQueries();
      letLeave();
      navigate(`/${list}/${f.name}`, { replace: true });
    },
  });

  if (file.isLoading) return <Loading />;
  if (file.error) return <Problems error={file.error} />;
  const ok = answer?.text === text && answer?.result.ok === true;
  return (
    <>
      <div className="page-head">
        <div>
          <p className="muted">
            <Link to={`/${list}`}>{list === "setups" ? "Setups" : "Scenarios"}</Link> / file
          </p>
          <h1 className="mono">{path}</h1>
        </div>
        <div className="actions">
          {edited !== null && <span className="muted">Unsaved changes</span>}
          <button className="primary" onClick={() => save.mutate()} disabled={!me.can.edit || edited === null || !ok || save.isPending}>
            Save
          </button>
        </div>
      </div>
      <Problems error={save.error} />
      <DraftNotes problems={answer?.result.ok === false ? (answer.result.problems ?? []) : []} warnings={answer?.result.warnings ?? []} />
      <YamlField value={text ?? ""} onChange={setEdited} readOnly={!me.can.edit} />
    </>
  );
}
