# Alert Dialog

A modal that asks for a decision.

## Usage

```gx
<alertdialog.AlertDialog id="delete" title="Delete this item?" description="This action cannot be undone."
  confirm={button.Button(button.ButtonProps{Variant: button.Destructive, Children: gx.Text("Delete")})}>
  <:trigger><button.Button variant={button.Outline}>Delete</button.Button></:trigger>
</alertdialog.AlertDialog>
```

## Confirm with a form

Put a form in the confirm slot, and give the form `data-gx-close="success"`. The submit goes to the action of the form. The alert dialog closes when the answer has no error. A field error keeps the alert dialog open and shows the error.

```gx
<alertdialog.AlertDialog id="halt" title="Halt the line?">
  <:trigger><button.Button variant={button.Outline}>Halt</button.Button></:trigger>
  <:confirm>
    <form {...p.F.Attrs()} data-gx-close="success">
      <button.Button variant={button.Destructive} type="submit">Halt</button.Button>
    </form>
  </:confirm>
</alertdialog.AlertDialog>
```

A button with an `on:` action and `data-gx-close="success"` works in the same way. `data-gx-close` with no value closes the alert dialog and sends nothing.

## Do

- Follow the question with the two outcomes.
- Name the confirm button after the action.

## Don't

- Do not close an alert dialog on an outside click.
- Do not use an alert dialog for a message with one outcome. Use a dialog.

## Keyboard

| Key | Action |
| --- | --- |
| Enter, Space | Opens the alert dialog from the trigger. |
| Tab | Cycles through Cancel and Confirm. |
| Escape | Does not close the alert dialog. |
