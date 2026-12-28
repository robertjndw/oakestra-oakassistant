import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import type { DataNode } from './data';
import { DataTree, sampleText } from './data-tree';

const nodes: DataNode[] = [
  { path: 'item.title', name: 'title', type: 'string', description: 'Its title.' },
  { path: 'item.state', name: 'state', type: 'string', description: 'Open or closed.', enum: ['open', 'closed'] },
  {
    path: 'steps.t.output',
    name: 'output',
    type: 'output',
    description: 'The fields you asked for.',
    children: [{ path: 'steps.t.output.urgent', name: 'urgent', type: 'boolean', description: 'A field.' }],
  },
  { path: 'event.body', name: 'body', type: 'data', description: 'The body.', open: true },
];

describe('DataTree', () => {
  it('shows name, type in words, description and allowed values, nested fields collapsed', async () => {
    const user = userEvent.setup();
    render(<DataTree nodes={nodes} label="Data" />);
    expect(screen.getByRole('list', { name: 'Data' })).toBeInTheDocument();
    expect(screen.getByText('Open or closed.')).toBeInTheDocument();
    expect(screen.getByText('One of: open, closed')).toBeInTheDocument();
    expect(screen.queryByText('urgent')).toBeNull();
    const expand = screen.getByRole('button', { name: 'Expand steps.t.output' });
    expect(expand).toHaveAttribute('aria-expanded', 'false');
    await user.click(expand);
    expect(screen.getByText('urgent')).toBeInTheDocument();
    expect(screen.getByText('yes or no')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Collapse steps.t.output' })).toHaveAttribute('aria-expanded', 'true');
  });

  it('opens what a search finds and hides the rest', () => {
    render(<DataTree nodes={nodes} label="Data" query="urgent" />);
    expect(screen.getByText('urgent')).toBeInTheDocument();
    expect(screen.queryByText('title')).toBeNull();
  });

  it('shows a sample as text, cut short, never as markup', () => {
    const html = '<img src=x onerror=alert(1)>';
    render(<DataTree nodes={nodes} label="Data" samples={{ label: 'run of today', values: { 'item.title': html, 'item.state': 'x'.repeat(200) } }} />);
    expect(screen.getByText(`Sample: ${JSON.stringify(html)}`)).toBeInTheDocument();
    expect(document.querySelector('img')).toBeNull();
    expect(sampleText('x'.repeat(200))!.length).toBe(60);
    expect(sampleText(undefined)).toBeUndefined();
  });

  it('reports a pick per row, only where allowed, and takes a typed path below open data', async () => {
    const onPick = vi.fn();
    const user = userEvent.setup();
    render(<DataTree nodes={nodes} label="Data" onPick={onPick} canPick={(n) => n.type !== 'output'} verb="Use" />);
    await user.click(screen.getByRole('button', { name: 'Use item.title' }));
    expect(onPick).toHaveBeenLastCalledWith('item.title');
    expect(screen.queryByRole('button', { name: 'Use steps.t.output' })).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Expand event.body' }));
    await user.type(screen.getByRole('textbox', { name: 'Path inside event.body' }), 'alert.title{Enter}');
    expect(onPick).toHaveBeenLastCalledWith('event.body.alert.title');
    await user.type(screen.getByRole('textbox', { name: 'Path inside event.body' }), 'a b{Enter}');
    expect(onPick).toHaveBeenLastCalledWith('event.body.alert.title');
    expect(screen.getByText(/A path can only name keys of letters/)).toBeInTheDocument();
  });
});
