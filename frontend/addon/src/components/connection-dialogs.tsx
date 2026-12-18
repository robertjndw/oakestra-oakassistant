import {
  Badge,
  Button,
  captionClassName,
  ConfirmDialog,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Stack,
} from "@oakestra/ui";
import { useState } from "react";

import {
  type Check,
  type Connection,
  errorText,
  useDeleteConnection,
  usePlatforms,
  useSyncConnection,
  useVerifyConnection,
} from "../api";
import { platformFor } from "../platforms";
import { upperFirst, useWording } from "../platforms/wording";
import { BackendErrorAlert } from "./backend-error";
import { CheckDialog, PendingStatus, SavedCheckResult } from "./checks";
import { ConnectionForm } from "./connection-form";
import { InstallLink } from "./install-link";

/** Adds an account, or edits one; saving always runs the check so a wrong key shows at once. */
export function ConnectionDialog({
  connection,
  onClose,
}: {
  connection?: Connection;
  onClose: () => void;
}) {
  const { identity, name } = useWording(connection?.kind);
  const verify = useVerifyConnection();
  const [saved, setSaved] = useState<Connection>();
  const [checks, setChecks] = useState<Check[]>();
  const platforms = usePlatforms();
  // A new account gets the platform's guided setup when there is one platform and it has one. With
  // several, the generic form lets the person choose, and its manual path works for all of them.
  const only =
    platforms.data?.length === 1
      ? platformFor(platforms.data[0]?.kind, platforms.data)?.module
          ?.AccountSetup
      : undefined;
  const check = async (target: Connection) => {
    setChecks(undefined);
    try {
      setChecks((await verify.mutateAsync(target.id)).checks);
    } catch {
      // verify.error is shown in the result.
    }
  };
  const afterSave = async (target: Connection) => {
    setSaved(target);
    await check(target);
  };
  const Guided = connection ? undefined : only;
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>
            {connection ? `Edit ${connection.name}` : "Add account"}
          </DialogTitle>
          <DialogDescription>
            An account is the {identity} OakAssistant works as. Saving it also
            checks it with {name}.
          </DialogDescription>
        </DialogHeader>
        {saved ? (
          <SavedCheckResult
            name={saved.name}
            pendingText="Checking..."
            pending={verify.isPending}
            error={verify.error}
            checks={checks}
            onCheckAgain={() => void check(saved)}
            onClose={onClose}
          />
        ) : Guided ? (
          <>
            <Guided admin onSaved={afterSave} />
            <DialogFooter>
              <Button variant="outline" onClick={onClose}>
                Cancel
              </Button>
            </DialogFooter>
          </>
        ) : (
          <ConnectionForm
            idPrefix="conn"
            connection={connection}
            submitLabel="Save and check"
            onSaved={afterSave}
            onCancel={onClose}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

export type ConnectionDialogKind = "edit" | "check" | "sync" | "delete";

/**
 * The dialogs an account offers (edit, check, what it can see, delete), shared by the account's row
 * and its page. `open` starts the call a dialog shows, so the result is there when it opens.
 */
export function useConnectionDialogs(
  connection: Connection,
  { onDeleted }: { onDeleted?: () => void } = {},
) {
  const [dialog, setDialog] = useState<ConnectionDialogKind>();
  const verify = useVerifyConnection();
  const sync = useSyncConnection();
  const remove = useDeleteConnection();
  const { name, identity } = useWording(connection.kind);
  const close = () => setDialog(undefined);

  const open = (kind: ConnectionDialogKind) => {
    if (kind === "check") verify.mutate(connection.id);
    if (kind === "sync") sync.mutate(connection.id);
    if (kind === "delete") remove.reset();
    setDialog(kind);
  };

  const dialogs = (
    <>
      {dialog === "edit" ? (
        <ConnectionDialog connection={connection} onClose={close} />
      ) : null}
      {dialog === "check" ? (
        <CheckDialog
          name={connection.name}
          description={`Asks ${name} whether the credentials work and what the ${identity} may do.`}
          pendingText="Checking..."
          pending={verify.isPending}
          error={verify.error}
          checks={verify.data?.checks}
          onClose={close}
        />
      ) : null}
      {dialog === "sync" ? (
        <Dialog open onOpenChange={(open) => !open && close()}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>Repositories {connection.name} can see</DialogTitle>
              <DialogDescription>
                The organizations and users the {identity} is installed on,
                and the repositories it can read there.
              </DialogDescription>
            </DialogHeader>
            {sync.isPending ? (
              <PendingStatus>Asking {name}...</PendingStatus>
            ) : null}
            <BackendErrorAlert
              title="Could not find the repositories"
              error={sync.error}
            />
            {sync.data ? (
              <Stack gap="sm" className="oas:text-sm">
                <p>
                  {sync.data.accounts.length > 0
                    ? `Installed on ${sync.data.accounts.join(", ")}`
                    : `The ${identity} is not installed on any organization or user yet. Install it on ${name} first.`}
                </p>
                {sync.data.accounts.length === 0 && connection.install_url ? (
                  <p>
                    <InstallLink
                      kind={connection.kind}
                      installUrl={connection.install_url}
                      baseUrl={connection.base_url}
                    />
                  </p>
                ) : null}
                {sync.data.repositories.length > 0 ? (
                  <ul
                    className="oas:divide-y oas:rounded-lg oas:border"
                    aria-label="Repositories"
                  >
                    {sync.data.repositories.map((r) => (
                      <li
                        key={r.full_name}
                        className="oas:flex oas:items-center oas:justify-between oas:gap-2 oas:px-3 oas:py-2"
                      >
                        <span>
                          {r.full_name}
                          {r.private ? (
                            <span className="oas:text-muted-foreground">
                              {" "}
                              (private)
                            </span>
                          ) : null}
                        </span>
                        {r.added ? (
                          <Badge variant="secondary">In use</Badge>
                        ) : (
                          <span className="oas:text-xs oas:text-muted-foreground">
                            Not used yet
                          </span>
                        )}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p className="oas:text-muted-foreground">
                    The {identity} can see no repository.
                  </p>
                )}
                {sync.data.truncated ? (
                  <p className={captionClassName}>
                    The list is cut off. {upperFirst(name)} has more.
                  </p>
                ) : null}
              </Stack>
            ) : null}
            <DialogFooter>
              <Button onClick={close}>Close</Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      ) : null}
      <ConfirmDialog
        open={dialog === "delete"}
        onOpenChange={(open) => !open && close()}
        title={`Delete ${connection.name}?`}
        description={`OakAssistant forgets this ${identity} and its stored credentials. This only works when no repository uses the account: remove those repositories first. The ${identity} itself stays on ${name}.`}
        error={remove.error ? errorText(remove.error) : undefined}
        confirmLabel="Delete account"
        pendingLabel="Deleting..."
        destructive
        pending={remove.isPending}
        onConfirm={() =>
          remove.mutate(connection, {
            onSuccess: () => {
              close();
              onDeleted?.();
            },
          })
        }
      />
    </>
  );

  return { open, dialogs };
}
