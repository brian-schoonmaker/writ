import { useEffect, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { api, type Scenario, type Setup, type Validation } from "../api/client";

/**
 * An editor's draft as YAML, beside its form. The text is what's saved, so
 * comments stay; each version that's valid also becomes the form's draft.
 */
export function useYamlDraft<T extends Setup | Scenario>({
  kind,
  draft,
  saved,
  dirty,
  initial,
  onEdit,
  onParsed,
}: {
  kind: T["kind"];
  /** The form's draft, as it would be saved. */
  draft: T | null;
  /** The file's text, if there is one. */
  saved: string | undefined;
  dirty: boolean;
  /** Text to start from, in place of the form. */
  initial?: string | undefined;
  onEdit: () => void;
  onParsed: (item: T) => void;
}) {
  const [text, setText] = useState<string | null>(initial ?? null); // null: the form is showing
  const [opened, setOpened] = useState<string | null>(null);
  const [answer, setAnswer] = useState<{ text: string; result: Validation } | null>(null);

  const open = useMutation({
    mutationFn: async () => (!dirty && saved !== undefined ? saved : (await api.previewYaml(draft!)).yaml),
    onSuccess: (t) => {
      setText(t);
      setOpened(t);
    },
  });

  // Without unsaved changes, the text follows the file.
  useEffect(() => {
    if (dirty || saved === undefined) return;
    setText((t) => (t === null ? t : saved));
    setOpened(saved);
  }, [saved, dirty]);

  // The answer comes later: by then the page may know more (its setups).
  const parsed = useRef(onParsed);
  parsed.current = onParsed;
  useEffect(() => {
    if (text === null) return;
    let current = true;
    const t = setTimeout(async () => {
      let result: Validation;
      try {
        result = await api.validateYaml(text);
      } catch (e) {
        result = { ok: false, problems: [`Couldn't check this: ${e instanceof Error ? e.message : String(e)}`] };
      }
      if (!current) return;
      if (result.ok && result.kind !== kind) result = { ok: false, problems: [`kind is ${result.kind}; this page edits a ${kind}`] };
      setAnswer({ text, result });
      if (result.ok && result.parsed) parsed.current(result.parsed as T);
    }, 400);
    return () => {
      current = false;
      clearTimeout(t);
    };
  }, [text]);

  const checked = text === null || answer?.text === text;
  const result = text !== null ? answer?.result : undefined;
  return {
    text,
    /** Whether the draft is up to date with the text, so it can be saved. */
    checked,
    problems: (result && !result.ok && result.problems) || [],
    warnings: result?.warnings ?? [],
    edit: (t: string) => {
      setText(t);
      onEdit();
    },
    open: () => open.mutate(),
    opening: open.isPending,
    openError: open.error,
    /** Text the form can't show stays here until it's fixed. */
    canClose: text === opened || (checked && result?.ok === true),
    close: () => setText(null),
  };
}
