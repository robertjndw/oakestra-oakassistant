import { defaultKeymap, history, historyKeymap } from '@codemirror/commands';
import { yaml } from '@codemirror/lang-yaml';
import { bracketMatching, foldGutter, foldKeymap, HighlightStyle, indentUnit, syntaxHighlighting } from '@codemirror/language';
import { Annotation, Compartment, EditorState } from '@codemirror/state';
import {
  Decoration,
  type DecorationSet,
  drawSelection,
  EditorView,
  highlightActiveLine,
  highlightActiveLineGutter,
  keymap,
  lineNumbers,
  MatchDecorator,
  ViewPlugin,
  type ViewUpdate,
} from '@codemirror/view';
import { tags as t } from '@lezer/highlight';
import { useEffect, useRef } from 'react';

import type { YamlEditorProps } from './yaml-editor';

// Marks a transaction that mirrors the parent's value so the update listener does not echo it back as an edit.
const fromProps = Annotation.define<boolean>();

const templateMark = Decoration.mark({ class: 'cm-oas-template' });
const templates = new MatchDecorator({ regexp: /\{\{.*?\}\}/g, decoration: () => templateMark });
const templatePlugin = ViewPlugin.fromClass(
  class {
    decorations: DecorationSet;
    constructor(view: EditorView) {
      this.decorations = templates.createDeco(view);
    }
    update(update: ViewUpdate) {
      this.decorations = templates.updateDeco(update, this.decorations);
    }
  },
  { decorations: (plugin) => plugin.decorations },
);

const mix = (token: string, pct: number) => `color-mix(in oklab, ${token} ${pct}%, transparent)`;

// Only the dashboard's tokens are used, so light and dark follow the host without this file knowing the theme.
const theme = EditorView.theme({
  '&': { height: '100%', fontSize: '12px', color: 'var(--foreground)', backgroundColor: 'var(--background)' },
  '&.cm-focused': { outline: 'none' },
  '.cm-scroller': { fontFamily: 'var(--font-mono, ui-monospace, SFMono-Regular, Menlo, monospace)', lineHeight: '1.6', overflow: 'auto' },
  '.cm-content': { caretColor: 'var(--foreground)', padding: '8px 0' },
  '.cm-line': { padding: '0 12px 0 6px' },
  '.cm-cursor, .cm-dropCursor': { borderLeftColor: 'var(--foreground)' },
  '&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection': {
    backgroundColor: mix('var(--primary)', 20),
  },
  '.cm-activeLine': { backgroundColor: mix('var(--muted-foreground)', 8) },
  '.cm-gutters': { backgroundColor: 'var(--background)', color: 'var(--muted-foreground)', border: 'none', borderRight: '1px solid var(--border)' },
  '.cm-activeLineGutter': { backgroundColor: mix('var(--muted-foreground)', 8), color: 'var(--foreground)' },
  '.cm-lineNumbers .cm-gutterElement': { padding: '0 8px 0 12px', minWidth: '3ch' },
  '.cm-foldGutter .cm-gutterElement': { cursor: 'pointer', padding: '0 4px' },
  '.cm-matchingBracket, &.cm-focused .cm-matchingBracket': { backgroundColor: mix('var(--primary)', 25), outline: 'none' },
  '.cm-nonmatchingBracket': { color: 'var(--destructive)' },
  '.cm-foldPlaceholder': { backgroundColor: 'var(--muted)', color: 'var(--muted-foreground)', border: 'none', padding: '0 6px', borderRadius: '4px' },
  '.cm-oas-template *': { color: 'var(--chart-4)' },
  '.cm-oas-template': { color: 'var(--chart-4)', backgroundColor: mix('var(--chart-4)', 12), borderRadius: '3px', fontWeight: '500' },
  '.cm-panels': { backgroundColor: 'var(--card)', color: 'var(--foreground)', borderColor: 'var(--border)' },
});

const highlight = HighlightStyle.define([
  { tag: [t.propertyName, t.definition(t.propertyName)], color: 'var(--chart-1)', fontWeight: '500' },
  { tag: [t.string, t.special(t.string)], color: 'var(--chart-2)' },
  { tag: [t.number, t.bool, t.null, t.atom], color: 'var(--chart-5)' },
  { tag: [t.comment, t.lineComment], color: 'var(--muted-foreground)', fontStyle: 'italic' },
  { tag: [t.labelName, t.typeName, t.meta, t.tagName], color: 'var(--chart-4)' },
  { tag: [t.punctuation, t.separator, t.squareBracket, t.brace, t.operator], color: 'var(--muted-foreground)' },
]);

export default function YamlCodeEditor({ value, onChange, readOnly = false, label }: YamlEditorProps) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const change = useRef(onChange);
  const lock = useRef(new Compartment());
  const aria = useRef(new Compartment());

  useEffect(() => {
    change.current = onChange;
  }, [onChange]);

  useEffect(() => {
    const v = new EditorView({
      parent: host.current as HTMLElement,
      state: EditorState.create({
        doc: value,
        extensions: [
          lineNumbers(),
          highlightActiveLineGutter(),
          foldGutter(),
          history(),
          drawSelection(),
          bracketMatching(),
          highlightActiveLine(),
          // Long prompts and descriptions are one YAML line; wrapped, they read without scrolling sideways.
          EditorView.lineWrapping,
          indentUnit.of('  '),
          EditorState.tabSize.of(2),
          yaml(),
          syntaxHighlighting(highlight),
          templatePlugin,
          theme,
          // Tab is left to the browser on purpose so keyboard users are never trapped in the field.
          keymap.of([...defaultKeymap, ...historyKeymap, ...foldKeymap]),
          EditorView.contentAttributes.of({ spellcheck: 'false', autocorrect: 'off', autocapitalize: 'off', autocomplete: 'off' }),
          aria.current.of(EditorView.contentAttributes.of({ 'aria-label': label, role: 'textbox', 'aria-multiline': 'true' })),
          lock.current.of(EditorState.readOnly.of(readOnly)),
          EditorView.updateListener.of((u) => {
            if (u.docChanged && !u.transactions.some((tr) => tr.annotation(fromProps))) change.current(u.state.doc.toString());
          }),
        ],
      }),
    });
    view.current = v;
    return () => {
      v.destroy();
      view.current = null;
    };
    // Created once; later prop changes are applied by the effects below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    const v = view.current;
    if (v && v.state.doc.toString() !== value) {
      v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: value }, annotations: fromProps.of(true) });
    }
  }, [value]);

  useEffect(() => {
    view.current?.dispatch({ effects: lock.current.reconfigure(EditorState.readOnly.of(readOnly)) });
  }, [readOnly]);

  useEffect(() => {
    view.current?.dispatch({ effects: aria.current.reconfigure(EditorView.contentAttributes.of({ 'aria-label': label, role: 'textbox', 'aria-multiline': 'true' })) });
  }, [label]);

  return <div ref={host} className="oas:h-full oas:min-h-0" />;
}
