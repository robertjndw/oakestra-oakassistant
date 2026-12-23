// No JSX and no imports, so the pure modules (workflows, designer) can use these too.

export const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);

/** For a sentence that starts with a name, such as a code host's fallback "the code host". */
export const upperFirst = (text: string): string => text.charAt(0).toUpperCase() + text.slice(1);

/** Whether JSON data holds a whole number JavaScript rounds, so that sending it back could change it. */
export const hasInexactNumber = (v: unknown): boolean =>
  typeof v === 'number' ? Number.isInteger(v) && !Number.isSafeInteger(v) : typeof v === 'object' && v !== null && Object.values(v).some(hasInexactNumber);
