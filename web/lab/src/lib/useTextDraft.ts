import { useEffect, useEffectEvent, useRef, useState } from "react";

/**
 * Text being typed for a parsed value (a list of words, a JSON object).
 * Typing keeps exactly what was typed, and sends each version that parses;
 * the text follows the value only when something else changes it (reset,
 * another tool picked).
 */
export function useTextDraft<T>(value: T, format: (v: T) => string, parse: (text: string) => T, onChange: (v: T) => void) {
  const json = JSON.stringify(value);
  const known = useRef(json); // the value the text stands for
  const [text, setText] = useState(() => format(value));
  const [error, setError] = useState("");

  const follow = useEffectEvent(() => {
    setText(format(value));
    setError("");
  });
  useEffect(() => {
    if (json === known.current) return;
    known.current = json;
    follow();
  }, [json]);

  const edit = (next: string) => {
    setText(next);
    let v: T;
    try {
      v = parse(next);
    } catch (e) {
      setError(e instanceof Error ? e.message : "not valid");
      return;
    }
    setError("");
    known.current = JSON.stringify(v);
    onChange(v);
  };
  return { text, error, edit };
}

/** Splits on spaces and commas. */
export const parseWords = (text: string): string[] => text.split(/[\s,]+/).filter(Boolean);
export const formatWords = (words: string[]): string => words.join(" ");

/** Parses a JSON object; empty text is an empty object. */
export function parseJsonObject(text: string): Record<string, unknown> {
  const v: unknown = JSON.parse(text.trim() || "{}");
  if (typeof v !== "object" || v === null || Array.isArray(v)) throw new Error("must be a JSON object");
  return v as Record<string, unknown>;
}
export const formatJson = (v: unknown): string => JSON.stringify(v, null, 2);
