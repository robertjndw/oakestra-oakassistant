// No JSX and no imports, so the pure modules (workflows, designer) can use these too.

export const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);

/** For a sentence that starts with a name, such as a code host's fallback "the code host". */
export const upperFirst = (text: string): string => text.charAt(0).toUpperCase() + text.slice(1);
