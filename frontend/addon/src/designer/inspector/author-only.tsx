import { Switch } from '@oakestra/ui';

import type { Match } from '../../api/types';
import { withKey } from '../model';

const COMMENT = 'comment.created';

/** A matcher for another event. Only a comment can be narrowed to the author of its issue or pull request. */
export function withEvent(match: Match, event: string): Match {
  const next = withKey(match, 'event', event === '' ? undefined : event);
  return event === COMMENT ? next : withKey(next, 'by', undefined);
}

/**
 * Narrows a comment to the author of the run's issue or pull request, who needs no write access, unlike the
 * people `from` names. Not offered where a matcher watches another step. A matcher that has it where it does
 * not belong still shows it, so it can be switched off.
 */
export function AuthorOnly({ id, match, itemless, readOnly, onChange }: { id: string; match: Match; /** The runs have no issue or pull request, so no author either. */ itemless: boolean; readOnly: boolean; onChange: (next: Match) => void }) {
  if (match.by === undefined && (match.event !== COMMENT || itemless || match.of !== undefined)) return null;
  return (
    <div className="oas:flex oas:items-start oas:gap-2">
      <Switch id={id} checked={match.by === 'item_author'} disabled={readOnly} onCheckedChange={(on) => onChange(withKey(match, 'by', on ? 'item_author' : undefined))} />
      <label htmlFor={id} className="oas:text-sm">
        Only from the person who opened it
        <span className="oas:block oas:text-xs oas:text-muted-foreground">The author of the issue or pull request. They do not need write access.</span>
      </label>
    </div>
  );
}
