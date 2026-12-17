// Which setting the workflow panel should open when it shows next. A step's input bound to a setting
// asks for it and then clears the selection; the panel, mounted by that, takes the request once.
let requested: string | undefined;

export function requestSetting(name: string): void {
  requested = name;
}

export function takeRequestedSetting(): string | undefined {
  const name = requested;
  requested = undefined;
  return name;
}
