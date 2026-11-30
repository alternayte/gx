# Dialog

A modal overlay with a trigger.

## Usage

```gx
<dialog.Dialog id="edit" title="Edit profile" footer={saveButton}>
  <:trigger><button.Button variant={button.Outline}>Open</button.Button></:trigger>
  <p>Dialog body.</p>
</dialog.Dialog>
```

## Confirm with a form

Put a form in `Footer`, and give the form `data-gx-close="success"`. The submit goes to the action of the form. The dialog closes when the answer has no error. A field error keeps the dialog open and shows the error.

```gx
<dialog.Dialog id="rename" title="Rename the board" footer={RenameForm(RenameFormProps{F: p.F})}>
  <:trigger><button.Button variant={button.Outline}>Rename</button.Button></:trigger>
</dialog.Dialog>
```

```gx
<form {...p.F.Attrs()} data-gx-close="success">
  <label for={p.F.Name.ID}>Name</label>
  <input.Input attrs={p.F.Name.Attrs()} />
  <button.Button type="submit">Save</button.Button>
</form>
```

A button with an `on:` action and `data-gx-close="success"` works in the same way. `data-gx-close` with no value closes the dialog and sends nothing.

## Do

- Give every dialog a unique `Id`.
- Put the main action in `Footer` and a close control in the corner.

## Don't

- Do not open a dialog from another dialog.
- Do not put a long form in a dialog. Use a page.

## Keyboard

| Key | Action |
| --- | --- |
| Enter, Space | Opens the dialog from the trigger. |
| Tab | Cycles through the controls of the dialog. |
| Escape | Closes the dialog. |
