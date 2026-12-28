/**
 * Asks once nothing has changed for a while, then hands over the answer, or
 * null if there is none. Returns an effect's cleanup: after it, a question not
 * yet asked never is, and an answer still on its way is dropped, so it can't
 * replace the answer to a newer question.
 */
export function askLater<T>(ms: number, ask: () => Promise<T>, onAnswer: (answer: T | null) => void): () => void {
  let current = true;
  const answer = (a: T | null) => {
    if (current) onAnswer(a);
  };
  const t = setTimeout(() => {
    ask().then(answer, () => answer(null));
  }, ms);
  return () => {
    current = false;
    clearTimeout(t);
  };
}
