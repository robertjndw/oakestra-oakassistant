import { Button } from '@oakestra/ui';
import { ExternalLinkIcon } from 'lucide-react';

/** The header button to the item on its code host; nothing without a safe address. */
export function OpenOnForge({ href, forge }: { href: string | undefined; forge: string }) {
  if (!href) return null;
  return (
    <Button asChild variant="outline">
      <a href={href} target="_blank" rel="noreferrer">
        <ExternalLinkIcon aria-hidden /> Open on {forge}
        <span className="oas:sr-only"> (opens in a new tab)</span>
      </a>
    </Button>
  );
}
