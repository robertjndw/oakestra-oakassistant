import { act, render, screen, waitFor } from '@testing-library/react';
import { EditorView } from '@codemirror/view';
import { describe, expect, it, vi } from 'vitest';

import { YamlEditor } from './yaml-editor';

// The plain field shows first while the editor chunk loads, so wait for CodeMirror's own content element.
const field = async (container: HTMLElement) => {
  await waitFor(() => expect(container.querySelector('.cm-content')).not.toBeNull());
  return container.querySelector('.cm-content') as HTMLElement;
};
const viewOf = (el: HTMLElement) => EditorView.findFromDOM(el.closest('.cm-editor') as HTMLElement) as EditorView;

describe('YamlEditor', () => {
  it('shows the value in a labelled textbox', async () => {
    const { container } = render(<YamlEditor engine="code" label="Definition" value={'name: a\n'} onChange={() => {}} />);
    const el = await field(container);
    expect(el).toHaveTextContent('name: a');
    expect(el).toHaveAttribute('role', 'textbox');
    expect(el).toHaveAttribute('aria-label', 'Definition');
  });

  it('adopts an outside value without reporting it as an edit', async () => {
    const onChange = vi.fn();
    const { container, rerender } = render(<YamlEditor engine="code" label="Definition" value="a: 1" onChange={onChange} />);
    await field(container);
    rerender(<YamlEditor engine="code" label="Definition" value="b: 2" onChange={onChange} />);
    expect(await field(container)).toHaveTextContent('b: 2');
    expect(onChange).not.toHaveBeenCalled();
  });

  it('reports typed text in full', async () => {
    const onChange = vi.fn();
    const { container } = render(<YamlEditor engine="code" label="Definition" value="a: 1" onChange={onChange} />);
    const view = viewOf(await field(container));
    act(() => view.dispatch({ changes: { from: 4, insert: '\nb: 2' } }));
    expect(onChange).toHaveBeenLastCalledWith('a: 1\nb: 2');
  });

  it('refuses user edits when read only', async () => {
    const onChange = vi.fn();
    const { container } = render(<YamlEditor engine="code" readOnly label="Definition" value="a: 1" onChange={onChange} />);
    const view = viewOf(await field(container));
    expect(view.state.readOnly).toBe(true);
  });

  it('renders a plain field under the test runner by default', () => {
    render(<YamlEditor label="Definition" value="a: 1" onChange={() => {}} />);
    expect(screen.getByRole('textbox', { name: 'Definition' })).toHaveValue('a: 1');
  });
});
