import { Alert, AlertDescription, AlertTitle } from '@oakestra/ui';
import { CircleAlertIcon } from 'lucide-react';

import { errorText } from '../api';

/**
 * A failed call, shown with the backend's own words. The backend writes these for people, so the
 * text is never replaced by a status code.
 */
export function BackendErrorAlert({
  title,
  error,
  className,
}: {
  title: string;
  error: unknown;
  className?: string;
}) {
  if (!error) return null;
  return (
    <Alert variant="destructive" className={className}>
      <CircleAlertIcon aria-hidden />
      <AlertTitle>{title}</AlertTitle>
      <AlertDescription>{errorText(error)}</AlertDescription>
    </Alert>
  );
}
