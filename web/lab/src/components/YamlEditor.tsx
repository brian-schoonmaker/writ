import type { useYamlDraft } from "../lib/useYamlDraft";
import { Field } from "./ui";

type YamlDraft = ReturnType<typeof useYamlDraft>;

/** Switches an editor between its form and its file's text. */
export function ViewToggle({ yaml, formError }: { yaml: YamlDraft; formError: boolean }) {
  const inForm = yaml.text === null;
  return (
    <span className="toggle" role="group" aria-label="Edit as">
      <button aria-pressed={inForm} disabled={!inForm && !yaml.canClose} title={!inForm && !yaml.canClose ? "The form can show this once it's valid" : undefined} onClick={() => !inForm && yaml.close()}>
        Form
      </button>
      <button aria-pressed={!inForm} disabled={inForm && (formError || yaml.opening)} title={formError ? "Fix the JSON in the form first" : undefined} onClick={() => inForm && yaml.open()}>
        YAML
      </button>
    </span>
  );
}

/** A setup or scenario file's text. */
export function YamlField({ value, onChange, readOnly }: { value: string; onChange: (text: string) => void; readOnly: boolean }) {
  return (
    <section className="card">
      <Field label="YAML" hint="Saved exactly as it is here, comments included.">
        <textarea className="mono yaml-text" rows={Math.min(36, Math.max(16, value.split("\n").length + 1))} value={value} readOnly={readOnly} spellCheck={false} onChange={(e) => onChange(e.target.value)} />
      </Field>
    </section>
  );
}
