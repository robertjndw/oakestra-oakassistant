import type { ReactNode } from 'react';

/**
 * One height for the main box and the side panel in every view of the editor, so switching between the
 * designer, the YAML and the assistant changes what is in the boxes and never where they are. Stacked
 * (below lg) they have a height of their own and the page scrolls; side by side they take what the grid
 * is given.
 */
const BOX = 'oas:h-[32rem] oas:min-w-0 oas:overflow-hidden oas:rounded-lg oas:border oas:lg:h-auto';

/**
 * The two boxes of the workflow editor: the canvas or the text, and beside it the panel that goes with
 * it. The side panel's name follows what it shows ("Details", "Assistant", "Check").
 *
 * Side by side, the grid fills the height its parent has left. contain-size keeps the boxes' content out
 * of the parent's intrinsic height: without it the dashboard's page wrapper grows to a long YAML or chat
 * instead of letting the boxes scroll. The minimum is where the page scrolls instead of the boxes shrinking below a canvas worth working on.
 */
export function FrameGrid({ main, mainLabel, side, sideLabel, narrowSide = false }: { main: ReactNode; mainLabel?: string; side: ReactNode; sideLabel: string; narrowSide?: boolean }) {
  // A side panel with little to say (the YAML view's check before anything was found) leaves the width to the main box.
  const columns = narrowSide ? 'oas:lg:grid-cols-[minmax(0,1fr)_16rem]' : 'oas:lg:grid-cols-[minmax(0,1fr)_24rem]';
  return (
    <div className={`oas:grid oas:min-h-0 oas:flex-1 oas:gap-3 oas:lg:min-h-[28rem] ${columns} oas:lg:grid-rows-[minmax(0,1fr)] oas:lg:contain-size`}>
      <div aria-label={mainLabel} className={BOX}>
        {main}
      </div>
      <aside aria-label={sideLabel} className={`${BOX} oas:flex oas:flex-col`}>
        {side}
      </aside>
    </div>
  );
}
